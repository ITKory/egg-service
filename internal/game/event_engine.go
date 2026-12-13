package game

import (
	"context"
	"fmt"
	"math/rand"
	"sync"
	"time"
)

const (
	eventAttemptInterval = 30 * time.Second
	eventStartChance     = 0.6
)

type ActiveEvent struct {
	Definition EventDefinition
	ExpiresAt  time.Time
}

type EventNotification struct {
	Transition      EventTransition
	Code            EventCode
	Name            string
	Message         string
	DurationSeconds float64
}

type EventTransition uint8

const (
	EventStarted EventTransition = iota + 1
	EventEnded
)

type EventPublisher interface {
	PublishEvent(EventNotification) error
}

type Logger interface {
	Info(message string)
	Error(message string, err error)
}

type noopLogger struct{}

func (noopLogger) Info(string)         {}
func (noopLogger) Error(string, error) {}

type EventEngine struct {
	publisher EventPublisher
	logger    Logger
	random    func() float64

	mu            sync.RWMutex
	activeEvent   *ActiveEvent
	previousCode  EventCode
	missedAttempt bool
	votes         voteBoard
}

func NewEventEngine(publisher EventPublisher, loggers ...Logger) *EventEngine {
	logger := Logger(noopLogger{})
	if len(loggers) > 0 && loggers[0] != nil {
		logger = loggers[0]
	}

	return &EventEngine{
		publisher: publisher,
		logger:    logger,
		random:    rand.New(rand.NewSource(time.Now().UnixNano())).Float64,
	}
}

func (e *EventEngine) Run(ctx context.Context) {
	e.logger.Info("event engine started")

	attemptTicker := time.NewTicker(eventAttemptInterval)
	defer attemptTicker.Stop()

	var endTimer *time.Timer
	var endEvent <-chan time.Time
	defer func() {
		if endTimer != nil {
			endTimer.Stop()
		}
	}()

	for {
		select {
		case <-ctx.Done():
			e.logger.Info("event engine stopping")
			return

		case <-attemptTicker.C:
			duration, started := e.tryStartEvent()
			if !started {
				continue
			}

			if endTimer == nil {
				endTimer = time.NewTimer(duration)
			} else {
				if !endTimer.Stop() {
					select {
					case <-endTimer.C:
					default:
					}
				}
				endTimer.Reset(duration)
			}
			endEvent = endTimer.C

		case <-endEvent:
			e.endEvent()
			endEvent = nil
		}
	}
}

func (e *EventEngine) tryStartEvent() (time.Duration, bool) {
	e.mu.Lock()
	if e.activeEvent != nil {
		e.mu.Unlock()
		return 0, false
	}

	def, voted := e.votedEventLocked()
	if !voted {
		// After a miss the next eligible tick always starts an event.
		if !e.missedAttempt && e.random() >= eventStartChance {
			e.missedAttempt = true
			e.mu.Unlock()
			return 0, false
		}
		def = chooseEvent(e.previousCode, e.random())
	}
	e.missedAttempt = false
	expiresAt := time.Now().Add(def.Duration)
	e.activeEvent = &ActiveEvent{
		Definition: def,
		ExpiresAt:  expiresAt,
	}
	e.votes = voteBoard{poll: e.votes.poll + 1, revision: e.votes.revision + 1}
	reset := e.votesLocked()
	e.mu.Unlock()

	e.logger.Info(fmt.Sprintf("event started: %s (ends at %s)", def.Name, expiresAt.Format("15:04:05")))

	e.publish(EventNotification{
		Transition:      EventStarted,
		Code:            def.Code,
		Name:            def.Name,
		Message:         def.Message,
		DurationSeconds: def.Duration.Seconds(),
	})

	e.publishVotes(reset)
	return def.Duration, true
}

func (e *EventEngine) endEvent() {
	e.mu.Lock()
	if e.activeEvent == nil {
		e.mu.Unlock()
		return
	}
	name := e.activeEvent.Definition.Name
	code := e.activeEvent.Definition.Code
	e.previousCode = code
	e.activeEvent = nil
	e.mu.Unlock()

	e.logger.Info(fmt.Sprintf("event ended: %s", name))

	e.publish(EventNotification{
		Transition: EventEnded,
		Code:       code,
	})
}

func (e *EventEngine) GetActiveEvent() *ActiveEvent {
	e.mu.RLock()
	defer e.mu.RUnlock()
	if e.activeEvent == nil {
		return nil
	}
	cp := *e.activeEvent
	return &cp
}

func (e *EventEngine) publish(notification EventNotification) {
	if e.publisher == nil {
		return
	}

	if err := e.publisher.PublishEvent(notification); err != nil {
		e.logger.Error("event publish failed", err)
	}
}

func chooseEvent(previous EventCode, roll float64) EventDefinition {
	totalWeight := 0.0
	for _, event := range eventRegistry {
		if event.Code != previous {
			totalWeight += event.Weight
		}
	}

	target := roll * totalWeight
	var lastEligible EventDefinition
	for _, event := range eventRegistry {
		if event.Code == previous {
			continue
		}
		if target < event.Weight {
			return event
		}
		target -= event.Weight
		lastEligible = event
	}

	// Floating-point rounding can leave a tiny remainder.
	return lastEligible
}
