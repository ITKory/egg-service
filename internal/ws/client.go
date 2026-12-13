package ws

import (
	"errors"
	"sync"
	"time"

	"chaos-egg/internal/game"

	"github.com/gorilla/websocket"
	"go.uber.org/zap"
)

const (
	writeWait      = 10 * time.Second
	closeWait      = time.Second
	pongWait       = 60 * time.Second
	pingPeriod     = (pongWait * 9) / 10
	maxMessageSize = 512

	clientFrameRate      = 30.0
	clientFrameBurst     = 40.0
	maxFrameLimitStrikes = 10
	maxInvalidMessages   = 5
	minEmoteInterval     = 500 * time.Millisecond
)

type frameLimiter struct {
	tokens     float64
	lastRefill time.Time
	strikes    int
}

func newFrameLimiter(now time.Time) frameLimiter {
	return frameLimiter{
		tokens:     clientFrameBurst,
		lastRefill: now,
	}
}

func (l *frameLimiter) Allow(now time.Time) bool {
	elapsed := now.Sub(l.lastRefill).Seconds()
	if elapsed > 0 {
		l.tokens += elapsed * clientFrameRate
		if l.tokens > clientFrameBurst {
			l.tokens = clientFrameBurst
		}
		l.lastRefill = now
	}

	if l.tokens < 1 {
		l.strikes++
		return false
	}

	l.tokens--
	if l.strikes > 0 {
		l.strikes--
	}
	return true
}

func (l *frameLimiter) ShouldClose() bool {
	return l.strikes >= maxFrameLimitStrikes
}

type Client struct {
	hub      *Hub
	conn     *websocket.Conn
	send     chan []byte
	UserID   string
	Username string

	done      chan struct{}
	closeOnce sync.Once
}

func NewClient(hub *Hub, conn *websocket.Conn, userID, username string) *Client {
	return &Client{
		hub:      hub,
		conn:     conn,
		send:     make(chan []byte, 256),
		UserID:   userID,
		Username: username,
		done:     make(chan struct{}),
	}
}

func (c *Client) ReadPump() {
	defer func() {
		c.Close()
		c.hub.Unregister(c)
		c.hub.logger.Info("websocket client disconnected",
			zap.String("user_id", c.UserID),
			zap.String("username", c.Username),
		)
	}()

	c.conn.SetReadLimit(maxMessageSize)
	if err := c.conn.SetReadDeadline(time.Now().Add(pongWait)); err != nil {
		c.hub.logger.Error("websocket read deadline failed",
			zap.Error(err),
		)
		return
	}
	c.conn.SetPongHandler(func(string) error {
		return c.conn.SetReadDeadline(time.Now().Add(pongWait))
	})

	limiter := newFrameLimiter(time.Now())
	invalidMessages := 0
	var lastEmoteAt time.Time
	rounds := game.NewChallengeSession(c)

	for {
		_, message, err := c.conn.ReadMessage()
		if err != nil {
			if websocket.IsUnexpectedCloseError(err,
				websocket.CloseNormalClosure,
				websocket.CloseGoingAway,
			) {
				c.hub.logger.Warn("unexpected websocket close",
					zap.Error(err),
					zap.String("user_id", c.UserID),
				)
			}
			break
		}

		now := time.Now()
		if !limiter.Allow(now) {
			if limiter.ShouldClose() {
				c.hub.logger.Warn("websocket frame rate exceeded",
					zap.String("user_id", c.UserID),
				)
				c.closeWithPolicy("frame rate exceeded")
				return
			}
			continue
		}

		command, err := DecodeCommand(message, c.UserID, c.Username)
		if err != nil {
			invalidMessages++
			if invalidMessages >= maxInvalidMessages {
				c.hub.logger.Warn("too many invalid websocket messages",
					zap.String("user_id", c.UserID),
				)
				c.closeWithPolicy("invalid messages")
				return
			}
			c.hub.logger.Debug("invalid websocket message dropped",
				zap.Error(err),
				zap.String("user_id", c.UserID),
			)
			continue
		}
		invalidMessages = 0

		if command.Type == game.CommandEmote {
			if !lastEmoteAt.IsZero() &&
				now.Sub(lastEmoteAt) < minEmoteInterval {
				continue
			}
			lastEmoteAt = now
		}

		if command.Challenge.View != "" {
			command.Session = rounds
		}
		if err := c.hub.Submit(command); err != nil {
			if errors.Is(err, ErrHubClosed) {
				return
			}
			c.hub.logger.Debug("game command dropped",
				zap.Error(err),
				zap.String("user_id", c.UserID),
				zap.String("message_type", command.Type.String()),
			)
		}
	}
}

func (c *Client) closeWithPolicy(reason string) {
	_ = c.conn.WriteControl(
		websocket.CloseMessage,
		websocket.FormatCloseMessage(
			websocket.ClosePolicyViolation,
			reason,
		),
		time.Now().Add(closeWait),
	)
}

func (c *Client) WritePump() {
	ticker := time.NewTicker(pingPeriod)
	defer func() {
		ticker.Stop()
		c.Close()
	}()

	for {
		select {
		case <-c.done:
			return

		case message := <-c.send:
			if err := c.conn.SetWriteDeadline(time.Now().Add(writeWait)); err != nil {
				c.hub.logger.Error("websocket write deadline failed",
					zap.Error(err),
					zap.String("user_id", c.UserID),
				)
				return
			}
			if err := c.conn.WriteMessage(websocket.TextMessage, message); err != nil {
				c.hub.logger.Warn("websocket write failed",
					zap.Error(err),
					zap.String("user_id", c.UserID),
				)
				return
			}

		case <-ticker.C:
			if err := c.conn.SetWriteDeadline(time.Now().Add(writeWait)); err != nil {
				c.hub.logger.Error("websocket ping deadline failed",
					zap.Error(err),
					zap.String("user_id", c.UserID),
				)
				return
			}
			if err := c.conn.WriteMessage(websocket.PingMessage, nil); err != nil {
				c.hub.logger.Warn("websocket ping failed",
					zap.Error(err),
					zap.String("user_id", c.UserID),
				)
				return
			}
		}
	}
}

func (c *Client) Enqueue(data []byte) bool {
	select {
	case <-c.done:
		return false
	default:
	}

	select {
	case c.send <- data:
		return true
	case <-c.done:
		return false
	default:
		return false
	}
}

// Progress is private to this connection. Only a committed victory is public.
func (c *Client) SendChallenge(state game.ChallengeState) {
	data, err := Encode(Message{Type: "challenge_state", Data: state})
	if err != nil || !c.Enqueue(data) {
		c.Close()
	}
}

func (c *Client) AnnounceWin(theme string, wins int64) {
	err := c.hub.BroadcastJSON(Message{Type: "win_update", UserID: c.UserID, Username: c.Username,
		Data: struct {
			Theme string `json:"theme"`
			Wins  int64  `json:"wins"`
		}{theme, wins}})
	if err != nil {
		c.hub.logger.Warn("win announcement unavailable", zap.Error(err))
	}
}

func (c *Client) Close() {
	c.closeOnce.Do(func() {
		if c.done != nil {
			close(c.done)
		}
		if c.conn != nil {
			_ = c.conn.Close()
		}
	})
}
