package game

import (
	"context"
	"strconv"
	"time"
)

// View correlates replies with a UI instance, never with a score or deadline.
// Only the server assigns round IDs, derives outcomes and supplies the clock.
type ChallengeInput struct {
	View    string `json:"view"`
	Preview bool   `json:"preview"`
	Theme   string `json:"theme"`
	RoundID string `json:"roundId"`
	Pad     int    `json:"pad"`
}

type ChallengeState struct {
	View      string `json:"view"`
	Preview   bool   `json:"preview"`
	RoundID   string `json:"roundId"`
	Theme     string `json:"theme"`
	Value     int    `json:"value"`
	Goal      int    `json:"goal"`
	Done      bool   `json:"done"`
	Pulse     bool   `json:"pulse"`
	Pads      []int  `json:"pads,omitempty"`
	Target    int    `json:"target,omitempty"`
	RefreshMS int64  `json:"refreshMs,omitempty"`
	Result    string `json:"result,omitempty"`
	Wins      int64  `json:"wins,omitempty"`
	Count     int64  `json:"count,omitempty"`
}

type ChallengeSink interface {
	SendChallenge(ChallengeState)
	AnnounceWin(theme string, wins int64)
}

// Each socket owns two bounded rounds. Only the ordered command processor
// touches them. Closing a player releases all references after queued inputs.
type ChallengeSession struct {
	sink           ChallengeSink
	live, practice challengeRound
}

func NewChallengeSession(sink ChallengeSink) *ChallengeSession {
	return &ChallengeSession{sink: sink}
}

type challengeRound struct {
	id       string
	view     string
	theme    string
	end      time.Time
	progress map[string]*challengeProgress
	winner   string
	receipt  WinReceipt
	failed   bool
}

type challengeProgress struct {
	value     int
	lastTap   time.Time
	lastPulse int
}

var challengeGoals = map[string]int{"win95": 5, "y2k": 8, "minimal": 6, "terminal": 13, "cringe": 4, "resonant": 3}
var nodes = []int{1, 4, 5, 2, 3, 6}
var bits = []int{8, 4, 2, 1}
var pizza = [...]int{3, 1, 4, 2}

// Open a practice run locally to the connection, or attach to the active
// server event. An old action can never create or advance a new round.
func (s *ChallengeSession) selectRound(input ChallengeInput, active *ActiveEvent, now time.Time, open bool) *challengeRound {
	var r *challengeRound
	if input.Preview {
		r = &s.practice
		if open && r.view != input.View {
			*r = challengeRound{id: "p" + strconv.FormatInt(now.UnixNano(), 36), view: input.View, end: now.Add(themeSurgeDuration)}
		}
	} else {
		if active == nil || active.Definition.Code != EventThemeSurge || !now.Before(active.ExpiresAt) {
			return nil
		}
		r = &s.live
		if !r.end.Equal(active.ExpiresAt) {
			if !open {
				return nil
			}
			*r = challengeRound{id: strconv.FormatInt(active.ExpiresAt.UnixNano(), 36), end: active.ExpiresAt}
		}
		if open {
			r.view = input.View
		}
	}
	if !now.Before(r.end) || input.View != r.view || (!open && (input.RoundID != r.id || input.Theme != r.theme)) {
		return nil
	}
	if open {
		r.theme = input.Theme
	}
	if r.progress == nil {
		r.progress = make(map[string]*challengeProgress)
	}
	return r
}

func (p *challengeProgress) advance(kind CommandType, input ChallengeInput, now, end time.Time) ChallengeState {
	theme := input.Theme
	goal := challengeGoals[theme]
	state := ChallengeState{View: input.View, Preview: input.Preview, Theme: theme, Goal: goal}
	tap := kind == CommandClick && p.value != goal
	pad := 0
	if kind == CommandChallengeAction && p.value != goal {
		pad = input.Pad
	}
	switch theme {
	case "win95":
		if tap {
			p.value++
		}
	case "y2k":
		if p.value != goal && now.Sub(p.lastTap) >= time.Second {
			p.value = 0
		}
		if tap {
			p.value++
			p.lastTap = now
		}
		if p.value > 0 && p.value < goal {
			state.RefreshMS = p.lastTap.Add(time.Second).Sub(now).Milliseconds() + 1
		}
	case "minimal":
		state.Pads = nodes
		if pad > 0 && pad <= len(nodes) && nodes[pad-1] == p.value+1 {
			p.value++
		}
	case "terminal":
		state.Pads = bits
		if pad > 0 && pad <= len(bits) {
			p.value ^= bits[pad-1]
		}
	case "cringe":
		if pad > 0 && pad <= 4 {
			if pad == pizza[p.value] {
				p.value++
			} else {
				p.value = max(0, p.value-1)
			}
		}
		if p.value < goal {
			state.Target = pizza[p.value]
		}
	case "resonant":
		// The pulse is shared even when a player joins partway through.
		remaining := end.Sub(now)
		second := int((remaining-1)/time.Second) + 1
		if second%2 == 0 && p.lastPulse != second && p.value < goal {
			if tap {
				p.value++
				p.lastPulse = second
			} else {
				state.Pulse = true
			}
		}
		if second > 1 && p.value < goal {
			state.RefreshMS = ((remaining - 1) % time.Second).Milliseconds() + 1
		}
	}
	state.Value = p.value
	state.Done = p.value == goal
	return state
}

func (p *RealtimeProcessor) challengeSnapshot(command Command) *ActiveEvent {
	if command.Session != nil && !command.Challenge.Preview && p.events != nil {
		return p.events.GetActiveEvent()
	}
	return nil
}

func (p *RealtimeProcessor) processChallenge(ctx context.Context, cmd Command, active *ActiveEvent, now time.Time) {
	input, s := cmd.Challenge, cmd.Session
	if s == nil || input.View == "" || len(input.View) > 48 || challengeGoals[input.Theme] == 0 {
		return
	}
	r := s.selectRound(input, active, now, cmd.Type == CommandChallengeOpen)
	if r == nil {
		return
	}
	progress := r.progress[input.Theme]
	if progress == nil {
		if cmd.Type != CommandChallengeOpen {
			return
		}
		progress = &challengeProgress{}
		r.progress[input.Theme] = progress
	}
	state := progress.advance(cmd.Type, input, now, r.end)
	state.RoundID = r.id
	if state.Done && !input.Preview {
		if r.winner == "" {
			r.winner = input.Theme
			// Retain the winning input, not the underlying connection's
			// current theme. Redis may have committed even on a timeout.
			win := pendingMedal{actor: ConnectedUser{UserID: cmd.UserID, Username: cmd.Username}, state: state}
			if !p.saveMedal(ctx, s, win) {
				win.next = now.Add(500 * time.Millisecond)
				if p.pending == nil {
					p.pending = make(map[*ChallengeSession]pendingMedal)
				}
				p.pending[s] = win
			}
		}
		r.fillReceipt(&state)
	}
	s.sink.SendChallenge(state)
}

func (r *challengeRound) fillReceipt(state *ChallengeState) {
	switch {
	case r.failed:
		state.Result = "failed"
	case r.receipt.Wins == 0:
		state.Result = "retry"
	case r.winner != state.Theme:
		state.Result = "claimed"
	default:
		state.Result = "awarded"
		state.Wins = r.receipt.Wins
		state.Count = r.receipt.Count
	}
}

type pendingMedal struct {
	actor    ConnectedUser
	state    ChallengeState
	next     time.Time
	attempts int
}

func (p *RealtimeProcessor) saveMedal(ctx context.Context, s *ChallengeSession, win pendingMedal) bool {
	writeCtx, cancel := context.WithTimeout(ctx, 800*time.Millisecond)
	defer cancel()
	receipt, err := p.game.RecordWin(writeCtx, win.actor.UserID, win.actor.Username, win.state.RoundID, win.state.Theme)
	if err != nil {
		p.logger.Error("record challenge win", err)
		return false
	}
	s.live.receipt = receipt
	s.sink.AnnounceWin(win.state.Theme, receipt.Wins)
	return true
}

// Retry independently of the browser and the live event deadline. Work on
// one receipt per tick, with bounded backoff, on the processor's sole writer.
func (p *RealtimeProcessor) retryMedals(ctx context.Context, now time.Time) {
	for s, win := range p.pending {
		if now.Before(win.next) {
			continue
		}
		if s.live.id != win.state.RoundID || now.After(s.live.end.Add(30*time.Second)) {
			delete(p.pending, s)
			p.logger.Error("pending medal expired", context.DeadlineExceeded)
			continue
		}
		if !p.saveMedal(ctx, s, win) {
			win.attempts++
			if win.attempts < 5 {
				win.next = now.Add(time.Second << (win.attempts - 1))
				p.pending[s] = win
				return
			}
			s.live.failed = true
		}
		delete(p.pending, s)
		s.live.fillReceipt(&win.state)
		s.sink.SendChallenge(win.state)
		return
	}
}
