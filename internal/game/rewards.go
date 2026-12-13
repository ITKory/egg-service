package game

import (
	"context"
	"errors"
	"strings"
	"unicode/utf8"
)

var ErrWinsUnavailable = errors.New("win storage unavailable")

type WinEntry struct {
	Rank     int    `json:"rank"`
	UserID   string `json:"userId"`
	Username string `json:"username"`
	Wins     int64  `json:"wins"`
}

type WinReceipt struct {
	Awarded bool
	Wins    int64
	Count   int64
}

type WinReader interface {
	GetWins(ctx context.Context, top int) ([]WinEntry, error)
}

type WinStore interface {
	WinReader
	RecordWin(ctx context.Context, userID, username, roundID, theme string) (WinReceipt, error)
}

// ValidateWin limits the identifiers used in Redis keys and rejects unknown
// themes. The game engine alone decides whether the challenge was completed.
func ValidateWin(userID, username, roundID, theme string) error {
	if !validUserID(userID) {
		return ErrInvalidUser
	}
	if !utf8.ValidString(username) || utf8.RuneCountInString(username) > maxUsernameLength {
		return ErrInvalidUsername
	}
	if !validUserID(roundID) {
		return errors.New("invalid win round")
	}
	if challengeGoals[theme] == 0 {
		return errors.New("invalid win theme")
	}
	return nil
}

func (s *Service) RecordWin(ctx context.Context, userID, username, roundID, theme string) (WinReceipt, error) {
	store, ok := s.repository.(WinStore)
	if !ok {
		return WinReceipt{}, ErrWinsUnavailable
	}
	return store.RecordWin(ctx, userID, strings.TrimSpace(username), roundID, theme)
}

func (s *Service) GetWins(ctx context.Context, top int) ([]WinEntry, error) {
	if top <= 0 {
		return nil, ErrInvalidLimit
	}
	reader, ok := s.repository.(WinReader)
	if !ok {
		return nil, ErrWinsUnavailable
	}
	return reader.GetWins(ctx, min(top, 100))
}
