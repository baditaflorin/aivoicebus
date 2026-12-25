package store

import (
	"strings"

	"github.com/baditaflorin/aivoicebus/internal/msg"
)

// rulesKept is the most rule messages a read is given, the newest ones.
const rulesKept = 200

// Rules is every message shaped like a standing rule (msg/rule.go) that reaches me, read or not, the
// expired and the replaced ones too: only the reading machine can check the person's mark, so it, not
// this node, picks what stands. A withdrawn one is left out. Reading it marks nothing.
func (s *Store) Rules(me string, labels msg.Labels) []msg.Message {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sweepLocked(s.now().UTC())
	out := []msg.Message{}
	for _, i := range s.candidatesLocked(me, labels) {
		m := s.msgs[i]
		// The mark is the last line: asking for one keeps a peer's look-alikes from crowding out the real ones.
		if !msg.RuleShaped(m.Body) || !strings.Contains(m.Body, "\n[person v1 ") || m.IsTest() || s.forged[m.ID] || !msg.MatchesLabeled(m.To, me, labels) {
			continue
		}
		if _, gone := s.retractionLocked(m.ID, m.From); gone {
			continue
		}
		out = append(out, m)
	}
	return out[max(0, len(out)-rulesKept):]
}
