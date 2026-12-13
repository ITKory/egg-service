package ws

import (
	"encoding/json"
	"testing"

	"chaos-egg/internal/game"
)

func TestStateUpdateIncludesInitialScoreEpoch(t *testing.T) {
	hub := NewHub(make(chan game.Command, 1))
	if err := hub.PublishState(game.StateUpdate{ClickCount: 6, UserClicks: 6}); err != nil {
		t.Fatal(err)
	}
	var event struct {
		Data struct {
			Epoch *uint64 `json:"scoreEpoch"`
		} `json:"data"`
	}
	if err := json.Unmarshal(<-hub.broadcast, &event); err != nil {
		t.Fatal(err)
	}
	if event.Data.Epoch == nil || *event.Data.Epoch != 0 {
		t.Fatal("state_update must include scoreEpoch even before the first recovery")
	}
}

func TestRelayRecoveryIsPerConnection(t *testing.T) {
	hub := NewHub(make(chan game.Command, 1))
	state := game.RelayState{ClickCount: 71, Target: 20, Tier: "egg"}
	scores := map[string]int64{"first": 41, "second": 0}
	for _, id := range []string{"first", "second", "joined-after-snapshot"} {
		hub.clients[&Client{UserID: id, send: make(chan []byte, 1)}] = struct{}{}
	}
	hub.deliverRelay(game.RelayFrame{State: state, Restored: &game.ScoreSnapshot{Epoch: 7, Scores: scores}})
	if hub.latestRelay == nil || *hub.latestRelay != state || len(hub.clients) != 3 {
		t.Fatal("recovery changed membership or lost the welcome snapshot")
	}
	for client := range hub.clients {
		var message struct {
			Type MessageType `json:"type"`
			Data struct {
				game.RelayState
				Score *int64  `json:"restoredScore"`
				Epoch *uint64 `json:"scoreEpoch"`
			} `json:"data"`
		}
		select {
		case body := <-client.send:
			if err := json.Unmarshal(body, &message); err != nil {
				t.Fatal(err)
			}
		default:
			t.Fatalf("no relay frame for %q", client.UserID)
		}
		got := message.Data.Score
		want, known := scores[client.UserID]
		if epoch := message.Data.Epoch; known != (epoch != nil) || (known && *epoch != 7) {
			t.Fatalf("wrong score epoch for %q: %+v", client.UserID, message)
		}
		if message.Type != MessageRelay || message.Data.RelayState != state || known != (got != nil) || (known && *got != want) {
			t.Fatalf("wrong recovery frame for %q: %+v", client.UserID, message)
		}
	}
}
