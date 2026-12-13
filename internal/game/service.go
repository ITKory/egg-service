package game

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

var (
	ErrRateLimited     = errors.New("click rejected by rate limit")
	ErrInvalidUser     = errors.New("invalid user id")
	ErrInvalidUsername = errors.New("invalid username")
	ErrInvalidLimit    = errors.New("leaderboard limit must be positive")
)

const (
	clickInterval       = 50 * time.Millisecond
	maxUserIDLength     = 128
	maxUsernameLength   = 80
	maxRateLimitEntries = 100_000
)

type ClickResult struct {
	ScoreEpoch     uint64
	NewCount       int64
	UserClicks     int64
	TriggeredEvent *GameEvent
}

type GameEvent struct {
	Code    string
	Message string
}

type Service struct {
	repository Repository

	mu          sync.Mutex
	lastClickAt map[string]time.Time
}

func NewService(repository Repository) (*Service, error) {
	if repository == nil {
		return nil, errors.New("game repository is required")
	}

	return &Service{
		repository:  repository,
		lastClickAt: make(map[string]time.Time),
	}, nil
}

func (s *Service) ProcessClick(
	ctx context.Context,
	userID string,
	username string,
) (*ClickResult, error) {
	userID = strings.TrimSpace(userID)
	if !validUserID(userID) {
		return nil, ErrInvalidUser
	}
	username = strings.TrimSpace(username)
	if !utf8.ValidString(username) ||
		utf8.RuneCountInString(username) > maxUsernameLength {
		return nil, ErrInvalidUsername
	}

	clickAt, allowed := s.reserveClick(userID)
	if !allowed {
		return nil, ErrRateLimited
	}

	counters, err := s.repository.RecordClick(ctx, userID, username)
	if err != nil {
		s.releaseClick(userID, clickAt)
		return nil, fmt.Errorf("record click: %w", err)
	}

	return &ClickResult{
		ScoreEpoch:     counters.ScoreEpoch,
		NewCount:       counters.Total,
		UserClicks:     counters.User,
		TriggeredEvent: evolutionEvent(counters.Total),
	}, nil
}

func (s *Service) GetClicks(ctx context.Context) (int64, error) {
	clicks, err := s.repository.GetClicks(ctx)
	if err != nil {
		return 0, fmt.Errorf("get click count: %w", err)
	}
	return clicks, nil
}

func (s *Service) GetLeaderboard(
	ctx context.Context,
	limit int,
) ([]LeaderboardEntry, error) {
	if limit <= 0 {
		return nil, ErrInvalidLimit
	}
	if limit > 100 {
		limit = 100
	}

	entries, err := s.repository.GetLeaderboard(ctx, limit)
	if err != nil {
		return nil, fmt.Errorf("get leaderboard: %w", err)
	}
	return entries, nil
}

func (s *Service) reserveClick(userID string) (time.Time, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()

	now := time.Now()
	if lastClick, exists := s.lastClickAt[userID]; exists {
		if now.Sub(lastClick) < clickInterval {
			return time.Time{}, false
		}
	} else if len(s.lastClickAt) >= maxRateLimitEntries {
		return time.Time{}, false
	}

	s.lastClickAt[userID] = now
	return now, true
}

func validUserID(userID string) bool {
	if len(userID) == 0 || len(userID) > maxUserIDLength {
		return false
	}

	for i := 0; i < len(userID); i++ {
		character := userID[i]
		if (character >= 'a' && character <= 'z') ||
			(character >= 'A' && character <= 'Z') ||
			(character >= '0' && character <= '9') {
			continue
		}

		switch character {
		case '.', '_', ':', '-':
			continue
		default:
			return false
		}
	}

	return true
}

func (s *Service) releaseClick(userID string, clickAt time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if reservedAt, exists := s.lastClickAt[userID]; exists &&
		reservedAt.Equal(clickAt) {
		delete(s.lastClickAt, userID)
	}
}

func evolutionEvent(count int64) *GameEvent {
	if count > 0 && count%100 == 0 {
		return &GameEvent{
			Code:    "EVOLUTION",
			Message: "The shell is starting to crack!",
		}
	}
	return nil
}

func (s *Service) CleanupStaleEntries(maxAge time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()

	now := time.Now()
	for userID, lastClick := range s.lastClickAt {
		if now.Sub(lastClick) > maxAge {
			delete(s.lastClickAt, userID)
		}
	}
}
