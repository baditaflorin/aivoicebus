package msg

import (
	"fmt"
	"regexp"
	"strings"
	"time"
)

// stuck: an agent says it is blocked instead of going silent. The thread's other side gets it as
// a progress message (a wait shows it and goes on), and the person, or a listening peer, gets a
// copy that starts with StuckPrefix.

const StuckPrefix = "[stuck] "

// Who a stuck agent asks for help, besides the thread's other side: its person (the default), any
// listening peer, or a listening session with a tool or capability (any other word).
const (
	NeedPerson = "person"
	NeedPeer   = "peer"
)

// StuckSenderQuiet is how long the session that raised a stuck notice may not be heard from (no read, send
// or wait) before the person's copy is no longer handed out: nobody is there to take the help. Long, because a
// stuck session often waits, idle, for exactly that person; the notice is back if it is heard from again.
const StuckSenderQuiet = 24 * time.Hour

// StuckSummaryRunes is the most of a stuck reason a phone notification carries.
const StuckSummaryRunes = 80

// IsStuck reports whether body is a stuck message.
func IsStuck(body string) bool { return strings.HasPrefix(body, StuckPrefix) }

// A stuck notice ends by naming the message its sender is stuck on and that message's thread, so
// that a node can tell when the sender has moved on there. The words are those every release with
// `stuck` has written, so notices already on the board are read too.
var stuckWhere = regexp.MustCompile(` \(on [a-z]+(?: [a-z]+)* ([0-9a-f]{10}), thread ([0-9a-f]{10})\)$`)

// StuckWhere is that ending: the message's kind in words, its id and its thread.
func StuckWhere(kind, id, thread string) string {
	return fmt.Sprintf(" (on %s %s, thread %s)", kind, id, thread)
}

// StuckOn is the message the stuck notice body says its sender was stuck on, and its thread; ok is false for
// a body that is not a stuck message or names none.
func StuckOn(body string) (id, thread string, ok bool) {
	if m := stuckWhere.FindStringSubmatch(body); m != nil && IsStuck(body) {
		return m[1], m[2], true
	}
	return "", "", false
}
