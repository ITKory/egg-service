package game

const maxVoters = 100_000

// The order fixes the tie-break intervals even when Go randomizes map iteration.
var voteOptions = [...]struct {
	emote string
	code  EventCode
}{
	{"🧊", EventGravity},
	{"🔥", EventThemeSurge},
	{"🍅", EventSignalLoss},
	{"💣", EventChaos},
	{"🎉", EventEcho},
	{"👻", EventNightShift},
}

type VoteSnapshot struct {
	Poll     uint64         `json:"poll"`
	Revision uint64         `json:"revision"`
	Counts   map[string]int `json:"counts"`
	Blocked  string         `json:"blocked"`
	UserID   string         `json:"userId,omitempty"`
	Choice   string         `json:"choice,omitempty"`
}

type votePublisher interface {
	PublishVotes(VoteSnapshot) error
}

// Protected by EventEngine.mu. Only the six counts leave the server on
// registration. A live update also acknowledges the changed choice.
type voteBoard struct {
	poll     uint64
	revision uint64
	voters   map[string]int
	counts   [len(voteOptions)]int
}

func (e *EventEngine) blockedCodeLocked() EventCode {
	if e.activeEvent != nil {
		return e.activeEvent.Definition.Code
	}
	return e.previousCode
}

func (e *EventEngine) Votes() VoteSnapshot {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.votesLocked()
}

func (e *EventEngine) votesLocked() VoteSnapshot {
	state := VoteSnapshot{Poll: e.votes.poll, Revision: e.votes.revision, Counts: make(map[string]int, len(voteOptions))}
	blocked := e.blockedCodeLocked()
	for i, option := range voteOptions {
		state.Counts[option.emote] = e.votes.counts[i]
		if option.code == blocked {
			state.Blocked = option.emote
		}
	}
	return state
}

func (e *EventEngine) Vote(userID, emote string, poll uint64) {
	if !validUserID(userID) {
		return
	}
	for i, option := range voteOptions {
		if option.emote != emote {
			continue
		}
		e.mu.Lock()
		board := &e.votes
		old, exists := board.voters[userID]
		if poll != board.poll || option.code == e.blockedCodeLocked() || (exists && old == i) || (!exists && len(board.voters) >= maxVoters) {
			e.mu.Unlock()
			return
		}
		if board.voters == nil {
			board.voters = make(map[string]int)
		}
		if exists {
			board.counts[old]--
		}
		board.voters[userID] = i
		board.counts[i]++
		board.revision++
		snapshot := e.votesLocked()
		snapshot.UserID, snapshot.Choice = userID, option.emote
		e.mu.Unlock()

		e.publishVotes(snapshot)
		return
	}
}

func (e *EventEngine) publishVotes(snapshot VoteSnapshot) {
	if publisher, ok := e.publisher.(votePublisher); ok {
		if err := publisher.PublishVotes(snapshot); err != nil {
			e.logger.Error("vote update publish failed", err)
		}
	}
}

func (e *EventEngine) votedEventLocked() (EventDefinition, bool) {
	var choices [len(voteOptions)]EventCode
	best, n := 0, 0
	for i, count := range e.votes.counts {
		code := voteOptions[i].code
		if count == 0 || count < best || code == e.previousCode {
			continue
		}
		if count > best {
			best, n = count, 0
		}
		choices[n] = code
		n++
	}
	if n == 0 {
		return EventDefinition{}, false
	}
	winner := choices[0]
	if n > 1 {
		winner = choices[min(n-1, int(e.random()*float64(n)))]
	}
	for _, event := range eventRegistry {
		if event.Code == winner {
			return event, true
		}
	}
	return EventDefinition{}, false
}
