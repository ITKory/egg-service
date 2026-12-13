package main

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"chaos-egg/internal/config"
	"chaos-egg/internal/game"
	"chaos-egg/internal/store"
	"chaos-egg/internal/ws"

	"github.com/alicebob/miniredis/v2"
	"github.com/gorilla/websocket"
	"github.com/redis/go-redis/v9"
	"go.uber.org/zap"
)

// A reconnect gets a new player ID. Only the game total and leaderboard
// survive a switch between servers; each hub owns its local connections.
func TestReconnectToSecondServerKeepsGameScore(t *testing.T) {
	shared := miniredis.RunT(t)
	first, stopFirst := startReplica(t, shared.Addr())
	second, _ := startReplica(t, shared.Addr())

	initial := clickOnce(t, first)
	if initial.ClickCount != 1 || initial.ConnectedUsers != 1 || len(initial.Leaderboard) != 1 {
		t.Fatalf("first update: %+v", initial)
	}

	checkState := func(server *httptest.Server, wantOnline int) {
		t.Helper()
		response, err := server.Client().Get(server.URL + "/api/state")
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		if response.StatusCode != 200 {
			t.Fatalf("GET %s/api/state: %s", server.URL, response.Status)
		}
		var state struct {
			Clicks         int64 `json:"clicks"`
			ConnectedUsers int   `json:"connectedUsers"`
		}
		if err := json.NewDecoder(response.Body).Decode(&state); err != nil {
			t.Fatal(err)
		}
		if state.Clicks != 1 || state.ConnectedUsers != wantOnline {
			t.Fatalf("%s: got %+v, want one click and %d online", server.URL, state, wantOnline)
		}
	}
	checkState(first, 1)
	checkState(second, 0)
	stopFirst()
	checkState(second, 0)

	next := clickOnce(t, second)
	if next.ClickCount != 2 || next.UserClicks != 1 || next.ConnectedUsers != 1 ||
		next.UserID == initial.UserID || len(next.Leaderboard) != 2 {
		t.Fatalf("second update after reconnect: %+v", next)
	}
}

func startReplica(t *testing.T, addr string) (*httptest.Server, func()) {
	t.Helper()
	rdb := redis.NewClient(&redis.Options{Addr: addr})
	service, err := game.NewService(store.NewGameRepository(rdb, "reconnect"))
	if err != nil {
		t.Fatal(err)
	}
	commands := make(chan game.Command, commandQueueSize)
	hub := ws.NewHub(commands)
	events := game.NewEventEngine(hub)
	processor := game.NewRealtimeProcessor(service, hub, events, nil)
	ctx, cancel := context.WithCancel(t.Context())
	var workers sync.WaitGroup
	workers.Go(func() { hub.Run(ctx) })
	workers.Go(func() { processor.Run(ctx, commands) })
	server := httptest.NewServer(buildHTTPHandler(
		config.Config{}, service, events, hub,
		func(ctx context.Context) error { return rdb.Ping(ctx).Err() },
		zap.NewNop(),
	))
	server.Client().Timeout = 5 * time.Second
	stop := sync.OnceFunc(func() {
		cancel()
		server.Close()
		workers.Wait()
		_ = rdb.Close()
	})
	t.Cleanup(stop)
	return server, stop
}

func clickOnce(t *testing.T, server *httptest.Server) ws.StatePayload {
	t.Helper()
	url := "ws" + strings.TrimPrefix(server.URL, "http") + "/ws"
	conn, _, err := websocket.DefaultDialer.DialContext(t.Context(), url, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	if err := conn.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if err := conn.WriteJSON(ws.Message{Type: ws.MessageClick}); err != nil {
		t.Fatal(err)
	}
	for {
		var msg struct {
			Type ws.MessageType  `json:"type"`
			Data ws.StatePayload `json:"data"`
		}
		if err := conn.ReadJSON(&msg); err != nil {
			t.Fatal(err)
		}
		if msg.Type == ws.MessageState {
			return msg.Data
		}
	}
}
