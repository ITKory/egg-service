package store

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"chaos-egg/internal/game"

	"github.com/redis/go-redis/v9"
)

var _ game.RelaySource = (*GameRepository)(nil)

// RelayScores is used only when the stream is restored. Fetching the
// top ten alone cannot recover the score of an unranked connection.
func (r *GameRepository) RelayScores(ctx context.Context, users []game.ConnectedUser) (*game.ScoreSnapshot, error) {
	if len(users) == 0 {
		return nil, nil
	}
	ids := make([]string, len(users))
	for i, user := range users {
		ids[i] = user.UserID
	}
	r.scoreMu.Lock()
	defer r.scoreMu.Unlock()
	values, err := r.rdb.ZMScore(ctx, r.leaderboardKey, ids...).Result()
	if err != nil {
		return nil, fmt.Errorf("read relay scores: %w", err)
	}
	scores := make(map[string]int64, len(ids))
	for i, value := range values {
		score, err := integerScore(value)
		if err != nil {
			return nil, err
		}
		scores[ids[i]] = score
	}
	r.scoreEpoch++
	return &game.ScoreSnapshot{Epoch: r.scoreEpoch, Scores: scores}, nil
}

func (r *GameRepository) RelayTime(ctx context.Context) (time.Time, error) {
	return r.rdb.Time(ctx).Result()
}

// RecentHits restores a bounded tail, ordered the same way as ReadHits.
func (r *GameRepository) RecentHits(ctx context.Context, limit int64) ([]game.RelayHit, error) {
	if limit <= 0 {
		return nil, game.ErrInvalidLimit
	}
	messages, err := r.rdb.XRevRangeN(ctx, r.relayKey, "+", "-", limit).Result()
	if err != nil {
		return nil, fmt.Errorf("read relay tail: %w", err)
	}
	slices.Reverse(messages)
	return relayHits(messages)
}

// ReadHits uses a private cursor per replica. Consumer groups would split
// the clicks across replicas instead of sending every hit to each game.
func (r *GameRepository) ReadHits(ctx context.Context, after string) ([]game.RelayHit, error) {
	if after == "" {
		after = "0-0"
	}
	streams, err := r.rdb.XRead(ctx, &redis.XReadArgs{
		Streams: []string{r.relayKey, after},
		Count:   128,
		Block:   500 * time.Millisecond,
	}).Result()
	if errors.Is(err, redis.Nil) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read relay stream: %w", err)
	}
	if len(streams) == 0 {
		return nil, nil
	}
	return relayHits(streams[0].Messages)
}

func relayHits(messages []redis.XMessage) ([]game.RelayHit, error) {
	hits := make([]game.RelayHit, 0, len(messages))
	for _, message := range messages {
		ms, _, found := strings.Cut(message.ID, "-")
		timestamp, err := strconv.ParseInt(ms, 10, 64)
		if !found || err != nil || timestamp < 0 {
			return nil, fmt.Errorf("invalid relay ID %q", message.ID)
		}
		total, err := integerReply(message.Values["total"])
		if err != nil || total < 1 {
			return nil, fmt.Errorf("invalid relay total at %s", message.ID)
		}
		user, ok := message.Values["user"].(string)
		if !ok || user == "" {
			return nil, fmt.Errorf("invalid relay user at %s", message.ID)
		}
		hits = append(hits, game.RelayHit{
			ID:     message.ID,
			Total:  total,
			UserID: user,
			At:     time.UnixMilli(timestamp),
		})
	}
	return hits, nil
}
