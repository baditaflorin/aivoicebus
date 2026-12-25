package store

import (
	"time"

	"github.com/baditaflorin/aivoicebus/internal/msg"
)

// A notice about a task ("nobody took it", "stuck on it") is old news once the task is done, and it
// is judged when mail is read, like the rest: nothing is written.

// endHops bounds the walk from an end back to the task it ends.
const endHops = 16

// taskDoneLocked reports whether task t needs nobody any more, and since when: withdrawn or replaced
// by its sender, closed (msg.Closes), or ended under it: an end or final state that answers a reply in
// the task's own chain (a decline, a progress message, the note that told the person), which the same
// sessions may say as may close it. An end that answers another task in the thread is not this one's.
func (s *Store) taskDoneLocked(t msg.Message) (time.Time, bool) {
	if r, ok := s.retractionLocked(t.ID, t.From); ok {
		return r.at, true
	}
	if s.supersededLocked(t) || s.replacedLocked(t) {
		return s.now().UTC(), true
	}
	var first time.Time
	for _, i := range s.threads[t.Thread] {
		e := s.msgs[i]
		if e.ID == t.ID || s.forged[e.ID] || !s.underTaskLocked(e, t.ID) {
			continue
		}
		direct := e
		direct.Re = t.ID // judged as if it answered the task itself
		if msg.Closes(t, direct) && !s.retractedLocked(e.ID, e.From) && (first.IsZero() || e.At.Before(first)) {
			first = e.At
		}
	}
	return first, !first.IsZero()
}

// underTaskLocked reports whether m answers task id, directly or through replies that are no task.
func (s *Store) underTaskLocked(m msg.Message, id string) bool {
	re := m.Re
	for range endHops {
		if re == id {
			return true
		}
		up, ok := s.byIDLocked(re)
		if !ok || up.Kind == msg.KindTask {
			return false
		}
		re = up.Re
	}
	return false
}
