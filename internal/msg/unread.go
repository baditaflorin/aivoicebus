package msg

import (
	"strings"
	"time"
)

// Unread notices. A question to one session that never read its inbox again used to be lost in
// silence: its sender went on as if it had been heard. A node now tells the sender, once for each
// session that does not read, in a line made up when the sender reads its inbox and never stored. It
// is a lapse notice (lapse.go), so it is news and never an answer; a client from before those shows it
// as a progress note.
const (
	// UnreadAfter is how long a message to one session may go unread before its sender is told.
	UnreadAfter = 30 * time.Minute
	// UnreadWindow is how long after that a node still says it.
	UnreadWindow = 24 * time.Hour
	// UnreadTag starts what the notice says.
	UnreadTag = "[unread]"
	// LapseSenderUnread is the notice's name in LapseID.
	LapseSenderUnread = "sender unread"
)

// WantsReader reports whether the sender of m should hear that nobody read it: a note, a question or
// an answer to one session by name, not marked fyi (which says it may be missed), not a test, not
// for a person and not a node's own.
func WantsReader(m Message) bool {
	switch m.Kind {
	case "", KindQuestion, KindAnswer:
	default:
		return false // a task has notices of its own; a claim, progress and an end ask for nothing
	}
	return OneSession(m.To) && m.Priority() != PrioFYI && !m.IsTest() && !PersonTagged(m) &&
		!IsProbe(m.From) && !IsProbe(m.To) && !IsHuman(m.From) && !IsSystemSender(m.From) && !strings.EqualFold(m.From, m.To)
}

// IsUnreadNotice reports whether m is a node's notice that a message was not read.
func IsUnreadNotice(m Message) bool { return IsLapse(m) && strings.HasPrefix(m.Body, UnreadTag) }
