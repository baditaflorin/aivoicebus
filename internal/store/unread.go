package store

import (
	"fmt"
	"slices"
	"time"

	"github.com/baditaflorin/aivoicebus/internal/msg"
)

// Unread notices (see msg/unread.go), made up like lapse notices when the sender reads.

// indexAskLocked notes message i (m) for the session that sent it.
func (s *Store) indexAskLocked(i int, m msg.Message) {
	if msg.WantsReader(m) {
		s.sentAsks[m.From] = append(s.sentAsks[m.From], i)
	}
}

// unreadNoticesLocked is what sender me is told about messages nobody read, one line for each session
// that does not read, oldest first, at most msg.MaxNotices. A session me was told about is not named
// again while the message it was told about stays unread.
func (s *Store) unreadNoticesLocked(me string, now time.Time) []msg.Message {
	idxs := slices.DeleteFunc(s.sentAsks[me], func(i int) bool {
		return now.Sub(s.msgs[i].At) > msg.UnreadAfter+msg.UnreadWindow
	})
	if len(idxs) == 0 {
		delete(s.sentAsks, me)
		return nil
	}
	s.sentAsks[me] = idxs
	type quiet struct {
		first msg.Message
		n     int
		told  bool
	}
	by := map[string]*quiet{}
	var order []string
	for _, i := range idxs {
		m := s.msgs[i]
		if now.Sub(m.At) < msg.UnreadAfter || !s.unheardLocked(m) {
			continue
		}
		q := by[m.To]
		if q == nil {
			q = &quiet{first: m}
			by[m.To] = q
			order = append(order, m.To)
		}
		q.n++
		q.told = q.told || s.acks[s.lapseIDLocked(msg.LapseSenderUnread, m.ID)][me]
	}
	var out []msg.Message
	for _, to := range order {
		q := by[to]
		if q.told {
			continue
		}
		m := q.first
		until := m.At.Add(msg.UnreadAfter + msg.UnreadWindow)
		out = append(out, msg.Message{ID: s.lapseIDLocked(msg.LapseSenderUnread, m.ID), From: msg.LapseFrom, To: me, Re: m.ID, Thread: m.Thread,
			Kind: msg.KindProgress, At: m.At.Add(msg.UnreadAfter), Exp: &until, Body: s.unreadBodyLocked(m, q.n, now)})
		if len(out) == msg.MaxNotices {
			break
		}
	}
	return out
}

// unheardLocked reports whether nobody but its sender has shown to know message m, which still
// stands: no receipt, no answer, not withdrawn, replaced or run out before anyone could be late.
func (s *Store) unheardLocked(m msg.Message) bool {
	if exp, ok := m.ExpiresAt(); ok && exp.Before(m.At.Add(msg.UnreadAfter)) {
		return false
	}
	if s.forged[m.ID] || s.readByOthersLocked(m) || s.retractedLocked(m.ID, m.From) || s.supersededLocked(m) || s.replacedLocked(m) || s.answeredLocked(m) {
		return false
	}
	for _, i := range s.threads[m.Thread] { // it wrote in the thread since, or the sender ended it
		if t := s.msgs[i]; t.At.After(m.At) && (t.From == m.To || t.From == m.From && t.Kind == msg.KindEnd) && !s.retractedLocked(t.ID, t.From) {
			return false
		}
	}
	return true
}

// unreadBodyLocked is the line: which message, how long the session has been quiet, and who is there
// in its place. It quotes nothing anyone wrote.
func (s *Store) unreadBodyLocked(m msg.Message, n int, now time.Time) string {
	to, more := msg.SafeName(m.To), ""
	if n > 1 {
		more = fmt.Sprintf(" and %d more", n-1)
	}
	e, known := s.entryLocked(m.To, now)
	about := "it was never heard from"
	if known {
		about = "last heard from " + msg.SpanWords(max(now.Sub(e.Seen), 0).Truncate(time.Minute)) + " ago"
	}
	next := "aivoicebus who shows who else is there"
	switch {
	case known && !msg.Gone(e, now):
		next = "it may still read it"
	case known:
		others := slices.DeleteFunc(s.hostRosterLocked(msg.HostOf(m.To), now), func(o msg.RosterEntry) bool { return o.Me == m.From })
		if heir, ok := msg.Successor(e, others, func(who string) time.Time { return s.seen[who].since }, now); ok {
			next = msg.SafeName(heir.Me) + " works there now"
			if m.Inheritable() {
				next += " and is handed it when it reads"
			}
		}
	}
	return fmt.Sprintf("%s %s has not read your message %s%s (sent %s): %s; %s.", msg.UnreadTag, to, m.ID, more, m.At.UTC().Format("Jan 2 15:04 UTC"), about, next)
}
