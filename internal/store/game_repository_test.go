package store

import (
	"context"
	"testing"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
)

func setupTestRepository(t *testing.T) *GameRepository {
	t.Helper()

	mr, err := miniredis.Run()
	if err != nil {
		t.Fatalf("Failed to start miniredis: %v", err)
	}
	t.Cleanup(mr.Close)

	rdb := redis.NewClient(&redis.Options{
		Addr: mr.Addr(),
	})
	t.Cleanup(func() {
		_ = rdb.Close()
	})

	return NewGameRepository(rdb, "")
}

func TestGameRepository_RecordAndGetClicks(t *testing.T) {
	repository := setupTestRepository(t)
	ctx := context.Background()

	for i := 0; i < 42; i++ {
		if _, err := repository.RecordClick(ctx, "user_1", "Alice"); err != nil {
			t.Fatalf("RecordClick failed: %v", err)
		}
	}

	loaded, err := repository.GetClicks(ctx)
	if err != nil {
		t.Fatalf("GetClicks failed: %v", err)
	}

	if loaded != 42 {
		t.Errorf("Expected 42, got %d", loaded)
	}
}

func TestGameRepository_Leaderboard(t *testing.T) {
	repository := setupTestRepository(t)
	ctx := context.Background()

	recordClicks(t, repository, ctx, "user_1", "Alice", 10)
	recordClicks(t, repository, ctx, "user_2", "Bob", 30)
	recordClicks(t, repository, ctx, "user_3", "Carol", 20)

	entries, err := repository.GetLeaderboard(ctx, 2)
	if err != nil {
		t.Fatalf("GetLeaderboard failed: %v", err)
	}

	if len(entries) != 2 {
		t.Fatalf("Expected 2 entries, got %d", len(entries))
	}
	if entries[0].UserID != "user_2" || entries[0].Username != "Bob" || entries[0].Score != 30 {
		t.Errorf("First place should be user_2 with 30 clicks")
	}
	if entries[1].UserID != "user_3" || entries[1].Username != "Carol" || entries[1].Score != 20 {
		t.Errorf("Second place should be user_3 with 20 clicks")
	}
}

func TestGameRepository_RecordClickUserCount(t *testing.T) {
	repository := setupTestRepository(t)
	ctx := context.Background()

	counters, err := repository.RecordClick(ctx, "user_1", "Alice")
	if err != nil {
		t.Fatalf("RecordClick failed: %v", err)
	}
	if counters.User != 1 {
		t.Fatalf("Expected first increment to return 1, got %d", counters.User)
	}

	counters, err = repository.RecordClick(ctx, "user_1", "Alice")
	if err != nil {
		t.Fatalf("RecordClick failed: %v", err)
	}
	if counters.User != 2 {
		t.Fatalf("Expected second increment to return 2, got %d", counters.User)
	}
}

func recordClicks(
	t *testing.T,
	repository *GameRepository,
	ctx context.Context,
	userID string,
	username string,
	count int,
) {
	t.Helper()

	for i := 0; i < count; i++ {
		if _, err := repository.RecordClick(ctx, userID, username); err != nil {
			t.Fatalf("RecordClick %s failed: %v", userID, err)
		}
	}
}
