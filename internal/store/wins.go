package store

import (
	"context"
	"errors"
	"fmt"

	"chaos-egg/internal/game"

	"github.com/redis/go-redis/v9"
)

var _ game.WinStore = (*GameRepository)(nil)

// Check all key types and counters before the first mutation. A failed Lua
// command would otherwise leave earlier writes in place. The claim key is
// shared across themes and outlives the 16-second round and its retries.
var recordWinScript = redis.NewScript(`
local expected = {"zset", "hash", "hash", "string"}
for i, kind in ipairs(expected) do
    local t = redis.call("TYPE", KEYS[i])
    if type(t) == "table" then t = t.ok end
    if t ~= "none" and t ~= kind then
        return redis.error_reply("EGG_WIN_WRONGTYPE")
    end
end

local wins = tonumber(redis.call("ZSCORE", KEYS[1], ARGV[1]) or "0")
local raw = redis.call("HGET", KEYS[2], ARGV[4]) or "0"
local count = tonumber(raw)
local limit = 9007199254740991
if not wins or wins < 0 or wins > limit or wins % 1 ~= 0
    or not count or count > wins
    or (raw ~= "0" and not string.match(raw, "^[1-9]%d*$")) then
    return redis.error_reply("EGG_INVALID_WINS")
end
if redis.call("EXISTS", KEYS[4]) ~= 0 then
    return {0, wins, count}
end
if wins == limit then
    return redis.error_reply("EGG_WIN_OVERFLOW")
end

redis.call("ZINCRBY", KEYS[1], 1, ARGV[1])
redis.call("HINCRBY", KEYS[2], ARGV[4], 1)
if ARGV[2] ~= "" then
    redis.call("HSET", KEYS[3], ARGV[1], ARGV[2])
end
redis.call("SET", KEYS[4], ARGV[3], "EX", 300)
return {1, wins + 1, count + 1}
`)

func (r *GameRepository) RecordWin(
	ctx context.Context,
	userID, username, roundID, theme string,
) (game.WinReceipt, error) {
	if err := game.ValidateWin(userID, username, roundID, theme); err != nil {
		return game.WinReceipt{}, err
	}
	// IDs may contain colons. Slashes cannot occur in any of the fields.
	keys := []string{
		r.winsKey, r.winsKey + ":themes", r.leaderboardName,
		r.winsKey + ":claim:" + roundID + "/" + userID,
	}
	data, err := recordWinScript.Run(ctx, r.rdb, keys, userID, username, theme, userID+"/"+theme).Int64Slice()
	if err != nil {
		return game.WinReceipt{}, fmt.Errorf("record win: %w", err)
	}
	if len(data) != 3 || (data[0] != 0 && data[0] != 1) {
		return game.WinReceipt{}, errors.New("invalid win receipt")
	}
	return game.WinReceipt{Awarded: data[0] == 1, Wins: data[1], Count: data[2]}, nil
}

func (r *GameRepository) GetWins(ctx context.Context, top int) ([]game.WinEntry, error) {
	entries, err := r.rankedPlayers(ctx, r.winsKey, top)
	if err != nil {
		return nil, fmt.Errorf("read wins: %w", err)
	}
	wins := make([]game.WinEntry, len(entries))
	for i, row := range entries {
		wins[i] = game.WinEntry{
			Rank: row.Rank, UserID: row.UserID, Username: row.Username, Wins: row.Score,
		}
	}
	return wins, nil
}
