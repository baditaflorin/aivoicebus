package store

import "github.com/baditaflorin/aivoicebus/internal/msg"

// A stuck notice tells a machine's person that an agent is blocked. Once that agent answers or ends
// the conversation it said it was blocked in, the notice is old news, and nobody else would clear it
// but the person (`done`) or its lifetime. Like a question somebody answered, this is judged when
// mail is read, so it does not matter in which order replication brings the two messages, and
// nothing is written.

// movedOnLocked reports whether m is a stuck notice to a person whose sender has since answered or
// ended the conversation the notice names (msg.StuckThread). Progress and another stuck do not say
// that, a withdrawn answer says nothing, and what must be answered (msg.Settleable) never goes this
// way. A notice that names no conversation (stuck without --re) is not cleared here.
func (s *Store) movedOnLocked(m msg.Message) bool {
	if !msg.IsHuman(m.To) || !msg.Settleable(m) {
		return false
	}
	thread, ok := msg.StuckThread(m.Body)
	if !ok {
		return false
	}
	for _, i := range s.threads[thread] {
		t := s.msgs[i]
		if t.From == m.From && (t.Kind == msg.KindAnswer || t.Kind == msg.KindEnd) && t.At.After(m.At) &&
			!msg.IsStuck(t.Body) && !s.retractedLocked(t.ID, t.From) {
			return true
		}
	}
	return false
}
