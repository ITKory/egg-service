package ws

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"time"

	"chaos-egg/internal/user"

	"github.com/google/uuid"
	"github.com/gorilla/websocket"
	"go.uber.org/zap"
)

type HandlerConfig struct {
	AllowedOrigins []string
}

func Handler(hub *Hub, config HandlerConfig) http.HandlerFunc {
	upgrader := websocket.Upgrader{
		ReadBufferSize:  1024,
		WriteBufferSize: 1024,
		CheckOrigin:     originChecker(config.AllowedOrigins),
	}

	return func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			hub.logger.Warn("websocket upgrade failed",
				zap.Error(err),
				zap.String("remote_addr", r.RemoteAddr),
			)
			return
		}

		userID := "user_" + uuid.NewString()
		username := user.GenerateName()

		client := NewClient(hub, conn, userID, username)
		registerCtx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		_, err = hub.Register(registerCtx, client)
		if err != nil {
			hub.logger.Error("websocket register failed",
				zap.Error(err),
				zap.String("user_id", userID),
				zap.String("username", username),
			)
			_ = conn.Close()
			return
		}

		if !hub.StartClient(client) {
			return
		}

		hub.logger.Info("websocket client connected",
			zap.String("user_id", userID),
			zap.String("username", username),
		)
	}
}

func originChecker(allowedOrigins []string) func(*http.Request) bool {
	allowed := make(map[string]struct{}, len(allowedOrigins))
	allowAll := false
	for _, origin := range allowedOrigins {
		if strings.TrimSpace(origin) == "*" {
			allowAll = true
			continue
		}
		normalized := normalizeOrigin(origin)
		if normalized != "" {
			allowed[normalized] = struct{}{}
		}
	}

	if allowAll {
		return func(*http.Request) bool {
			return true
		}
	}

	return func(r *http.Request) bool {
		rawOrigin := strings.TrimSpace(r.Header.Get("Origin"))
		if rawOrigin == "" {
			return true
		}

		origin := normalizeOrigin(rawOrigin)
		if origin == "" {
			return false
		}
		if sameHost(origin, r.Host) {
			return true
		}
		_, ok := allowed[origin]
		return ok
	}
}

func normalizeOrigin(value string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return ""
	}

	parsed, err := url.Parse(value)
	if err != nil {
		return ""
	}
	scheme := strings.ToLower(parsed.Scheme)
	if (scheme != "http" && scheme != "https") ||
		parsed.Host == "" ||
		parsed.User != nil ||
		(parsed.Path != "" && parsed.Path != "/") ||
		parsed.RawQuery != "" ||
		parsed.Fragment != "" {
		return ""
	}

	return scheme + "://" + strings.ToLower(parsed.Host)
}

func sameHost(origin, host string) bool {
	parsed, err := url.Parse(origin)
	if err != nil {
		return false
	}
	return strings.EqualFold(parsed.Host, host)
}
