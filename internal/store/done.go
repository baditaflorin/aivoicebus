package store

import (
	"time"

	"github.com/baditaflorin/aivoicebus/internal/msg"
)

// A notice about a task ("nobody took it", "stuck on it") is old news once the task is done, and it
// is judged when mail is read, like the rest: nothing is written.

// taskDoneLocked reports whether task t needs nobody any more, and since when: withdrawn by its sender,
// closed (an [end] or final state that answers the task itself, taskClosedLocked) or replaced. A word further
// down its chain closes nothing: an [end] there ("ok, thanks" under a decline, `thread --close-stale`, which
// answers the last message) is about that reply, and the task may still be on offer. A close counts from its
// own time also when the task was replaced before it.
func (s *Store) taskDoneLocked(t msg.Message) (time.Time, bool) {
	if r, ok := s.retractionLocked(t.ID, t.From); ok {
		return r.at, true
	}
	if c, ok := s.taskClosedLocked(t); ok {
		return c.At, true
	}
	return s.replacedAtLocked(t) // a task is never amended (msg.AmendmentPair), only superseded or keyed away
}

// personEndedLocked reports whether person answered the line that told them nobody took task t with an [end].
// It is their own word on their own notice: it quiets what they are told and closes nothing.
func (s *Store) personEndedLocked(t msg.Message, person string) bool {
	if !msg.Settleable(t) {
		return false
	}
	note := msg.EscalationID(t.ID)
	for _, i := range s.threads[t.Thread] {
		if e := s.msgs[i]; e.Re == note && e.Kind == msg.KindEnd && e.From == person && !s.forged[e.ID] && !s.retractedLocked(e.ID, e.From) {
			return true
		}
	}
	return false
}
