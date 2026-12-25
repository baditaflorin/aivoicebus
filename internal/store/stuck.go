package store

import "github.com/baditaflorin/aivoicebus/internal/msg"

// A stuck notice tells a machine's person that an agent is blocked. It is old news once that agent answers
// or ends the conversation it said it was blocked in, once what it was blocked on is done or withdrawn, or
// once the agent is no longer there; nobody else would clear it but the person (`done`) or its lifetime.
// Like a question somebody answered, this is judged when mail is read, so it does not matter in which order
// replication brings the messages, and nothing is written.

// movedOnLocked reports whether m is such a stuck notice to a person. Progress and another stuck do not say
// the agent moved on, a withdrawn answer says nothing, and what must be answered (msg.Settleable) never goes
// this way. A notice that names no conversation (stuck without --re) goes only with its agent.
func (s *Store) movedOnLocked(m msg.Message) bool {
	if !msg.IsHuman(m.To) || !msg.Settleable(m) || !msg.IsStuck(m.Body) {
		return false
	}
	now := s.now().UTC()
	// An agent not known at all is shown: only one that was heard from and then went quiet is gone.
	if e, known := s.entryLocked(m.From, now); known && !e.Listening && now.Sub(e.Seen) >= msg.StuckSenderQuiet {
		return true
	}
	id, thread, ok := msg.StuckOn(m.Body)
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
	on, held := s.byIDLocked(id)
	if !held || on.Thread != thread {
		return false
	}
	if r, withdrawn := s.retractionLocked(on.ID, on.From); withdrawn && r.at.After(m.At) {
		return true
	}
	if on.Kind != msg.KindTask {
		return false
	}
	// Only what happened after the agent said it was stuck: a task done before that is not what it waits for.
	if at, done := s.taskDoneLocked(on); done && at.After(m.At) {
		return true
	}
	at, settled := s.settles[on.ID][msg.HostOf(m.To)]
	return settled && at.After(m.At)
}
