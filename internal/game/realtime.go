package game

import (
	"context"
	"errors"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	rateLimitCleanupInterval = time.Minute
	rateLimitEntryMaxAge     = 2 * time.Minute
)

type CommandType uint8

const (
	CommandClick CommandType = iota + 1
	CommandEmote
	CommandVote
	CommandChallengeOpen
	CommandChallengeAction
	CommandChallengeSync
)

func (t CommandType) String() string {
	switch t {
	case CommandClick:
		return "click"
	case CommandEmote:
		return "emote"
	case CommandVote:
		return "event_vote"
	case CommandChallengeOpen:
		return "challenge_open"
	case CommandChallengeAction:
		return "challenge_action"
	case CommandChallengeSync:
		return "challenge_sync"
	default:
		return "unknown"
	}
}

type Command struct {
	Poll      uint64
	Challenge ChallengeInput
	Session   *ChallengeSession
	Type      CommandType
	UserID    string
	Username  string
	Emote     string
}

type StateUpdate struct {
	ScoreEpoch  uint64
	ClickCount  int64
	UserClicks  int64
	Actor       ConnectedUser
	Presence    PresenceSnapshot
	Leaderboard []LeaderboardEntry
}

type EmoteNotification struct {
	UserID   string
	Username string
	Emote    string
}

type RealtimePublisher interface {
	Presence(ctx context.Context) (PresenceSnapshot, error)
	PublishState(StateUpdate) error
	PublishEvolution(actor ConnectedUser, event GameEvent) error
	PublishEmote(EmoteNotification) error
}

type RealtimeProcessor struct {
	pending   map[*ChallengeSession]pendingMedal
	events    *EventEngine
	game      *Service
	publisher RealtimePublisher
	logger    Logger
}

func NewRealtimeProcessor(
	gameService *Service,
	publisher RealtimePublisher,
	events *EventEngine,
	logger Logger,
) *RealtimeProcessor {
	if logger == nil {
		logger = noopLogger{}
	}

	return &RealtimeProcessor{
		events:    events,
		game:      gameService,
		publisher: publisher,
		logger:    logger,
	}
}

func (p *RealtimeProcessor) Run(ctx context.Context, commands <-chan Command) {
	p.logger.Info("realtime game processor started")

	cleanupTicker := time.NewTicker(rateLimitCleanupInterval)
	defer cleanupTicker.Stop()
	retries := time.NewTicker(200 * time.Millisecond)
	defer retries.Stop()

	for {
		select {
		case <-ctx.Done():
			p.logger.Info("realtime game processor stopping")
			return

		case now := <-retries.C:
			p.retryMedals(ctx, now)
		case <-cleanupTicker.C:
			p.game.CleanupStaleEntries(rateLimitEntryMaxAge)

		case command, ok := <-commands:
			if !ok {
				return
			}
			p.handleCommand(ctx, command)
		}
	}
}

func (p *RealtimeProcessor) handleCommand(ctx context.Context, command Command) {
	switch command.Type {
	case CommandClick:
		p.handleClick(ctx, command)
	case CommandEmote:
		p.handleEmote(command)
	case CommandVote:
		if p.events != nil {
			p.events.Vote(command.UserID, command.Emote, command.Poll)
		}
	case CommandChallengeOpen, CommandChallengeAction, CommandChallengeSync:
		p.processChallenge(ctx, command, p.challengeSnapshot(command), time.Now())
	}
}

func (p *RealtimeProcessor) handleClick(ctx context.Context, command Command) {
	// Check the event clock before Redis latency can move this tap
	// into a different pulse or past the end of the round.
	active, now := p.challengeSnapshot(command), time.Now()
	result, err := p.game.ProcessClick(
		ctx,
		command.UserID,
		command.Username,
	)
	if errors.Is(err, ErrRateLimited) {
		return
	}
	if err != nil {
		if ctx.Err() != nil {
			return
		}
		p.logger.Error("websocket click failed", err)
		return
	}

	// The egg can advance a challenge only after the score write succeeded.
	p.processChallenge(ctx, command, active, now)
	leaderboard, err := p.game.GetLeaderboard(ctx, 10)
	if err != nil {
		if ctx.Err() != nil {
			return
		}
		p.logger.Error("leaderboard refresh failed", err)
	}

	presence, err := p.publisher.Presence(ctx)
	if err != nil {
		if ctx.Err() != nil {
			return
		}
		p.logger.Error("presence snapshot failed", err)
	}

	actor := ConnectedUser{
		UserID:   command.UserID,
		Username: command.Username,
	}
	if err := p.publisher.PublishState(StateUpdate{
		ScoreEpoch:  result.ScoreEpoch,
		ClickCount:  result.NewCount,
		UserClicks:  result.UserClicks,
		Actor:       actor,
		Presence:    presence,
		Leaderboard: leaderboard,
	}); err != nil {
		p.logger.Error("state update publish failed", err)
	}

	if result.TriggeredEvent != nil {
		if err := p.publisher.PublishEvolution(
			actor,
			*result.TriggeredEvent,
		); err != nil {
			p.logger.Error("evolution event publish failed", err)
		}
	}
}

func (p *RealtimeProcessor) handleEmote(command Command) {
	emote := strings.TrimSpace(command.Emote)
	if emote == "" || utf8.RuneCountInString(emote) > 16 {
		return
	}

	if err := p.publisher.PublishEmote(EmoteNotification{
		UserID:   command.UserID,
		Username: command.Username,
		Emote:    emote,
	}); err != nil {
		p.logger.Error("emote publish failed", err)
	}
}
