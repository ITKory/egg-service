package game

import (
	"context"
	"time"
)

const (
	relayTarget   = 20
	relayWindow   = 10 * time.Second
	handoffWindow = 2 * time.Second
	novaHandoffs  = 3
	frameInterval = 100 * time.Millisecond
)

// RelayHit comes from the same Redis command that commits both scores.
// At is derived from the Redis stream ID, never from the browser.
type RelayHit struct {
	ID     string
	Total  int64
	UserID string
	At     time.Time
}

type RelayState struct {
	ClickCount int64  `json:"clickCount"`
	Charge     int    `json:"charge"`
	Target     int    `json:"target"`
	Handoffs   int    `json:"handoffs"`
	Tier       string `json:"tier"`
	PassFrom   string `json:"passFrom,omitempty"`
	NextDrop   int    `json:"nextDrop"`
}

// ScoreSnapshot belongs to a single replica. A click with an equal or
// higher epoch was committed after this recovery, even if delivered first.
type ScoreSnapshot struct {
	Epoch  uint64
	Scores map[string]int64
}

type RelayFrame struct {
	State RelayState
	// Only present after recovery. The hub unicasts each player's own score.
	Restored *ScoreSnapshot
}

type RelaySource interface {
	RelayScores(context.Context, []ConnectedUser) (*ScoreSnapshot, error)
	RelayTime(ctx context.Context) (time.Time, error)
	GetClicks(ctx context.Context) (int64, error)
	RecentHits(ctx context.Context, limit int64) ([]RelayHit, error)
	ReadHits(ctx context.Context, after string) ([]RelayHit, error)
}

type RelayPublisher interface {
	Presence(context.Context) (PresenceSnapshot, error)
	PublishRelay(RelayFrame) error
}

// A handoff counts only if BOTH hits remain in the last 20 accepted clicks.
// The same suffix therefore rebuilds the whole meter after a restart.
type relayMeter struct {
	sampled   time.Time
	redisTime time.Time
	hits      [relayTarget]RelayHit
	next      int
	size      int
	total     int64
}

func (m *relayMeter) add(hit RelayHit) {
	if hit.Total <= m.total {
		return
	}
	// Don't invent a handoff across a trimmed stretch of the log.
	if hit.Total != m.total+1 {
		m.size = 0
	}
	m.hits[m.next] = hit
	m.next = (m.next + 1) % len(m.hits)
	m.size = min(m.size+1, len(m.hits))
	m.total = hit.Total
}

func (m *relayMeter) state(now time.Time) RelayState {
	s := RelayState{ClickCount: m.total, Target: relayTarget, Tier: "egg"}
	var previous RelayHit
	for i := m.size; i > 0; i-- {
		hit := m.hits[(m.next+len(m.hits)-i)%len(m.hits)]
		age := max(now.Sub(hit.At), 0)
		if age >= relayWindow {
			continue
		}
		if s.Charge == 0 {
			s.NextDrop = int((relayWindow - age + time.Second - 1) / time.Second)
		} else if hit.UserID != previous.UserID && hit.At.Sub(previous.At) <= handoffWindow {
			s.Charge += 2
			s.Handoffs++
		}
		s.Charge++
		previous = hit
	}
	if s.Charge > 0 && now.Sub(previous.At) <= handoffWindow {
		s.PassFrom = previous.UserID
	}
	if s.Charge >= relayTarget {
		s.Charge = relayTarget
		s.Tier = "gold"
		if s.Handoffs >= novaHandoffs {
			s.Tier = "nova"
		}
	}
	return s
}

type relayBatch struct {
	restored  *ScoreSnapshot
	hits      []RelayHit
	baseline  int64
	sampled   time.Time
	redisTime time.Time
}

func restoreRelay(ctx context.Context, source RelaySource) (relayBatch, error) {
	// Use the midpoint of the Redis round trip. Subsequent elapsed times
	// use the monotonic component, independent of the replica's wall clock.
	start := time.Now()
	now, err := source.RelayTime(ctx)
	if err != nil {
		return relayBatch{}, err
	}
	b := relayBatch{redisTime: now, sampled: start.Add(time.Since(start) / 2)}
	// A pre-stream installation can already have a non-zero global score.
	b.baseline, err = source.GetClicks(ctx)
	if err != nil {
		return relayBatch{}, err
	}
	b.hits, err = source.RecentHits(ctx, relayTarget)
	return b, err
}

func (m *relayMeter) apply(batch relayBatch) {
	if !batch.sampled.IsZero() {
		// A restored Redis dataset may have fewer clicks or no stream at all.
		*m = relayMeter{sampled: batch.sampled, redisTime: batch.redisTime}
		if len(batch.hits) == 0 {
			m.total = batch.baseline
		}
	}
	for _, hit := range batch.hits {
		m.add(hit)
	}
}

func (m *relayMeter) serverTime(local time.Time) time.Time {
	return m.redisTime.Add(local.Sub(m.sampled))
}

// RunRelay has one owner of the rolling window. A blocked stream read never
// holds up expiry or click processing. Slow hubs get the latest state on retry.
func RunRelay(ctx context.Context, source RelaySource, publisher RelayPublisher, logger Logger) {
	batches := make(chan relayBatch, 1)
	done := make(chan struct{})
	go func() {
		defer close(done)
		readRelay(ctx, source, publisher, batches, logger)
	}()
	ticker := time.NewTicker(frameInterval)
	defer ticker.Stop()
	var meter relayMeter
	var sent RelayState
	var restored *ScoreSnapshot
	for {
		select {
		case <-ctx.Done():
			<-done
			return
		case batch := <-batches:
			meter.apply(batch)
			if batch.restored != nil {
				restored = batch.restored
			}
		case now := <-ticker.C:
			if meter.sampled.IsZero() {
				continue
			}
			state := meter.state(meter.serverTime(now))
			if (state != sent || restored != nil) && publisher.PublishRelay(RelayFrame{State: state, Restored: restored}) == nil {
				restored = nil
				sent = state
			}
		}
	}
}

func readRelay(ctx context.Context, source RelaySource, publisher RelayPublisher, out chan<- relayBatch, logger Logger) {
	cursor := ""
	delay := frameInterval
	var refreshed time.Time
	var total int64
	for ctx.Err() == nil {
		var batch relayBatch
		var err error
		// Also resample after a quiet failover, even if XREAD never returned an error.
		if cursor == "" || time.Since(refreshed) >= 30*time.Second {
			batch, err = restoreRelay(ctx, source)
			if err == nil && !refreshed.IsZero() && (cursor == "" || batch.baseline < total) {
				var online PresenceSnapshot
				online, err = publisher.Presence(ctx)
				if err == nil {
					batch.restored, err = source.RelayScores(ctx, online.Users)
				}
			}
			if err == nil {
				refreshed = batch.sampled
				total = batch.baseline
				cursor = "0-0"
			}
		} else {
			batch.hits, err = source.ReadHits(ctx, cursor)
			if err == nil {
				delay = frameInterval
				if len(batch.hits) == 0 {
					continue
				}
				if batch.hits[0].Total <= total {
					cursor = ""
					continue
				}
			}
		}
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			logger.Error("relay stream read failed", err)
			select {
			case <-ctx.Done():
				return
			case <-time.After(delay):
			}
			delay = min(2*delay, 3*time.Second)
			cursor = ""
			continue
		}

		if n := len(batch.hits); n > 0 {
			cursor = batch.hits[n-1].ID
			total = batch.hits[n-1].Total
		}
		select {
		case out <- batch:
		case <-ctx.Done():
			return
		}
	}
}
