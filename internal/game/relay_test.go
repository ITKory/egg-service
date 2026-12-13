package game

import (
	"testing"
	"time"
)

func TestRelayBoundaryAndHandoffExpiry(t *testing.T) {
	var meter relayMeter
	start := time.Unix(1700000000, 0)
	meter.add(RelayHit{Total: 40, UserID: "a", At: start})
	meter.add(RelayHit{Total: 41, UserID: "b", At: start.Add(2 * time.Second)})
	if s := meter.state(start.Add(2 * time.Second)); s.Charge != 4 || s.Handoffs != 1 || s.PassFrom != "b" || s.NextDrop != 8 {
		t.Fatalf("inclusive pass window: %+v", s)
	}
	if s := meter.state(start.Add(10 * time.Second)); s.Charge != 1 || s.Handoffs != 0 || s.PassFrom != "" || s.NextDrop != 2 {
		t.Fatalf("expired origin still contributing: %+v", s)
	}
	if s := meter.state(start.Add(12 * time.Second)); s.Charge != 0 || s.ClickCount != 41 || s.NextDrop != 0 {
		t.Fatalf("empty window: %+v", s)
	}
}

func TestRelayBoundedReplay(t *testing.T) {
	var live, replay relayMeter
	now := time.Unix(1700000000, 0)
	for i := 1; i <= 47; i++ {
		user := "a"
		if i%2 == 0 && i <= 27 {
			user = "b"
		}
		hit := RelayHit{UserID: user, Total: int64(i), At: now.Add(time.Duration(i) * 50 * time.Millisecond)}
		live.add(hit)
		live.add(hit)
		if i > 27 {
			replay.add(hit)
		}
		if i == 8 {
			s := live.state(hit.At)
			if s.Tier != "nova" || s.Charge != 20 || s.Handoffs != 7 {
				t.Fatalf("alternating players: %+v", s)
			}
		}
	}
	for elapsed := time.Duration(0); elapsed <= 11*time.Second; elapsed += 50 * time.Millisecond {
		at := now.Add(3*time.Second + elapsed)
		got, want := live.state(at), replay.state(at)
		if got != want {
			t.Fatalf("replay at %v: got %+v, want %+v", elapsed, got, want)
		}
		if elapsed == 0 && (got.Tier != "gold" || got.Handoffs != 0) {
			t.Fatalf("solo: %+v", got)
		}
	}
	live.add(RelayHit{Total: 50, UserID: "b", At: now.Add(4 * time.Second)})
	if s := live.state(now.Add(4 * time.Second)); s.Charge != 1 || s.Handoffs != 0 {
		t.Fatalf("trimmed gap: %+v", s)
	}
}

func TestRelayUsesRedisTimeAndReplacesRolledBackWindow(t *testing.T) {
	var meter relayMeter
	local := time.Unix(1700000000, 0)
	redis := local.Add(-time.Hour)
	meter.add(RelayHit{Total: 60, UserID: "old", At: redis})
	meter.apply(relayBatch{
		sampled: local, redisTime: redis,
		hits: []RelayHit{{Total: 2, UserID: "new", At: redis.Add(-time.Second)}},
	})
	state := meter.state(meter.serverTime(local.Add(time.Second)))
	if state.Charge != 1 || state.ClickCount != 2 || state.PassFrom != "new" || state.NextDrop != 8 {
		t.Fatalf("restored state with clock skew: %+v", state)
	}
	meter.apply(relayBatch{sampled: local, redisTime: redis})
	if s := meter.state(redis); s.Charge != 0 || s.ClickCount != 0 {
		t.Fatalf("empty restore retained old hits: %+v", s)
	}
	meter.add(RelayHit{Total: 1, UserID: "next", At: redis})
	if s := meter.state(redis); s.Charge != 1 || s.Handoffs != 0 {
		t.Fatalf("first click after reset: %+v", s)
	}
}
