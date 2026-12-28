package msg

import (
	"crypto/sha256"
	"encoding/hex"
	"strconv"
	"strings"
	"time"
)

// Lapse notices. A task nobody takes used to end in silence: its sender was told nothing unless a
// `watch` ran there, the person was told only when a session happened to read its offer, and at its
// expiry it dropped out of everything, the person's line included. A node now says so to the session
// that sent it and to the person of the machine it was meant for, by a message made up when they read
// their inbox and never stored (like a retraction notice): nothing is added to the wire, and nobody
// may act on the task who could not before. It is offered as it was, or it has expired.
const (
	// LapseFrom is the sender of a lapse notice. Only a node speaks as SystemHost.
	LapseFrom = SystemHost + "/tasks"

	// LapseWindow is how long after a task expired a node still says it did.
	LapseWindow = 72 * time.Hour

	// UntakenTag and ExpiredTag start what a lapse notice says, after the person's tag when it has one.
	UntakenTag = "[untaken]"
	ExpiredTag = "[expired untaken]"
)

// The notices a task can give, each once to its reader.
const (
	LapseSenderUntaken = "sender untaken"
	LapseSenderExpired = "sender expired"
	LapsePersonExpired = "person expired"
)

// LapseID is the id of notice what about task: the same on every node, so an acknowledgement given
// on one holds on all. probe steps past an id a message already has. The person's "still untaken"
// notice is not one of these: it goes under EscalationID, so it and the message a session writes are
// one thing.
func LapseID(what, task string, probe int) string {
	for ; ; probe++ {
		h := sha256.Sum256([]byte("aivoicebus lapse " + what + "\x00" + task + "\x00" + strconv.Itoa(probe)))
		if id := hex.EncodeToString(h[:5]); !IsTestID(id) && !IsSuccessorID(id) {
			return id
		}
	}
}

// IsLapse reports whether m is a node's lapse notice about the task it answers (Re).
func IsLapse(m Message) bool { return m.From == LapseFrom && m.Re != "" }

// IsExpiredLapse reports whether m is a lapse notice that says the task expired.
func IsExpiredLapse(m Message) bool {
	if !IsLapse(m) {
		return false
	}
	body := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(m.Body), PersonTag))
	return strings.HasPrefix(body, ExpiredTag)
}

// SaysNobodyTook reports whether m is news that a task is still nobody's: a decline, a lapse notice,
// or one machine of a group saying it already has what was asked. Each can reach a waiting sender as
// progress, and none may count as a claim.
func SaysNobodyTook(m Message) bool {
	return IsDecline(m) || IsLapse(m) || m.Kind == KindProgress && IsMetNote(m)
}
