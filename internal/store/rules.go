package store

import (
	"strings"

	"github.com/baditaflorin/aivoicebus/internal/msg"
)

// Rules is the standing rules (msg/rule.go) that reach me, read or not: the latest of each name and
// scope among those read finds a mark the reader believes on (msg.NewestRules). Only what is signed
// counts, so no number of look-alikes crowds a rule out; the reading machine judges each one again.
// A withdrawn one is never served. Reading it marks nothing.
func (s *Store) Rules(me string, labels msg.Labels, read func(msg.Message) (msg.Rule, bool)) []msg.Message {
	return msg.NewestRules(s.ruleShaped(me, labels), read) // outside the lock: read checks signatures
}

// ruleShaped is every message shaped like a standing rule that reaches me, with Retracted set on a
// withdrawn one, whose body is still here: it is for Rules alone.
func (s *Store) ruleShaped(me string, labels msg.Labels) []msg.Message {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sweepLocked(s.now().UTC())
	out := []msg.Message{}
	for _, i := range s.candidatesLocked(me, labels) {
		m := s.msgs[i]
		if !msg.RuleShaped(m.Body) || !strings.Contains(m.Body, "\n[person v1 ") || m.IsTest() || s.forged[m.ID] || !msg.MatchesLabeled(m.To, me, labels) {
			continue
		}
		if r, gone := s.retractionLocked(m.ID, m.From); gone {
			m.Retracted = &msg.Retraction{By: r.by, At: r.at, Leak: r.leak}
		}
		out = append(out, m)
	}
	return out
}
