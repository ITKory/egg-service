package game

import (
	"math"
	"testing"
	"time"
)

type eventRecorder []EventNotification

func (r *eventRecorder) PublishEvent(event EventNotification) error {
	*r = append(*r, event)
	return nil
}

func TestEventRegistryWeights(t *testing.T) {
	var total float64
	seen := make(map[EventCode]bool)
	for _, event := range eventRegistry {
		if event.Code == "" || seen[event.Code] || event.Weight <= 0 {
			t.Fatalf("invalid or duplicate weighted event: %+v", event)
		}
		seen[event.Code] = true
		if got := chooseEvent("", total+event.Weight/2); got.Code != event.Code {
			t.Fatalf("expected %s in its weighted slot, got %s", event.Code, got.Code)
		}
		total += event.Weight
	}
	if math.Abs(total-1) > 1e-12 {
		t.Fatalf("sum of event weights = %g, want 1", total)
	}
}

func TestThemeSurgeSharedWindow(t *testing.T) {
	var published eventRecorder
	engine := NewEventEngine(&published)
	// Simulate the same chance and selection rolls on consecutive attempts.
	engine.random = func() float64 { return 0.9 }
	if _, started := engine.tryStartEvent(); started {
		t.Fatal("expected a missed chance on the first tick")
	}
	duration, started := engine.tryStartEvent()
	if !started || duration != 16*time.Second || len(published) != 1 ||
		published[0].Transition != EventStarted || published[0].Code != "THEME_SURGE" ||
		published[0].DurationSeconds != 16 {
		t.Fatalf("expected a 16-second Theme Surge, got %+v", published)
	}
	if active := engine.GetActiveEvent(); active == nil || active.Definition.Code != EventThemeSurge {
		t.Fatal("late joiners must see the same active event")
	}
	if _, started := engine.tryStartEvent(); started {
		t.Fatal("another event overlapped Theme Surge")
	}
	engine.endEvent()
	if len(published) != 2 || published[1].Transition != EventEnded || published[1].Code != EventThemeSurge {
		t.Fatalf("missing Theme Surge end: %+v", published)
	}
	engine.tryStartEvent()
	if _, started := engine.tryStartEvent(); !started || len(published) != 3 || published[2].Code == EventThemeSurge {
		t.Fatalf("next event must differ: %+v", published)
	}
}
