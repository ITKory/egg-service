package store

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"sync"

	"chaos-egg/internal/game"

	"github.com/redis/go-redis/v9"
)

const (
	defaultGameStateKey        = "game:state"
	defaultLeaderboardKey      = "leaderboard:global"
	defaultLeaderboardNamesKey = "leaderboard:names"
	clicksField                = "clicks"
	maxExactRedisScore         = float64(1<<53 - 1)
)

var recordClickScript = redis.NewScript(`
local function key_type(key)
    local reply = redis.call("TYPE", key)
    if type(reply) == "table" then
        return reply["ok"]
    end
    return reply
end

local state_type = key_type(KEYS[1])
if state_type ~= "none" and state_type ~= "hash" then
    return redis.error_reply("EGG_STATE_WRONGTYPE")
end

local leaderboard_type = key_type(KEYS[2])
if leaderboard_type ~= "none" and leaderboard_type ~= "zset" then
    return redis.error_reply("EGG_LEADERBOARD_WRONGTYPE")
end

local names_type = key_type(KEYS[3])
if names_type ~= "none" and names_type ~= "hash" then
    return redis.error_reply("EGG_NAMES_WRONGTYPE")
end

local relay_type = key_type(KEYS[4])
if relay_type ~= "none" and relay_type ~= "stream" then
    return redis.error_reply("EGG_RELAY_WRONGTYPE")
end

local current_score = redis.call("ZSCORE", KEYS[2], ARGV[2])
if current_score then
    local numeric_score = tonumber(current_score)
    if not numeric_score
        or numeric_score < 0
        or numeric_score % 1 ~= 0
        or numeric_score >= 9007199254740991 then
        return redis.error_reply("EGG_INVALID_SCORE")
    end
end

local previous = redis.call("HGET", KEYS[1], ARGV[1])
redis.call("HINCRBY", KEYS[1], ARGV[1], 1)
-- Read the exact decimal string instead of rounding an int64 through Lua.
local total = redis.call("HGET", KEYS[1], ARGV[1])
local hit = redis.pcall("XADD", KEYS[4], "MAXLEN", 1024, "*", "total", total, "user", ARGV[2])
-- Script errors do not roll back writes, e.g. when stream IDs are exhausted.
if type(hit) == "table" and hit.err then
    if previous then
        redis.call("HSET", KEYS[1], ARGV[1], previous)
    else
        redis.call("HDEL", KEYS[1], ARGV[1])
    end
    return hit
end
redis.call("ZINCRBY", KEYS[2], 1, ARGV[2])
if ARGV[3] ~= "" then
    redis.call("HSET", KEYS[3], ARGV[2], ARGV[3])
end

return {total, redis.call("ZSCORE", KEYS[2], ARGV[2])}
`)

type GameRepository struct {
	rdb             *redis.Client
	gameStateKey    string
	leaderboardKey  string
	leaderboardName string
	winsKey         string
	relayKey        string

	// Every connection writes its score through one replica. Only recovery
	// needs exclusive access to order its snapshot against concurrent clicks.
	scoreMu    sync.RWMutex
	scoreEpoch uint64
}

func NewGameRepository(rdb *redis.Client, keyPrefix string) *GameRepository {
	prefix := strings.Trim(strings.TrimSpace(keyPrefix), ":")
	key := func(value string) string {
		if prefix == "" {
			return value
		}
		return prefix + ":" + value
	}

	return &GameRepository{
		rdb:             rdb,
		gameStateKey:    key(defaultGameStateKey),
		leaderboardKey:  key(defaultLeaderboardKey),
		leaderboardName: key(defaultLeaderboardNamesKey),
		winsKey:         key("leaderboard:wins"),
		relayKey:        key("game:relay"),
	}
}

var _ game.Repository = (*GameRepository)(nil)

func (r *GameRepository) RecordClick(
	ctx context.Context,
	userID string,
	username string,
) (game.ClickCounters, error) {
	r.scoreMu.RLock()
	defer r.scoreMu.RUnlock()
	result, err := recordClickScript.Run(
		ctx,
		r.rdb,
		[]string{
			r.gameStateKey,
			r.leaderboardKey,
			r.leaderboardName,
			r.relayKey,
		},
		clicksField,
		userID,
		username,
	).Slice()
	if err != nil {
		return game.ClickCounters{}, fmt.Errorf("execute click script: %w", err)
	}
	if len(result) != 2 {
		return game.ClickCounters{}, fmt.Errorf(
			"click script returned %d values instead of 2",
			len(result),
		)
	}

	totalClicks, err := integerReply(result[0])
	if err != nil {
		return game.ClickCounters{}, fmt.Errorf(
			"parse global click count: %w",
			err,
		)
	}
	userScore, err := scoreReply(result[1])
	if err != nil {
		return game.ClickCounters{}, fmt.Errorf(
			"parse user click count: %w",
			err,
		)
	}

	return game.ClickCounters{
		ScoreEpoch: r.scoreEpoch,
		Total:      totalClicks,
		User:       userScore,
	}, nil
}

func (r *GameRepository) GetClicks(ctx context.Context) (int64, error) {
	value, err := r.rdb.HGet(ctx, r.gameStateKey, clicksField).Result()
	if err == redis.Nil {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("read click count: %w", err)
	}

	clicks, err := strconv.ParseInt(value, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("parse click count %q: %w", value, err)
	}
	return clicks, nil
}

func (r *GameRepository) GetLeaderboard(ctx context.Context, top int) ([]game.LeaderboardEntry, error) {
	return r.rankedPlayers(ctx, r.leaderboardKey, top)
}

func (r *GameRepository) rankedPlayers(ctx context.Context, key string, top int) ([]game.LeaderboardEntry, error) {
	if top <= 0 {
		return nil, errors.New("leaderboard limit must be positive")
	}

	results, err := r.rdb.ZRevRangeWithScores(
		ctx,
		key,
		0,
		int64(top-1),
	).Result()
	if err != nil {
		return nil, fmt.Errorf("read leaderboard scores: %w", err)
	}

	userIDs := make([]string, 0, len(results))
	for i, z := range results {
		userID, ok := z.Member.(string)
		if !ok {
			return nil, fmt.Errorf(
				"leaderboard member at position %d is not a string",
				i,
			)
		}
		userIDs = append(userIDs, userID)
	}

	names := make([]any, 0)
	if len(userIDs) > 0 {
		names, err = r.rdb.HMGet(ctx, r.leaderboardName, userIDs...).Result()
		if err != nil {
			return nil, fmt.Errorf("read leaderboard names: %w", err)
		}
	}

	entries := make([]game.LeaderboardEntry, 0, len(results))
	for i, z := range results {
		score, err := integerScore(z.Score)
		if err != nil {
			return nil, fmt.Errorf(
				"invalid leaderboard score for user %q: %w",
				userIDs[i],
				err,
			)
		}

		username, _ := names[i].(string)
		entries = append(entries, game.LeaderboardEntry{
			Rank:     i + 1,
			UserID:   userIDs[i],
			Username: username,
			Score:    score,
		})
	}

	return entries, nil
}

func integerScore(score float64) (int64, error) {
	if math.IsNaN(score) ||
		math.IsInf(score, 0) ||
		score < 0 ||
		score > maxExactRedisScore ||
		math.Trunc(score) != score {
		return 0, fmt.Errorf(
			"leaderboard score %.17g is not a non-negative exact integer",
			score,
		)
	}

	return int64(score), nil
}

func integerReply(value any) (int64, error) {
	text, err := textReply(value)
	if err != nil {
		return 0, err
	}

	parsed, err := strconv.ParseInt(text, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("parse integer %q: %w", text, err)
	}
	return parsed, nil
}

func scoreReply(value any) (int64, error) {
	text, err := textReply(value)
	if err != nil {
		return 0, err
	}

	score, err := strconv.ParseFloat(text, 64)
	if err != nil {
		return 0, fmt.Errorf("parse score %q: %w", text, err)
	}
	return integerScore(score)
}

func textReply(value any) (string, error) {
	switch value := value.(type) {
	case string:
		return value, nil
	case []byte:
		return string(value), nil
	case int64:
		return strconv.FormatInt(value, 10), nil
	default:
		return "", fmt.Errorf("unexpected Redis reply type %T", value)
	}
}
