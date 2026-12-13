package ws

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"sync"

	"chaos-egg/internal/game"
)

type MessageType string

const (
	MessageClick            MessageType = "click"
	MessageEmote            MessageType = "emote"
	MessageEvent            MessageType = "event"
	MessageEventStart       MessageType = "event_start"
	MessageEventEnd         MessageType = "event_end"
	MessagePresence         MessageType = "presence_update"
	MessageState            MessageType = "state_update"
	MessageRelay            MessageType = "relay_update"
	MessageWelcome          MessageType = "welcome"
	MessageUserConnected    MessageType = "user_connected"
	MessageUserDisconnected MessageType = "user_disconnected"
)

type Message struct {
	Type     MessageType `json:"type"`
	UserID   string      `json:"userId,omitempty"`
	Username string      `json:"username,omitempty"`
	Data     any         `json:"data,omitempty"`
}

type StatePayload struct {
	ScoreEpoch     uint64                    `json:"scoreEpoch"`
	ClickCount     int64                     `json:"clickCount"`
	UserClicks     int64                     `json:"userClicks,omitempty"`
	ConnectedUsers int                       `json:"connectedUsers"`
	Users          []ConnectedUserPayload    `json:"users,omitempty"`
	Leaderboard    []LeaderboardEntryPayload `json:"leaderboard,omitempty"`
	UserID         string                    `json:"userId,omitempty"`
	Username       string                    `json:"username,omitempty"`
}

type WelcomePayload struct {
	Votes          *game.VoteSnapshot     `json:"votes,omitempty"`
	Relay          *game.RelayState       `json:"relay,omitempty"`
	UserID         string                 `json:"userId"`
	Username       string                 `json:"username"`
	ConnectedUsers int                    `json:"connectedUsers"`
	Users          []ConnectedUserPayload `json:"users"`
}

type UserPayload struct {
	UserID         string                 `json:"userId"`
	Username       string                 `json:"username"`
	ConnectedUsers int                    `json:"connectedUsers"`
	Users          []ConnectedUserPayload `json:"users,omitempty"`
}

type EmotePayload struct {
	UserID   string `json:"userId"`
	Username string `json:"username"`
	Emote    string `json:"emote"`
}

type EventPayload struct {
	Code     string  `json:"code"`
	Name     string  `json:"name,omitempty"`
	Message  string  `json:"message,omitempty"`
	Duration float64 `json:"duration,omitempty"`
}

type ConnectedUserPayload struct {
	UserID   string `json:"userId"`
	Username string `json:"username"`
}

type LeaderboardEntryPayload struct {
	Rank     int    `json:"rank"`
	UserID   string `json:"userId"`
	Username string `json:"username,omitempty"`
	Score    int64  `json:"score"`
}

type PresencePayload struct {
	ConnectedUsers int                    `json:"connectedUsers"`
	Users          []ConnectedUserPayload `json:"users"`
}

func NewPresencePayload(snapshot game.PresenceSnapshot) PresencePayload {
	users := make([]ConnectedUserPayload, 0, len(snapshot.Users))
	for _, user := range snapshot.Users {
		users = append(users, ConnectedUserPayload{
			UserID:   user.UserID,
			Username: user.Username,
		})
	}

	return PresencePayload{
		ConnectedUsers: snapshot.ConnectedUsers,
		Users:          users,
	}
}

func NewLeaderboardPayload(
	entries []game.LeaderboardEntry,
) []LeaderboardEntryPayload {
	payload := make([]LeaderboardEntryPayload, 0, len(entries))
	for _, entry := range entries {
		payload = append(payload, LeaderboardEntryPayload{
			Rank:     entry.Rank,
			UserID:   entry.UserID,
			Username: entry.Username,
			Score:    entry.Score,
		})
	}
	return payload
}

var bufPool = sync.Pool{
	New: func() any {
		return new(bytes.Buffer)
	},
}

func Encode(msg Message) ([]byte, error) {
	buf := bufPool.Get().(*bytes.Buffer)
	buf.Reset()

	defer bufPool.Put(buf)

	err := json.NewEncoder(buf).Encode(msg)
	if err != nil {
		return nil, err
	}

	result := make([]byte, buf.Len())
	copy(result, buf.Bytes())

	return result, nil
}

func DecodeCommand(
	data []byte,
	userID string,
	username string,
) (game.Command, error) {
	var envelope struct {
		Type MessageType     `json:"type"`
		Data json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(data, &envelope); err != nil {
		return game.Command{}, err
	}

	command := game.Command{
		UserID:   userID,
		Username: username,
	}

	switch envelope.Type {
	case MessageClick, "challenge_open", "challenge_sync", "challenge_action":
		if len(envelope.Data) > 0 {
			if err := json.Unmarshal(envelope.Data, &command.Challenge); err != nil {
				return game.Command{}, err
			}
		}
		switch envelope.Type {
		case MessageClick:
			command.Type = game.CommandClick
		case "challenge_open":
			command.Type = game.CommandChallengeOpen
		case "challenge_sync":
			command.Type = game.CommandChallengeSync
		case "challenge_action":
			command.Type = game.CommandChallengeAction
		}
		return command, nil

	case MessageEmote, "event_vote":
		var payload struct {
			Poll     uint64 `json:"poll"`
			Emote    string `json:"emote"`
			Reaction string `json:"reaction"`
			Emoji    string `json:"emoji"`
		}
		if len(envelope.Data) > 0 {
			if err := json.Unmarshal(envelope.Data, &payload); err != nil {
				return game.Command{}, err
			}
		}
		command.Type = game.CommandEmote
		if envelope.Type == "event_vote" {
			command.Type = game.CommandVote
			command.Poll = payload.Poll
		}
		command.Emote = firstNonEmpty(
			payload.Emote,
			payload.Reaction,
			payload.Emoji,
		)
		return command, nil

	default:
		return game.Command{}, errors.New("unsupported websocket message type")
	}
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if value = strings.TrimSpace(value); value != "" {
			return value
		}
	}
	return ""
}
