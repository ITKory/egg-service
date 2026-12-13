package api_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"chaos-egg/internal/api"
	"chaos-egg/internal/game"
	"chaos-egg/internal/store"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
)

func TestWinsRoute(t *testing.T) {
	server := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: server.Addr()})
	t.Cleanup(func() { _ = client.Close() })
	service, err := game.NewService(store.NewGameRepository(client, "test"))
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	api.NewHandlers(service, nil, nil, nil).RegisterRoutes(mux)
	get := func() []game.WinEntry {
		t.Helper()
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/wins", nil))
		var result struct {
			Leaderboard []game.WinEntry `json:"leaderboard"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil || rec.Code != http.StatusOK || result.Leaderboard == nil {
			t.Fatalf("wins response %d %s: %v", rec.Code, rec.Body, err)
		}
		return result.Leaderboard
	}
	if rows := get(); len(rows) != 0 {
		t.Fatalf("expected empty list, got %+v", rows)
	}
	for i := range 11 {
		if _, err := service.RecordWin(t.Context(), fmt.Sprint(i), "Player", "r1", "y2k"); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := service.RecordWin(t.Context(), "7", "Champion", "r2", "resonant"); err != nil {
		t.Fatal(err)
	}
	rows := get()
	want := game.WinEntry{Rank: 1, UserID: "7", Username: "Champion", Wins: 2}
	if len(rows) != 10 || rows[0] != want || rows[9].Rank != 10 {
		t.Fatalf("wrong ranking: %+v", rows)
	}
}
