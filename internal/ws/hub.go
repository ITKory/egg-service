package ws

import (
	"context"
	"errors"
	"slices"
	"sort"
	"sync"

	"chaos-egg/internal/game"

	"go.uber.org/zap"
)

var (
	ErrBroadcastQueueFull = errors.New("websocket broadcast queue is full")
	ErrCommandQueueFull   = errors.New("game command queue is full")
	ErrHubClosed          = errors.New("websocket hub is closed")
)

type registerResult struct {
	snapshot game.PresenceSnapshot
	err      error
}

type registerRequest struct {
	ctx    context.Context
	client *Client
	done   chan registerResult
}

type Hub struct {
	clients     map[*Client]struct{}
	sortedUsers []game.ConnectedUser
	register    chan registerRequest
	unregister  chan *Client
	broadcast   chan []byte
	relay       chan game.RelayFrame
	latestRelay *game.RelayState
	votes       chan game.VoteSnapshot
	latestVotes *game.VoteSnapshot
	presence    chan chan game.PresenceSnapshot
	done        chan struct{}

	commands chan<- game.Command
	logger   *zap.Logger

	pumpsMu     sync.Mutex
	acceptPumps bool
	clientPumps sync.WaitGroup
}

func NewHub(
	commands chan<- game.Command,
	loggers ...*zap.Logger,
) *Hub {
	logger := zap.NewNop()
	if len(loggers) > 0 && loggers[0] != nil {
		logger = loggers[0]
	}

	return &Hub{
		clients:     make(map[*Client]struct{}),
		votes:       make(chan game.VoteSnapshot, 100),
		register:    make(chan registerRequest, 32),
		unregister:  make(chan *Client, 256),
		broadcast:   make(chan []byte, 100),
		relay:       make(chan game.RelayFrame, 1),
		presence:    make(chan chan game.PresenceSnapshot, 16),
		done:        make(chan struct{}),
		commands:    commands,
		logger:      logger,
		acceptPumps: true,
	}
}

func (h *Hub) Run(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			close(h.done)

			h.pumpsMu.Lock()
			h.acceptPumps = false
			for client := range h.clients {
				h.removeClient(client, false)
			}
			h.pumpsMu.Unlock()

			h.clientPumps.Wait()
			return

		case request := <-h.register:
			h.handleRegistration(request)

		case client := <-h.unregister:
			h.removeClient(client, true)

		case frame := <-h.relay:
			h.deliverRelay(frame)

		case tally := <-h.votes:
			h.deliverVotes(tally)
		case message := <-h.broadcast:
			if h.broadcastToClients(message) {
				h.broadcastPresence(h.presenceSnapshot())
			}

		case reply := <-h.presence:
			reply <- h.presenceSnapshot()
		}
	}
}

func (h *Hub) StartClient(client *Client) bool {
	h.pumpsMu.Lock()
	defer h.pumpsMu.Unlock()

	if !h.acceptPumps {
		client.Close()
		return false
	}

	h.clientPumps.Add(2)
	go func() {
		defer h.clientPumps.Done()
		client.ReadPump()
	}()
	go func() {
		defer h.clientPumps.Done()
		client.WritePump()
	}()
	return true
}

func (h *Hub) Done() <-chan struct{} {
	return h.done
}

func (h *Hub) Register(
	ctx context.Context,
	client *Client,
) (game.PresenceSnapshot, error) {
	done := make(chan registerResult, 1)
	request := registerRequest{ctx: ctx, client: client, done: done}

	select {
	case h.register <- request:
	case <-h.done:
		return game.PresenceSnapshot{}, ErrHubClosed
	case <-ctx.Done():
		return game.PresenceSnapshot{}, ctx.Err()
	}

	select {
	case result := <-done:
		return result.snapshot, result.err
	case <-h.done:
		return game.PresenceSnapshot{}, ErrHubClosed
	case <-ctx.Done():
		h.Unregister(client)
		return game.PresenceSnapshot{}, ctx.Err()
	}
}

func (h *Hub) Unregister(client *Client) {
	select {
	case h.unregister <- client:
	case <-h.done:
	}
}

func (h *Hub) Presence(
	ctx context.Context,
) (game.PresenceSnapshot, error) {
	reply := make(chan game.PresenceSnapshot, 1)
	select {
	case h.presence <- reply:
	case <-h.done:
		return game.PresenceSnapshot{}, ErrHubClosed
	case <-ctx.Done():
		return game.PresenceSnapshot{}, ctx.Err()
	}

	select {
	case snapshot := <-reply:
		return snapshot, nil
	case <-h.done:
		return game.PresenceSnapshot{}, ErrHubClosed
	case <-ctx.Done():
		return game.PresenceSnapshot{}, ctx.Err()
	}
}

func (h *Hub) Submit(command game.Command) error {
	select {
	case <-h.done:
		return ErrHubClosed
	default:
	}

	select {
	case h.commands <- command:
		return nil
	case <-h.done:
		return ErrHubClosed
	default:
		return ErrCommandQueueFull
	}
}

func (h *Hub) Broadcast(data []byte) error {
	select {
	case <-h.done:
		return ErrHubClosed
	default:
	}

	select {
	case h.broadcast <- data:
		return nil
	case <-h.done:
		return ErrHubClosed
	default:
		return ErrBroadcastQueueFull
	}
}

func (h *Hub) BroadcastJSON(message Message) error {
	data, err := Encode(message)
	if err != nil {
		return err
	}
	return h.Broadcast(data)
}

func (h *Hub) deliverRelay(frame game.RelayFrame) {
	// Serialize initial snapshots and updates in the same membership loop.
	snapshot := frame.State
	h.latestRelay = &snapshot
	data, err := Encode(Message{Type: MessageRelay, Data: frame.State})
	if err != nil {
		h.logger.Error("encode relay state", zap.Error(err))
		return
	}
	if frame.Restored == nil {
		if h.broadcastToClients(data) {
			h.broadcastPresence(h.presenceSnapshot())
		}
		return
	}

	removed := false
	for client := range h.clients {
		payload := data
		var encodeErr error
		if score, ok := frame.Restored.Scores[client.UserID]; ok {
			payload, encodeErr = Encode(Message{Type: MessageRelay, Data: struct {
				game.RelayState
				RestoredScore int64  `json:"restoredScore"`
				ScoreEpoch    uint64 `json:"scoreEpoch"`
			}{frame.State, score, frame.Restored.Epoch}})
		}
		if encodeErr != nil || !client.Enqueue(payload) {
			h.removeClient(client, false)
			removed = true
		}
	}
	if removed {
		h.broadcastPresence(h.presenceSnapshot())
	}
}

func (h *Hub) PublishRelay(frame game.RelayFrame) error {
	select {
	case h.relay <- frame:
		return nil
	case <-h.done:
		return ErrHubClosed
	default:
		return ErrBroadcastQueueFull
	}
}

func (h *Hub) PublishState(update game.StateUpdate) error {
	presence := NewPresencePayload(update.Presence)
	return h.BroadcastJSON(Message{
		Type:   MessageState,
		UserID: update.Actor.UserID,
		Data: StatePayload{
			ScoreEpoch:     update.ScoreEpoch,
			ClickCount:     update.ClickCount,
			UserClicks:     update.UserClicks,
			ConnectedUsers: presence.ConnectedUsers,
			Users:          presence.Users,
			Leaderboard:    NewLeaderboardPayload(update.Leaderboard),
			UserID:         update.Actor.UserID,
			Username:       update.Actor.Username,
		},
	})
}

func (h *Hub) PublishEvolution(
	actor game.ConnectedUser,
	event game.GameEvent,
) error {
	return h.BroadcastJSON(Message{
		Type:   MessageEvent,
		UserID: actor.UserID,
		Data: EventPayload{
			Code:    event.Code,
			Message: event.Message,
		},
	})
}

func (h *Hub) PublishEmote(notification game.EmoteNotification) error {
	return h.BroadcastJSON(Message{
		Type:   MessageEmote,
		UserID: notification.UserID,
		Data: EmotePayload{
			UserID:   notification.UserID,
			Username: notification.Username,
			Emote:    notification.Emote,
		},
	})
}

func (h *Hub) PublishVotes(tally game.VoteSnapshot) error {
	select {
	case h.votes <- tally:
		return nil
	case <-h.done:
		return ErrHubClosed
	default:
		return ErrBroadcastQueueFull
	}
}

// The scheduler and the command processor can publish concurrently.
// A late vote must not revive a poll that the scheduler just closed.
func (h *Hub) deliverVotes(tally game.VoteSnapshot) {
	if h.latestVotes != nil && h.latestVotes.Revision >= tally.Revision {
		return
	}
	data, err := Encode(Message{Type: "vote_update", Data: tally})
	if err != nil {
		h.logger.Error("encode vote snapshot", zap.Error(err))
		return
	}
	tally.UserID, tally.Choice = "", ""
	h.latestVotes = &tally
	if h.broadcastToClients(data) {
		h.broadcastPresence(h.presenceSnapshot())
	}
}

func (h *Hub) PublishEvent(notification game.EventNotification) error {
	var messageType MessageType
	switch notification.Transition {
	case game.EventStarted:
		messageType = MessageEventStart
	case game.EventEnded:
		messageType = MessageEventEnd
	default:
		return errors.New("unsupported game event transition")
	}

	return h.BroadcastJSON(Message{
		Type: messageType,
		Data: EventPayload{
			Code:     string(notification.Code),
			Name:     notification.Name,
			Message:  notification.Message,
			Duration: notification.DurationSeconds,
		},
	})
}

func (h *Hub) handleRegistration(request registerRequest) {
	if err := request.ctx.Err(); err != nil {
		request.done <- registerResult{err: err}
		return
	}

	h.clients[request.client] = struct{}{}
	h.sortedUsers = nil
	snapshot := h.presenceSnapshot()
	presence := NewPresencePayload(snapshot)

	welcome, err := Encode(Message{
		Type: MessageWelcome,
		Data: WelcomePayload{
			Relay:          h.latestRelay,
			Votes:          h.latestVotes,
			UserID:         request.client.UserID,
			Username:       request.client.Username,
			ConnectedUsers: presence.ConnectedUsers,
			Users:          presence.Users,
		},
	})
	if err != nil || !request.client.Enqueue(welcome) {
		h.removeClient(request.client, false)
		if err == nil {
			err = ErrBroadcastQueueFull
		}
		request.done <- registerResult{err: err}
		return
	}

	connected, err := Encode(Message{
		Type: MessageUserConnected,
		Data: UserPayload{
			UserID:         request.client.UserID,
			Username:       request.client.Username,
			ConnectedUsers: presence.ConnectedUsers,
			Users:          presence.Users,
		},
	})
	if err == nil && h.broadcastToClients(connected) {
		// The membership may change again while sending the correction.
		snapshot = h.broadcastPresence(h.presenceSnapshot())
		if _, ok := h.clients[request.client]; !ok {
			request.done <- registerResult{err: ErrBroadcastQueueFull}
			return
		}
	}

	request.done <- registerResult{snapshot: snapshot}
}

func (h *Hub) removeClient(client *Client, notify bool) {
	if _, exists := h.clients[client]; !exists {
		return
	}

	delete(h.clients, client)
	h.sortedUsers = nil
	client.Close()
	if !notify {
		return
	}

	snapshot := h.presenceSnapshot()
	presence := NewPresencePayload(snapshot)
	disconnected, err := Encode(Message{
		Type: MessageUserDisconnected,
		Data: UserPayload{
			UserID:         client.UserID,
			Username:       client.Username,
			ConnectedUsers: presence.ConnectedUsers,
			Users:          presence.Users,
		},
	})
	if err == nil {
		if h.broadcastToClients(disconnected) {
			h.broadcastPresence(h.presenceSnapshot())
		}
	}
}

func (h *Hub) broadcastPresence(snapshot game.PresenceSnapshot) game.PresenceSnapshot {
	for {
		data, err := Encode(Message{
			Type: MessagePresence,
			Data: NewPresencePayload(snapshot),
		})
		if err != nil || !h.broadcastToClients(data) {
			return snapshot
		}
		snapshot = h.presenceSnapshot()
	}
}

func (h *Hub) broadcastToClients(message []byte) bool {
	removedClient := false
	for client := range h.clients {
		if client.Enqueue(message) {
			continue
		}

		h.removeClient(client, false)
		removedClient = true
	}
	return removedClient
}

func (h *Hub) presenceSnapshot() game.PresenceSnapshot {
	// The hub owns membership. Reuse the order between joins and leaves,
	// but never give callers a slice that can mutate the next snapshot.
	if h.sortedUsers == nil {
		users := make([]game.ConnectedUser, 0, len(h.clients))
		for client := range h.clients {
			users = append(users, game.ConnectedUser{
				UserID:   client.UserID,
				Username: client.Username,
			})
		}
		sort.Slice(users, func(i, j int) bool {
			return users[i].UserID < users[j].UserID
		})
		h.sortedUsers = users
	}

	return game.PresenceSnapshot{
		ConnectedUsers: len(h.sortedUsers),
		Users:          slices.Clone(h.sortedUsers),
	}
}
