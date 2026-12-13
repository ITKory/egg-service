package store

import (
	"context"
	"fmt"
	"slices"
	"testing"

	"chaos-egg/internal/game"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
)

func leaderboardFixture(tb testing.TB) (*GameRepository, *miniredis.Miniredis) {
	tb.Helper()
	server := miniredis.RunT(tb)
	client := redis.NewClient(&redis.Options{Addr: server.Addr()})
	tb.Cleanup(func() { _ = client.Close() })

	// Keep connection setup and protocol negotiation out of the command counts.
	if err := client.Ping(tb.Context()).Err(); err != nil {
		tb.Fatal(err)
	}
	return NewGameRepository(client, "test"), server
}

func TestGetLeaderboardBatchLookup(t *testing.T) {
	repo, server := leaderboardFixture(t)

	check := func(top, commands int, want ...game.LeaderboardEntry) {
		t.Helper()
		before := server.CommandCount()
		got, err := repo.GetLeaderboard(t.Context(), top)
		if err != nil {
			t.Fatal(err)
		}
		if count := server.CommandCount() - before; count != commands {
			t.Errorf("top %d: got %d Redis commands, want %d", top, count, commands)
		}
		if !slices.Equal(got, want) {
			t.Errorf("top %d: got %+v, want %+v", top, got, want)
		}
	}

	check(3, 1)
	for id, score := range map[string]float64{"a": 20, "b": 30, "c": 40, "d": 10} {
		if _, err := server.ZAdd(repo.leaderboardKey, score, id); err != nil {
			t.Fatal(err)
		}
	}
	// The missing name in the middle must not shift the remaining names.
	server.HSet(repo.leaderboardName, "a", "Alice", "c", "Carol", "d", "Dave")
	check(3, 2,
		game.LeaderboardEntry{Rank: 1, UserID: "c", Username: "Carol", Score: 40},
		game.LeaderboardEntry{Rank: 2, UserID: "b", Username: "", Score: 30},
		game.LeaderboardEntry{Rank: 3, UserID: "a", Username: "Alice", Score: 20},
	)
}

// Compare the production read with one HGET per player on the same named dataset.
func BenchmarkGetLeaderboard(b *testing.B) {
	repo, server := leaderboardFixture(b)
	for i := 1; i <= 1000; i++ {
		id := fmt.Sprintf("player-%d", i)
		if _, err := server.ZAdd(repo.leaderboardKey, float64(i), id); err != nil {
			b.Fatal(err)
		}
		server.HSet(repo.leaderboardName, id, "name-"+id)
	}

	for _, top := range []int{10, 100, 1000} {
		benchmark := func(b *testing.B, read func(context.Context, int) ([]game.LeaderboardEntry, error)) {
			ctx := b.Context()
			before := server.CommandCount()
			for b.Loop() {
				entries, err := read(ctx, top)
				if err != nil || len(entries) != top {
					b.Fatalf("got %d entries, want %d, err=%v", len(entries), top, err)
				}
			}
			b.ReportMetric(float64(server.CommandCount()-before)/float64(b.N), "commands/op")
		}

		b.Run(fmt.Sprintf("top=%d/HMGET", top), func(b *testing.B) {
			benchmark(b, repo.GetLeaderboard)
		})
		b.Run(fmt.Sprintf("top=%d/HGET", top), func(b *testing.B) {
			benchmark(b, repo.leaderboardOneNameAtATime)
		})
	}
}

func (r *GameRepository) leaderboardOneNameAtATime(ctx context.Context, top int) ([]game.LeaderboardEntry, error) {
	rows, err := r.rdb.ZRevRangeWithScores(ctx, r.leaderboardKey, 0, int64(top-1)).Result()
	if err != nil {
		return nil, err
	}
	entries := make([]game.LeaderboardEntry, len(rows))
	for i, row := range rows {
		id := row.Member.(string)
		name, err := r.rdb.HGet(ctx, r.leaderboardName, id).Result()
		if err != nil {
			return nil, err
		}
		entries[i] = game.LeaderboardEntry{Rank: i + 1, UserID: id, Username: name, Score: int64(row.Score)}
	}
	return entries, nil
}
