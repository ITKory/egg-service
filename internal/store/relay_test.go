package store

import (
	"chaos-egg/internal/game"
	"strings"
	"testing"
)

func TestRestoredScoresIncludeUnrankedPlayers(t *testing.T) {
	repo := setupTestRepository(t)
	ctx := t.Context()
	for _, id := range []string{"a", "b", "c", "d", "e", "f", "g", "h", "i", "j"} {
		recordClicks(t, repo, ctx, id, id, 2)
	}
	recordClicks(t, repo, ctx, "last", "last", 1)
	snapshot, err := repo.RelayScores(ctx, []game.ConnectedUser{
		{UserID: "last"}, {UserID: "new"}, {UserID: "a"},
	})
	if err != nil {
		t.Fatal(err)
	}
	scores := snapshot.Scores
	if len(scores) != 3 || scores["last"] != 1 || scores["new"] != 0 || scores["a"] != 2 {
		t.Fatalf("wrong per-connection scores: %v", scores)
	}
}

func TestRelayRecoveryOrdersClicksAcrossRollback(t *testing.T) {
	ctx := t.Context()
	repo := setupTestRepository(t)
	users := []game.ConnectedUser{{UserID: "a"}}
	click := func() game.ClickCounters {
		t.Helper()
		counters, err := repo.RecordClick(ctx, "a", "Alice")
		if err != nil {
			t.Fatal(err)
		}
		return counters
	}
	before := click()
	first, err := repo.RelayScores(ctx, users)
	if err != nil {
		t.Fatal(err)
	}
	after := click()
	if first.Epoch <= before.ScoreEpoch || first.Epoch != after.ScoreEpoch ||
		first.Scores["a"] != 1 || after.User != 2 {
		t.Fatalf("order mismatch: before=%+v snapshot=%+v after=%+v", before, first, after)
	}

	// Redis lost both the stream and its counters. The connection survives.
	if err := repo.rdb.Del(ctx, repo.relayKey, repo.gameStateKey, repo.leaderboardKey).Err(); err != nil {
		t.Fatal(err)
	}
	second, err := repo.RelayScores(ctx, users)
	if err != nil {
		t.Fatal(err)
	}
	newHit := click()
	if second.Epoch <= after.ScoreEpoch || newHit.ScoreEpoch != second.Epoch ||
		second.Scores["a"] != 0 || newHit.User != 1 {
		t.Fatalf("rollback order mismatch: snapshot=%+v new=%+v", second, newHit)
	}
}

func TestConcurrentRelayRecoveryCuts(t *testing.T) {
	ctx := t.Context()
	repo := setupTestRepository(t)
	// Race each snapshot against one click. Both orders are valid, provided
	// the captured score and the stamp on the click agree on that order.
	type result struct {
		hit game.ClickCounters
		err error
	}
	for i := 0; i < 16; i++ {
		ack := make(chan result, 1)
		go func() {
			hit, err := repo.RecordClick(ctx, "a", "Alice")
			ack <- result{hit, err}
		}()
		snapshot, err := repo.RelayScores(ctx, []game.ConnectedUser{{UserID: "a"}})
		click := <-ack
		if err != nil || click.err != nil {
			t.Fatalf("read=%v click=%v", err, click.err)
		}
		included := click.hit.User == snapshot.Scores["a"]
		if included != (click.hit.ScoreEpoch < snapshot.Epoch) {
			t.Fatalf("inconsistent recovery cut: click=%+v snapshot=%+v", click.hit, snapshot)
		}
	}
}

func TestRecentHitsIsolatedTail(t *testing.T) {
	ctx := t.Context()
	other := setupTestRepository(t)
	repo := NewGameRepository(other.rdb, "room-a")
	recordClicks(t, repo, ctx, "a", "Alice", 2)
	recordClicks(t, repo, ctx, "b", "Bob", 1)
	recordClicks(t, other, ctx, "c", "Carol", 1)

	hits, err := repo.RecentHits(ctx, 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 2 || hits[0].UserID != "a" || hits[0].Total != 2 ||
		hits[1].UserID != "b" || hits[1].Total != 3 {
		t.Fatalf("want room-a hits 2 and 3, oldest first, got %+v", hits)
	}
	if hits[0].At.IsZero() || hits[1].At.Before(hits[0].At) || hits[0].ID == hits[1].ID {
		t.Fatalf("invalid stream times or IDs: %+v", hits)
	}
}

func TestReadHitsResumesAfterTail(t *testing.T) {
	ctx := t.Context()
	repo := setupTestRepository(t)
	recordClicks(t, repo, ctx, "a", "Alice", 1)
	tail, err := repo.RecentHits(ctx, 1)
	if err != nil || len(tail) != 1 {
		t.Fatalf("initial tail: %+v, err=%v", tail, err)
	}

	// These hits arrive after the snapshot but before the reader subscribes.
	recordClicks(t, repo, ctx, "b", "Bob", 2)
	hits, err := repo.ReadHits(ctx, tail[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 2 || hits[0].Total != 2 || hits[1].Total != 3 ||
		hits[0].UserID != "b" || hits[1].UserID != "b" {
		t.Fatalf("want only the two hits after the cursor, got %+v", hits)
	}
}

func TestRelayWrongTypePreservesScores(t *testing.T) {
	ctx := t.Context()
	repo := setupTestRepository(t)
	recordClicks(t, repo, ctx, "a", "Alice", 1)
	if err := repo.rdb.Set(ctx, repo.relayKey, "wrong type", 0).Err(); err != nil {
		t.Fatal(err)
	}

	_, err := repo.RecordClick(ctx, "a", "Changed name")
	if err == nil || !strings.Contains(err.Error(), "EGG_RELAY_WRONGTYPE") {
		t.Fatalf("want relay type error, got %v", err)
	}
	if total, err := repo.GetClicks(ctx); err != nil || total != 1 {
		t.Fatalf("global score after rejection: %d, err=%v", total, err)
	}
	rows, err := repo.GetLeaderboard(ctx, 1)
	if err != nil || len(rows) != 1 || rows[0].Score != 1 || rows[0].Username != "Alice" {
		t.Fatalf("leaderboard after rejection: %+v, err=%v", rows, err)
	}
}
