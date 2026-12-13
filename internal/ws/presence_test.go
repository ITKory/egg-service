package ws

import (
	"context"
	"testing"
	"time"
)

func TestPresenceIsolatedAcrossMembershipChanges(t *testing.T) {
	h := NewHub(nil)
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	go h.Run(ctx)

	first := NewClient(h, nil, "b", "Bob")
	joined, err := h.Register(ctx, first)
	if err != nil {
		t.Fatal(err)
	}
	joined.Users[0].Username = "modified by caller"

	check := func(ids string) {
		t.Helper()
		s, err := h.Presence(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if len(s.Users) != len(ids) || s.ConnectedUsers != len(ids) {
			t.Fatalf("presence = %+v, want %q", s, ids)
		}
		for i, user := range s.Users {
			if user.UserID != string(ids[i]) || user.Username == "modified by caller" {
				t.Fatalf("unexpected user %d in %+v", i, s.Users)
			}
		}
		if len(s.Users) > 0 {
			s.Users[0].Username = "modified by caller"
		}
	}

	check("b")
	check("b")
	if _, err = h.Register(ctx, NewClient(h, nil, "a", "Alice")); err != nil {
		t.Fatal(err)
	}
	check("ab")
	h.Unregister(first)
	select {
	case <-first.done:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	check("a")
}

func TestRegisterReturnsPresenceAfterEvictingSlowClient(t *testing.T) {
	h := NewHub(nil)
	slow := NewClient(h, nil, "slow", "Slow")
	slow.send = make(chan []byte)
	h.clients[slow] = struct{}{}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	go h.Run(ctx)

	connected := NewClient(h, nil, "active", "Active")
	snapshot, err := h.Register(ctx, connected)
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.ConnectedUsers != 1 || len(snapshot.Users) != 1 || snapshot.Users[0].UserID != connected.UserID {
		t.Fatalf("registration still includes evicted player: %+v", snapshot)
	}
}

func TestRegisterFailsIfWelcomeFillsClientQueue(t *testing.T) {
	h := NewHub(nil)
	client := NewClient(h, nil, "joining", "Joining")
	client.send = make(chan []byte, 1)
	result := make(chan registerResult, 1)
	h.handleRegistration(registerRequest{ctx: t.Context(), client: client, done: result})

	if got := <-result; got.err != ErrBroadcastQueueFull {
		t.Fatalf("registration of evicted client returned %+v", got)
	}
	if s := h.presenceSnapshot(); len(s.Users) != 0 {
		t.Fatalf("evicted client is still visible: %+v", s)
	}
}
