package store

import (
	"slices"
	"strings"
	"time"

	"github.com/baditaflorin/aivoicebus/internal/msg"
)

// TaskStats counts how the tasks for agents sent since since went (msg.TaskStats).
func (s *Store) TaskStats(since time.Time) msg.TaskStats {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now().UTC()
	s.sweepLocked(now)
	out := msg.TaskStats{Since: since.UTC()}
	var claims []time.Duration
	for _, m := range s.msgs {
		if m.Kind != msg.KindTask || m.At.Before(since) || m.IsTest() || msg.IsProbe(m.From) || msg.IsProbe(m.To) || s.forged[m.ID] || msg.PersonOnly(m) {
			continue
		}
		out.Sent++
		if s.retractedLocked(m.ID, m.From) {
			out.Withdrawn++
			continue
		}
		owner, taken := s.taskOwnerLocked(m)
		closed, person := s.taskOutcomeLocked(m)
		switch {
		case taken:
			out.Taken++
			claims = append(claims, max(owner.At.Sub(m.At), 0))
		case !closed:
			exp, expires := m.ExpiresAt()
			if expired := expires && now.After(exp); expired || now.Sub(m.At) >= msg.EscalateAfter {
				out.Untaken++
				if expired {
					out.ExpiredUntaken++
				}
			}
		}
		if closed {
			out.Closed++
			if !person {
				out.ClosedAlone++
			}
		}
	}
	slices.Sort(claims)
	out.ClaimP50, out.ClaimP90 = percentile(claims, 50), percentile(claims, 90)
	return out
}

// percentile is the p-th percentile of d, sorted, in seconds (0 for none): the smallest value that
// at least p in a hundred do not exceed.
func percentile(d []time.Duration, p int) int64 {
	if len(d) == 0 {
		return 0
	}
	return int64(d[(len(d)*p+99)/100-1] / time.Second)
}

// taskOutcomeLocked reports whether task m was closed (somebody but its sender replied to it, ended
// the conversation or marked it done), and whether a person had any part in it: wrote or was written
// to in its conversation, was asked for an approval there, or settled it.
func (s *Store) taskOutcomeLocked(m msg.Message) (closed, person bool) {
	if len(s.settles[m.ID]) > 0 {
		person = true
	}
	for _, i := range s.threads[m.Thread] {
		t := s.msgs[i]
		if t.ID == m.ID || s.forged[t.ID] || s.retractedLocked(t.ID, t.From) {
			continue
		}
		first, _, _ := strings.Cut(strings.TrimSpace(t.Body), "\n")
		if msg.IsHuman(t.From) || msg.IsHuman(t.To) || strings.HasPrefix(first, msg.ApprovalTag) || len(s.settles[t.ID]) > 0 {
			person = true
		}
		if t.From == m.From || t.Re != m.ID && t.Kind != msg.KindEnd {
			continue
		}
		state, _, isState := msg.StateOf(t)
		switch {
		case isState:
			closed = closed || state == msg.StateDone
		case t.Kind == "" || t.Kind == msg.KindAnswer || t.Kind == msg.KindEnd:
			if _, replaces := s.validAmendLocked(t); !replaces {
				closed = true
			}
		}
	}
	return closed, person
}
