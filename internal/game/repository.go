package game

import "context"

type Repository interface {
	RecordClick(ctx context.Context, userID, username string) (ClickCounters, error)
	GetClicks(ctx context.Context) (int64, error)
	GetLeaderboard(ctx context.Context, top int) ([]LeaderboardEntry, error)
}

type ClickCounters struct {
	ScoreEpoch uint64
	Total      int64
	User       int64
}

type LeaderboardEntry struct {
	Rank     int
	UserID   string
	Username string
	Score    int64
}
