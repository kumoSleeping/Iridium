package channel

import (
	"encoding/json"

	"github.com/kumoSleeping/iridium/internal/store"
)

// TurnTiming counts a turn and its session's turns, in milliseconds. Since is the
// start of a live turn. Total is the accumulated time before Since, or through
// this turn if it has ended.
type TurnTiming struct {
	Since int64 `json:"since,omitempty"`
	Ms    int64 `json:"ms"`
	Total int64 `json:"total"`
}

const turnClockPrefix = "turn-clock:"

type turnClock struct {
	TurnTiming
	Channel string `json:"channel,omitempty"`
	Message int64  `json:"message,omitempty"`
}

func (s *Service) turnClock(id string) turnClock {
	var c turnClock
	_ = json.Unmarshal([]byte(s.st.Kept(turnClockPrefix+id)), &c)
	return c
}

func (s *Service) saveTurnClock(id string, c turnClock, m Message) bool {
	b, err := json.Marshal(c)
	if err == nil {
		err = s.st.KeepTurnClock(turnClockPrefix+id, string(b), m.Channel, m.Seq, m.D.encode())
	}
	if err != nil {
		s.logf("channel %s: turn clock: %v", id, err)
	}
	return err == nil
}

// OpenTurnClocks lists the sessions whose last turn has no recorded end.
func (s *Service) OpenTurnClocks() ([]string, error) {
	kept, err := s.st.KeptUnder(turnClockPrefix)
	if err != nil {
		return nil, err
	}
	var ids []string
	for key, value := range kept {
		var c turnClock
		if json.Unmarshal([]byte(value), &c) == nil && c.Since != 0 {
			ids = append(ids, key[len(turnClockPrefix):])
		}
	}
	return ids, nil
}

// StartTiming opens a new turn. The relay calls the clock methods in notice order.
func (s *Service) StartTiming(id string, at int64) {
	c := s.turnClock(id)
	c.Since, c.Ms, c.Channel, c.Message = at, 0, "", 0
	s.saveTurnClock(id, c, Message{})
}

// BindTiming puts the clock on the first work message, or moves it off a greeting
// if the first words were written to a different message instead.
func (s *Service) BindTiming(id, ch string, seq, previous int64) (Message, bool) {
	c := s.turnClock(id)
	if c.Since == 0 || (c.Message != 0 && (c.Channel != ch || c.Message != previous || seq == previous)) {
		return Message{}, false
	}
	defer s.lock(ch)()
	m, ok := s.Get(ch, seq)
	if !ok || m.Author != store.AgentMember(id) || m.Gone {
		return Message{}, false
	}
	c.Channel, c.Message = ch, seq
	m.D.Timing = &c.TurnTiming
	return m, s.saveTurnClock(id, c, m)
}

// FinishTiming freezes the clock and counts it once. A turn with no visible
// message still contributes to the total shown the next time the agent writes.
func (s *Service) FinishTiming(id string, at int64) (Message, bool) {
	c := s.turnClock(id)
	if c.Since == 0 || at < c.Since {
		return Message{}, false
	}
	c.Ms = at - c.Since
	c.Since = 0
	c.Total += c.Ms
	var m Message
	if c.Message != 0 {
		defer s.lock(c.Channel)()
		if row, ok := s.Get(c.Channel, c.Message); ok && !row.Gone && row.Author == store.AgentMember(id) {
			m = row
			m.D.Timing = &c.TurnTiming
		}
	}
	return m, s.saveTurnClock(id, c, m) && m.Seq != 0
}
