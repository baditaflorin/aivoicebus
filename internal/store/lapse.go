package store

import (
	"fmt"
	"slices"
	"time"

	"github.com/baditaflorin/aivoicebus/internal/msg"
)

// Lapse notices (see msg/lapse.go). Like retraction notices they are made up when a reader reads and
// never stored: what a node holds of them is the list of tasks each sender and each machine's person
// has, and the acknowledgements, which replicate as any other.

// indexLapseLocked notes task i (m) for the session that sent it and for the machine whose person
// would be told about it.
func (s *Store) indexLapseLocked(i int, m msg.Message) {
	if m.Kind != msg.KindTask || m.IsTest() || msg.IsProbe(m.From) || msg.IsProbe(m.To) || msg.IsSystemSender(m.From) {
		return
	}
	s.sentTasks[m.From] = append(s.sentTasks[m.From], i)
	host := msg.HostOf(msg.EscalationTo(m))
	s.hostTasks[host] = append(s.hostTasks[host], i)
}

// lapsesLocked is what reader me is told about tasks nobody takes, oldest first, at most
// msg.MaxNotices: the person of a machine about those meant for it, a session about those it sent.
func (s *Store) lapsesLocked(me string, now time.Time) []msg.Message {
	index, key := s.sentTasks, me
	person := msg.IsHuman(me)
	if person {
		index, key = s.hostTasks, msg.HostOf(me)
	}
	idxs := index[key]
	if len(idxs) == 0 {
		return nil
	}
	// A task whose notices are all past is dropped for good: its expiry never moves, and one that
	// never expires is forgotten after the longest life a message can have.
	idxs = slices.DeleteFunc(idxs, func(i int) bool {
		m := s.msgs[i]
		if exp, ok := m.ExpiresAt(); ok {
			return now.Sub(exp) > msg.LapseWindow
		}
		return now.Sub(m.At) > msg.MaxTTL
	})
	if len(idxs) == 0 {
		delete(index, key)
		return nil
	}
	index[key] = idxs
	var out []msg.Message
	for _, i := range idxs {
		m := s.msgs[i]
		n, ok := s.lapseLocked(m, me, person, now)
		if !ok {
			continue
		}
		if out = append(out, n); len(out) == msg.MaxNotices {
			break
		}
	}
	return out
}

// lapseLocked is the notice reader me is owed about task m now, or false when it is owed none:
// nobody has waited long enough, the task was taken, answered, closed, withdrawn, replaced or
// settled, or me already acknowledged the notice.
func (s *Store) lapseLocked(m msg.Message, me string, person bool, now time.Time) (msg.Message, bool) {
	exp, expires := m.ExpiresAt()
	expired := expires && now.After(exp)
	if !expired && now.Sub(m.At) < msg.EscalateAfter {
		return msg.Message{}, false
	}
	if s.forged[m.ID] || s.retractedLocked(m.ID, m.From) || s.supersededLocked(m) || s.replacedLocked(m) || s.settledForLocked(m, msg.EscalationTo(m)) {
		return msg.Message{}, false
	}
	if _, taken := s.taskOwnerLocked(m); taken || s.answeredLocked(m) {
		return msg.Message{}, false
	}
	if _, done := s.taskDoneLocked(m); done { // by its sender too: answeredLocked counts only the others' replies
		return msg.Message{}, false
	}
	if person && s.personEndedLocked(m, me) {
		return msg.Message{}, false
	}
	// Which notice, and when it fell due. Its words are put together only for one not yet read.
	n := msg.Message{From: msg.LapseFrom, To: me, Re: m.ID, Thread: m.Thread}
	switch {
	case person && expired:
		// An approval or a token hand is asked for again by its sender, never settled; a fleet update
		// that expired may well have been applied another way.
		if msg.MustAnswer(m) || msg.UpdateTaskRelease(m) != "" {
			return msg.Message{}, false
		}
		n.ID, n.At = s.lapseIDLocked(msg.LapsePersonExpired, m.ID), exp
	case person:
		// The message a session writes when it was shown the offer and nobody else took it. With no
		// session about to write it, the node says it, under the same id.
		if _, told := s.escalationLocked(m.ID); told || !msg.Offered(m) {
			return msg.Message{}, false
		}
		n.ID, n.At = msg.EscalationID(m.ID), m.At.Add(msg.EscalateAfter)
	case expired:
		n.ID, n.At = s.lapseIDLocked(msg.LapseSenderExpired, m.ID), exp
		n.Kind = msg.KindProgress // news about a task, never an answer to it: a wait shows it and goes on
	default:
		n.ID, n.At = s.lapseIDLocked(msg.LapseSenderUntaken, m.ID), m.At.Add(msg.EscalateAfter)
		n.Kind = msg.KindProgress
	}
	if s.acks[n.ID][me] {
		return msg.Message{}, false
	}
	sent := m.At.UTC().Format("Jan 2 15:04 UTC")
	why := s.whyUntakenLocked(m, expired, now)
	switch {
	case person && expired:
		n.Body = fmt.Sprintf("%s %s Task %s, which %s sent to %s on %s, expired %s and nobody took it, so it was not done: %s. aivoicebus thread %s shows it; aivoicebus done %s clears this line.",
			msg.PersonTag, msg.ExpiredTag, m.ID, msg.SafeName(m.From), msg.SafeName(m.To), sent, exp.UTC().Format("Jan 2 15:04 UTC"), why, m.ID, n.ID)
	case person:
		if m.Priority() == msg.PrioUrgent {
			n.Prio = msg.PrioUrgent
		}
		n.Body = fmt.Sprintf("%s Nobody took task %s, which %s sent to %s on %s: %s. To have it done, tell one of your sessions to take it (aivoicebus claim %s); aivoicebus status %s shows who was offered it.",
			msg.PersonTag, m.ID, msg.SafeName(m.From), msg.SafeName(m.To), sent, why, m.ID, m.ID)
	case expired:
		n.Body = fmt.Sprintf("%s Your task %s to %s (sent %s) expired %s and nobody took it, so it was not done: %s. Send it again if it is still wanted (aivoicebus who says where someone is).",
			msg.ExpiredTag, m.ID, msg.SafeName(m.To), sent, exp.UTC().Format("Jan 2 15:04 UTC"), why)
	default:
		until := ""
		if expires {
			until = " It is offered until " + exp.UTC().Format("Jan 2 15:04 UTC") + "."
		}
		n.Body = fmt.Sprintf("%s Nobody has taken your task %s to %s (sent %s): %s.%s To withdraw it: aivoicebus cancel %s",
			msg.UntakenTag, m.ID, msg.SafeName(m.To), sent, why, until, m.ID)
	}
	switch {
	case expired:
		until := exp.Add(msg.LapseWindow)
		n.Exp = &until
	case expires:
		n.Exp = &exp
	}
	return n, true
}

// lapseIDLocked is the id of a notice: the first probe no held message has, so a message sent
// ahead under the id does not stand in for it.
func (s *Store) lapseIDLocked(what, task string) string {
	id := msg.LapseID(what, task, 0)
	for probe := 1; ; probe++ {
		if _, taken := s.byIDLocked(id); !taken {
			return id
		}
		id = msg.LapseID(what, task, probe)
	}
}

// answeredLocked reports whether anybody but its sender said something about task m that shows it
// got somewhere: an answer, an end, a state or progress. A decline and the message that tells the
// person nobody took it are not that, and a withdrawn or forged one counts for nothing.
func (s *Store) answeredLocked(m msg.Message) bool {
	for _, i := range s.threads[m.Thread] {
		t := s.msgs[i]
		if t.Re != m.ID || t.ID == m.ID || t.From == m.From || s.forged[t.ID] || msg.IsDecline(t) || msg.IsEscalation(t) || s.retractedLocked(t.ID, t.From) {
			continue
		}
		if _, replaces := s.validAmendLocked(t); !replaces {
			return true
		}
	}
	return false
}

// whyUntakenLocked says why task m is still nobody's, from what this node knows: who it was shown
// to, who passed it on, and who is about. It quotes nothing a peer wrote.
func (s *Store) whyUntakenLocked(m msg.Message, expired bool, now time.Time) string {
	shown, declined := 0, 0
	for _, st := range s.offerStepsLocked(m, now) {
		if msg.IsHuman(st.By) || st.By == QuarantineBy {
			continue
		}
		shown++
		if st.Outcome == msg.OfferDeclined {
			declined++
		}
	}
	switch {
	case msg.IsHuman(m.To):
		return "the person it was sent to has not taken it"
	case msg.OneSession(m.To) && shown == 0:
		why := "the session it names has not read it"
		if e, known := s.entryLocked(m.To, now); !expired && known && msg.Gone(e, now) {
			why += " and was last heard from " + msg.SpanWords(now.Sub(e.Seen).Truncate(time.Minute)) + " ago"
		}
		return why
	case msg.OneSession(m.To):
		return "the session it names read it and did not take it"
	case shown == 0 && expired:
		return "no session it reaches ever read it"
	case shown == 0:
		if n := s.liveForLocked(m, now); n > 0 {
			return fmt.Sprintf("%d live session(s) it reaches have not read it yet", n)
		}
		if n := s.busyForLocked(m, now); n > 0 {
			return fmt.Sprintf("%d live session(s) it reaches take no such task (label %s): send it to one by name", n, msg.OffersLabel)
		}
		return "no session it reaches has been heard from in the last " + msg.SpanWords(msg.OfferLiveWithin)
	}
	passed := ""
	if declined > 0 {
		passed = fmt.Sprintf(" (%d passed it on)", declined)
	}
	return fmt.Sprintf("%d session(s) were shown it and none took it%s", shown, passed)
}

// liveForLocked counts the sessions task m can be offered to that were heard from lately.
func (s *Store) liveForLocked(m msg.Message, now time.Time) int {
	return s.countForLocked(m, now, func(e msg.RosterEntry) bool { return msg.OfferTier(e, m, now) >= 0 })
}

// busyForLocked counts the live sessions task m reaches whose labels say they do not take it.
func (s *Store) busyForLocked(m msg.Message, now time.Time) int {
	return s.countForLocked(m, now, func(e msg.RosterEntry) bool {
		takes, _ := e.Labels.TakesOffer(m)
		return !takes && now.Sub(e.Seen) <= msg.OfferLiveWithin
	})
}

func (s *Store) countForLocked(m msg.Message, now time.Time, counts func(msg.RosterEntry) bool) int {
	n := 0
	for k, v := range s.seen {
		if k == m.From || msg.IsHuman(k) || msg.IsProbe(k) || msg.IsSystemSender(k) || !msg.MatchesLabeled(m.To, k, v.labels) {
			continue
		}
		if e, ok := s.entryLocked(k, now); ok && counts(e) {
			n++
		}
	}
	return n
}
