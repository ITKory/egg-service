package game

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestChallengeRules(t *testing.T) {
	start := time.Unix(1000, 0)
	end := start.Add(16 * time.Second)
	for _, tc := range []struct {
		theme  string
		kind   CommandType
		pads   []int
		values []int
	}{
		{"win95", CommandClick, make([]int, 5), []int{1, 2, 3, 4, 5}},
		{"y2k", CommandClick, make([]int, 8), []int{1, 2, 3, 4, 5, 6, 7, 8}},
		{"minimal", CommandChallengeAction, []int{6, 1, 1, 4, 5, 2, 3, 6}, []int{0, 1, 1, 2, 3, 4, 5, 6}},
		{"terminal", CommandChallengeAction, []int{1, 1, 4, 2, 1}, []int{8, 0, 1, 5, 13}},
		{"cringe", CommandChallengeAction, []int{1, 3, 2, 3, 1, 4, 2}, []int{0, 1, 0, 1, 2, 3, 4}},
		{"resonant", CommandClick, make([]int, 5), []int{1, 1, 2, 2, 3}},
	} {
		t.Run(tc.theme, func(t *testing.T) {
			var progress challengeProgress
			input := ChallengeInput{Theme: tc.theme}
			for _, pad := range []int{-1, 0, 99} {
				input.Pad = pad
				if got := progress.advance(CommandChallengeAction, input, start, end); got.Value != 0 || got.Done {
					t.Fatalf("bad pad %d progressed: %+v", pad, got)
				}
			}
			step := 100 * time.Millisecond
			if tc.theme == "resonant" {
				step = time.Second
			}
			for i, pad := range tc.pads {
				input.Pad = pad
				state := progress.advance(tc.kind, input, start.Add(time.Duration(i)*step), end)
				if state.Value != tc.values[i] || state.Done != (i == len(tc.pads)-1) {
					t.Fatalf("step %d: want %d, got %+v", i, tc.values[i], state)
				}
			}
			// Completion sticks even if another input arrives before the deadline.
			if state := progress.advance(tc.kind, input, end.Add(-time.Nanosecond), end); !state.Done || state.Value != state.Goal {
				t.Fatalf("replay changed a completed challenge: %+v", state)
			}
		})
	}
}

func TestChallengeClockEdges(t *testing.T) {
	start := time.Unix(1000, 0)
	end := start.Add(16 * time.Second)
	var combo, pulse challengeProgress
	y2k := ChallengeInput{Theme: "y2k"}
	combo.advance(CommandClick, y2k, start, end)
	if s := combo.advance(CommandChallengeSync, y2k, start.Add(time.Second-time.Nanosecond), end); s.Value != 1 || s.RefreshMS != 1 {
		t.Fatalf("expired too soon: %+v", s)
	}
	if s := combo.advance(CommandClick, y2k, start.Add(time.Second), end); s.Value != 1 {
		t.Fatalf("tap on expiry must start a fresh combo: %+v", s)
	}
	resonant := ChallengeInput{Theme: "resonant"}
	if s := pulse.advance(CommandChallengeSync, resonant, start, end); !s.Pulse || s.RefreshMS != 1000 {
		t.Fatalf("opening pulse: %+v", s)
	}
	pulse.advance(CommandClick, resonant, start, end)
	if s := pulse.advance(CommandClick, resonant, start.Add(time.Second-time.Nanosecond), end); s.Value != 1 || s.Pulse {
		t.Fatalf("double credit in one pulse: %+v", s)
	}
	if s := pulse.advance(CommandClick, resonant, start.Add(time.Second), end); s.Value != 1 {
		t.Fatalf("off-beat click counted: %+v", s)
	}
	if s := pulse.advance(CommandChallengeSync, resonant, start.Add(2*time.Second), end); !s.Pulse {
		t.Fatalf("next pulse not ready: %+v", s)
	}
}

type challengeFixture struct {
	*testRepository
	RealtimePublisher
	last               ChallengeState
	replies, announced int
	rounds             []string
	clickErr           error
}

func (f *challengeFixture) SendChallenge(s ChallengeState) { f.last = s; f.replies++ }
func (f *challengeFixture) AnnounceWin(string, int64)      { f.announced++ }
func (f *challengeFixture) Presence(context.Context) (PresenceSnapshot, error) {
	return PresenceSnapshot{}, nil
}
func (f *challengeFixture) PublishState(StateUpdate) error                   { return nil }
func (f *challengeFixture) GetWins(context.Context, int) ([]WinEntry, error) { return nil, nil }
func (f *challengeFixture) RecordClick(ctx context.Context, id, name string) (ClickCounters, error) {
	if f.clickErr != nil {
		return ClickCounters{}, f.clickErr
	}
	return f.testRepository.RecordClick(ctx, id, name)
}
func (f *challengeFixture) RecordWin(_ context.Context, _, _, round, _ string) (WinReceipt, error) {
	f.rounds = append(f.rounds, round)
	if len(f.rounds) == 1 {
		return WinReceipt{}, errors.New("reply lost after commit")
	}
	return WinReceipt{Awarded: false, Wins: 4, Count: 2}, nil
}

func newChallengeFixture(t *testing.T) (*RealtimeProcessor, *challengeFixture, Command) {
	t.Helper()
	f := &challengeFixture{testRepository: newTestRepository()}
	service, err := NewService(f)
	if err != nil {
		t.Fatal(err)
	}
	return NewRealtimeProcessor(service, f, nil, nil), f, Command{
		Type: CommandChallengeOpen, UserID: "alice", Username: "Alice", Session: NewChallengeSession(f),
		Challenge: ChallengeInput{Theme: "terminal", View: "first"},
	}
}

func TestChallengeRejectsStaleActions(t *testing.T) {
	p, f, cmd := newChallengeFixture(t)
	ctx := t.Context()
	now := time.Unix(1000, 0)
	active := &ActiveEvent{Definition: EventDefinition{Code: EventThemeSurge}, ExpiresAt: now.Add(themeSurgeDuration)}
	p.processChallenge(ctx, cmd, nil, now)
	p.processChallenge(ctx, cmd, &ActiveEvent{Definition: EventDefinition{Code: EventChaos}, ExpiresAt: active.ExpiresAt}, now)
	if f.replies != 0 {
		t.Fatal("live challenge opened without Theme Surge")
	}
	p.processChallenge(ctx, cmd, active, now)
	id := f.last.RoundID
	cmd.Type = CommandChallengeAction
	cmd.Challenge.RoundID = id
	cmd.Challenge.Pad = 1
	p.processChallenge(ctx, cmd, active, now)
	if id == "" || f.last.Value != 8 {
		t.Fatalf("first bit: %+v", f.last)
	}
	original := cmd
	cmd.Type = CommandChallengeOpen
	cmd.Challenge.Theme = "minimal"
	cmd.Challenge.View = "second"
	p.processChallenge(ctx, cmd, active, now)
	if f.last.RoundID != id || f.last.Value != 0 {
		t.Fatalf("switch: %+v", f.last)
	}
	count := f.replies
	// The active view must not be usable to play its previous theme.
	hidden := original
	hidden.Challenge.View = cmd.Challenge.View
	p.processChallenge(ctx, hidden, active, now)
	cmd.Type = CommandChallengeAction
	staleView := cmd
	staleView.Challenge.View = original.Challenge.View
	p.processChallenge(ctx, staleView, active, now)
	cmd.Challenge.RoundID = "stale"
	p.processChallenge(ctx, cmd, active, now)
	cmd.Challenge.RoundID = id
	p.processChallenge(ctx, cmd, active, active.ExpiresAt)
	if count != f.replies {
		t.Fatal("hidden theme, stale view, wrong round or expired action accepted")
	}
	original.Type = CommandChallengeOpen
	p.processChallenge(ctx, original, active, active.ExpiresAt.Add(-time.Nanosecond))
	if f.last.Value != 8 || f.last.RoundID != id {
		t.Fatalf("lost saved progress: %+v", f.last)
	}
	active.ExpiresAt = active.ExpiresAt.Add(time.Minute)
	p.processChallenge(ctx, original, active, active.ExpiresAt.Add(-time.Second))
	if f.last.RoundID == id || f.last.Value != 0 {
		t.Fatalf("progress leaked across rounds: %+v", f.last)
	}
}

func TestChallengeRecoveryAndSingleWinner(t *testing.T) {
	p, f, cmd := newChallengeFixture(t)
	ctx := t.Context()
	now := time.Unix(1000, 0)
	active := &ActiveEvent{Definition: EventDefinition{Code: EventThemeSurge}, ExpiresAt: now.Add(themeSurgeDuration)}
	play := func(theme string, preview bool, pads ...int) Command {
		t.Helper()
		move := cmd
		move.Challenge.Theme = theme
		move.Challenge.Preview = preview
		p.processChallenge(ctx, move, active, now)
		move.Challenge.RoundID = f.last.RoundID
		move.Type = CommandChallengeAction
		for _, pad := range pads {
			move.Challenge.Pad = pad
			p.processChallenge(ctx, move, active, now)
		}
		if !f.last.Done {
			t.Fatalf("incomplete %s: %+v", theme, f.last)
		}
		return move
	}
	preview := play("terminal", true, 1, 2, 4)
	if f.last.Result != "" || len(f.rounds) != 0 || f.announced != 0 {
		t.Fatal("preview earned a real win")
	}
	live := play("terminal", false, 1, 2, 4)
	if live.Challenge.RoundID == preview.Challenge.RoundID || f.last.Result != "retry" || f.announced != 0 {
		t.Fatalf("missing live retry: %+v", f.last)
	}
	p.retryMedals(ctx, now.Add(time.Second))
	live.Type = CommandChallengeSync
	p.processChallenge(ctx, live, active, now.Add(time.Second))
	p.processChallenge(ctx, live, active, now.Add(2*time.Second))
	if f.last.Result != "awarded" || f.last.Wins != 4 || f.last.Count != 2 ||
		len(f.rounds) != 2 || f.rounds[0] != f.rounds[1] || f.announced != 1 {
		t.Fatalf("wrong replay result: %+v rounds=%v announced=%d", f.last, f.rounds, f.announced)
	}
	now = now.Add(3 * time.Second)
	play("cringe", false, 3, 1, 4, 2)
	if f.last.Result != "claimed" || len(f.rounds) != 2 || f.announced != 1 {
		t.Fatalf("second theme earned another win: %+v", f.last)
	}
}

func TestOnlyCommittedClicksAdvanceChallenges(t *testing.T) {
	p, f, cmd := newChallengeFixture(t)
	ctx := t.Context()
	cmd.Challenge.Preview = true
	for _, invalid := range []ChallengeInput{
		{Theme: "invalid", View: "first", Preview: true},
		{Theme: "win95", View: strings.Repeat("x", 49), Preview: true},
		{Theme: "win95", Preview: true},
	} {
		bad := cmd
		bad.Challenge = invalid
		p.handleCommand(ctx, bad)
	}
	if f.replies != 0 {
		t.Fatal("opened invalid challenge")
	}
	cmd.Challenge.Theme = "win95"
	p.handleCommand(ctx, cmd)
	cmd.Type = CommandClick
	cmd.Challenge.RoundID = f.last.RoundID
	for _, err := range []error{ErrRateLimited, errors.New("write failed")} {
		f.clickErr = err
		p.handleCommand(ctx, cmd)
		if f.replies != 1 || f.last.Value != 0 {
			t.Fatal("rejected click advanced the challenge")
		}
	}
	f.clickErr = nil
	p.handleCommand(ctx, cmd)
	if f.total != 1 || f.last.Value != 1 || f.replies != 2 {
		t.Fatalf("committed click missed: %+v", f.last)
	}
}

// Even if a medal write fails on the last input, the client does not
// have to keep playing (or even stay connected) for the retry to run.
func TestWinRecoveryPastDeadline(t *testing.T) {
	p, f, cmd := newChallengeFixture(t)
	now := time.Unix(1000, 0)
	active := &ActiveEvent{Definition: EventDefinition{Code: EventThemeSurge}, ExpiresAt: now.Add(time.Millisecond)}
	p.processChallenge(t.Context(), cmd, active, now)
	cmd.Challenge.RoundID = f.last.RoundID
	cmd.Type = CommandChallengeAction
	for _, pad := range []int{1, 2, 4} {
		cmd.Challenge.Pad = pad
		p.processChallenge(t.Context(), cmd, active, now)
	}
	if f.last.Result != "retry" || len(f.rounds) != 1 {
		t.Fatal("expected pending receipt")
	}
	p.retryMedals(t.Context(), now.Add(time.Second))
	p.retryMedals(t.Context(), now.Add(2*time.Second))
	if len(f.rounds) != 2 || f.announced != 1 || f.last.Result != "awarded" || len(p.pending) != 0 {
		t.Fatalf("failed late retry: %+v", f.last)
	}
}
