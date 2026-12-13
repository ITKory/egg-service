package store

import (
	"fmt"
	"sync"
	"testing"
	"time"

	"chaos-egg/internal/game"
)

func TestRecordWinIndependentOfClicksAndOtherRooms(t *testing.T) {
	repo, server := leaderboardFixture(t)
	ctx := t.Context()
	recordClicks(t, repo, ctx, "alice", "Alice", 2)
	win := func(round, theme string, want game.WinReceipt) {
		t.Helper()
		got, err := repo.RecordWin(ctx, "alice", "Alice", round, theme)
		if err != nil || got != want {
			t.Fatalf("%s %s: got %+v, want %+v, err=%v", round, theme, got, want, err)
		}
	}
	win("r1", "terminal", game.WinReceipt{Awarded: true, Wins: 1, Count: 1})
	win("r1", "terminal", game.WinReceipt{Wins: 1, Count: 1})
	win("r1", "win95", game.WinReceipt{Wins: 1})
	win("r2", "win95", game.WinReceipt{Awarded: true, Wins: 2, Count: 1})
	win("r3", "terminal", game.WinReceipt{Awarded: true, Wins: 3, Count: 2})
	if got, err := repo.GetClicks(ctx); err != nil || got != 2 {
		t.Fatalf("click total changed: %d, %v", got, err)
	}
	if rows, err := repo.GetLeaderboard(ctx, 1); err != nil || len(rows) != 1 || rows[0].Score != 2 {
		t.Fatalf("click board changed: %+v, %v", rows, err)
	}
	other := NewGameRepository(repo.rdb, "other")
	if rows, err := other.GetWins(ctx, 10); err != nil || len(rows) != 0 {
		t.Fatalf("room isolation: %+v, %v", rows, err)
	}
	if receipt, err := other.RecordWin(ctx, "alice", "Other", "r1", "terminal"); err != nil || !receipt.Awarded || receipt.Wins != 1 {
		t.Fatalf("unrelated claim blocked: %+v, %v", receipt, err)
	}
	server.FastForward(299 * time.Second)
	win("r1", "terminal", game.WinReceipt{Wins: 3, Count: 2})
	server.FastForward(time.Second)
	if n, err := repo.rdb.Exists(ctx, repo.winsKey+":claim:r1/alice").Result(); err != nil || n != 0 {
		t.Fatalf("claim key not expired: %d, %v", n, err)
	}
	if rows, err := repo.GetWins(ctx, 1); err != nil || len(rows) != 1 || rows[0].Wins != 3 {
		t.Fatalf("wins expired: %+v, %v", rows, err)
	}
}

func TestConcurrentThemeSwitchAwardsOnce(t *testing.T) {
	repo := setupTestRepository(t)
	ctx := t.Context()
	const attempts = 18
	themes := []string{"terminal", "win95", "y2k", "resonant", "cringe", "minimal"}
	var wg sync.WaitGroup
	results := make(chan game.WinReceipt, attempts)
	for i := range attempts {
		wg.Go(func() {
			got, err := repo.RecordWin(ctx, "a", "Alice", "shared", themes[i%len(themes)])
			if err != nil {
				t.Error(err)
				return
			}
			results <- got
		})
	}
	wg.Wait()
	close(results)
	awards := 0
	for got := range results {
		if got.Wins != 1 {
			t.Fatalf("duplicate win: %+v", got)
		}
		if got.Awarded {
			awards++
		}
	}
	if awards != 1 {
		t.Fatalf("awarded %d times", awards)
	}
	if other, err := repo.RecordWin(ctx, "b", "Bob", "shared", "win95"); err != nil || !other.Awarded {
		t.Fatalf("blocked another player: %+v, %v", other, err)
	}
}

func TestWinRejectsBadDataBeforeWriting(t *testing.T) {
	repo := setupTestRepository(t)
	ctx := t.Context()
	for _, args := range [][3]string{{"bad/id", "r1", "win95"}, {"a", "", "win95"}, {"a", "r1", "unknown"}} {
		if _, err := repo.RecordWin(ctx, args[0], "Alice", args[1], args[2]); err == nil {
			t.Fatalf("accepted invalid identifiers %v", args)
		}
	}
	key := repo.winsKey + ":themes"
	for i, raw := range []string{"-1", "1.1", "00", "2"} {
		if err := repo.rdb.HSet(ctx, key, "a/win95", raw).Err(); err != nil {
			t.Fatal(err)
		}
		if _, err := repo.RecordWin(ctx, "a", "Alice", fmt.Sprint(i), "win95"); err == nil {
			t.Fatalf("accepted invalid count %q", raw)
		}
	}
	if rows, err := repo.GetWins(ctx, 1); err != nil || len(rows) != 0 {
		t.Fatalf("partial write: %+v, %v", rows, err)
	}
}
