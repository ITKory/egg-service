package ws

import (
	"encoding/json"
	"testing"

	"chaos-egg/internal/game"
)

func TestBroadcastPresenceRebroadcastsAfterRemovingBlockedClient(t *testing.T) {
	hub := NewHub(make(chan game.Command, 1))
	active := &Client{
		send:     make(chan []byte, 2),
		UserID:   "active",
		Username: "Active User",
	}
	blocked := &Client{
		send:     make(chan []byte),
		UserID:   "blocked",
		Username: "Blocked User",
	}

	hub.clients[active] = struct{}{}
	hub.clients[blocked] = struct{}{}

	hub.broadcastPresence(hub.presenceSnapshot())

	first := readPresencePayload(t, <-active.send)
	second := readPresencePayload(t, <-active.send)

	if first.ConnectedUsers != 2 {
		t.Fatalf("first presence connected users = %d, want 2", first.ConnectedUsers)
	}
	if second.ConnectedUsers != 1 {
		t.Fatalf("second presence connected users = %d, want 1", second.ConnectedUsers)
	}
	if _, ok := hub.clients[blocked]; ok {
		t.Fatal("blocked client was not removed")
	}
}

func BenchmarkHub_Broadcast(b *testing.B) {
	b.Run("players=10", func(b *testing.B) { benchmarkBroadcast(b, 10) })
	b.Run("players=100", func(b *testing.B) { benchmarkBroadcast(b, 100) })
	b.Run("players=500", func(b *testing.B) { benchmarkBroadcast(b, 500) })
}

func readPresencePayload(t *testing.T, data []byte) PresencePayload {
	t.Helper()

	var message struct {
		Type MessageType     `json:"type"`
		Data PresencePayload `json:"data"`
	}
	if err := json.Unmarshal(data, &message); err != nil {
		t.Fatalf("decode presence message: %v", err)
	}
	if message.Type != MessagePresence {
		t.Fatalf("message type = %s, want %s", message.Type, MessagePresence)
	}
	return message.Data
}
