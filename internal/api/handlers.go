package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"chaos-egg/internal/game"

	"go.uber.org/zap"
)

const leaderboardLimit = 10

type GameReader interface {
	GetClicks(context.Context) (int64, error)
	GetLeaderboard(context.Context, int) ([]game.LeaderboardEntry, error)
}

type EventReader interface {
	GetActiveEvent() *game.ActiveEvent
}

type PresenceReader interface {
	Presence(context.Context) (game.PresenceSnapshot, error)
}

type Handlers struct {
	game     GameReader
	events   EventReader
	presence PresenceReader
	logger   *zap.Logger
}

func NewHandlers(
	gameService GameReader,
	events EventReader,
	presence PresenceReader,
	logger *zap.Logger,
) *Handlers {
	if logger == nil {
		logger = zap.NewNop()
	}

	return &Handlers{
		game:     gameService,
		events:   events,
		presence: presence,
		logger:   logger,
	}
}

func (h *Handlers) RegisterRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/state", h.GetState)
	mux.HandleFunc("GET /api/leaderboard", h.GetLeaderboard)
	mux.HandleFunc("GET /api/wins", h.GetWins)
}

type stateResponse struct {
	Clicks         int64                   `json:"clicks"`
	ActiveEvent    *activeEventResponse    `json:"activeEvent"`
	ConnectedUsers int                     `json:"connectedUsers"`
	Users          []connectedUserResponse `json:"users"`
}

type activeEventResponse struct {
	Code      string    `json:"code"`
	Name      string    `json:"name"`
	Message   string    `json:"message"`
	Duration  float64   `json:"duration"`
	ExpiresAt time.Time `json:"expiresAt"`
}

type leaderboardResponse struct {
	Leaderboard []leaderboardEntryResponse `json:"leaderboard"`
}

type leaderboardEntryResponse struct {
	Rank     int    `json:"rank"`
	UserID   string `json:"userId"`
	Username string `json:"username,omitempty"`
	Score    int64  `json:"score"`
}

type connectedUserResponse struct {
	UserID   string `json:"userId"`
	Username string `json:"username"`
}

func (h *Handlers) GetState(w http.ResponseWriter, r *http.Request) {
	clicks, err := h.game.GetClicks(r.Context())
	if err != nil {
		h.internalError(w, "get state click count", err)
		return
	}

	presence, err := h.presence.Presence(r.Context())
	if err != nil {
		h.internalError(w, "get state presence", err)
		return
	}

	writeJSON(w, http.StatusOK, stateResponse{
		Clicks:         clicks,
		ActiveEvent:    activeEventResponseFrom(h.events.GetActiveEvent()),
		ConnectedUsers: presence.ConnectedUsers,
		Users:          connectedUserResponses(presence.Users),
	})
}

func (h *Handlers) GetLeaderboard(w http.ResponseWriter, r *http.Request) {
	entries, err := h.game.GetLeaderboard(r.Context(), leaderboardLimit)
	if err != nil {
		h.internalError(w, "get leaderboard", err)
		return
	}

	writeJSON(w, http.StatusOK, leaderboardResponse{
		Leaderboard: leaderboardEntryResponses(entries),
	})
}

func (h *Handlers) GetWins(w http.ResponseWriter, r *http.Request) {
	reader, ok := h.game.(game.WinReader)
	if !ok {
		writeError(w, http.StatusServiceUnavailable, "wins unavailable")
		return
	}
	wins, err := reader.GetWins(r.Context(), leaderboardLimit)
	if errors.Is(err, game.ErrWinsUnavailable) {
		writeError(w, http.StatusServiceUnavailable, "wins unavailable")
		return
	}
	if err != nil {
		h.internalError(w, "get wins", err)
		return
	}
	if wins == nil {
		wins = []game.WinEntry{}
	}
	writeJSON(w, http.StatusOK, struct {
		Leaderboard []game.WinEntry `json:"leaderboard"`
	}{Leaderboard: wins})
}

func (h *Handlers) internalError(
	w http.ResponseWriter,
	operation string,
	err error,
) {
	h.logger.Error(operation, zap.Error(err))
	writeError(w, http.StatusInternalServerError, "internal server error")
}

func activeEventResponseFrom(event *game.ActiveEvent) *activeEventResponse {
	if event == nil {
		return nil
	}

	return &activeEventResponse{
		Code:      string(event.Definition.Code),
		Name:      event.Definition.Name,
		Message:   event.Definition.Message,
		Duration:  event.Definition.Duration.Seconds(),
		ExpiresAt: event.ExpiresAt,
	}
}

func connectedUserResponses(
	users []game.ConnectedUser,
) []connectedUserResponse {
	response := make([]connectedUserResponse, 0, len(users))
	for _, user := range users {
		response = append(response, connectedUserResponse{
			UserID:   user.UserID,
			Username: user.Username,
		})
	}
	return response
}

func leaderboardEntryResponses(
	entries []game.LeaderboardEntry,
) []leaderboardEntryResponse {
	response := make([]leaderboardEntryResponse, 0, len(entries))
	for _, entry := range entries {
		response = append(response, leaderboardEntryResponse{
			Rank:     entry.Rank,
			UserID:   entry.UserID,
			Username: entry.Username,
			Score:    entry.Score,
		})
	}
	return response
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func writeError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]string{"error": message})
}
