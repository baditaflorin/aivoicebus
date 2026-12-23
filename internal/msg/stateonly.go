package msg

import (
	"regexp"
	"strings"
)

// ClaimBody is what a claim says when its sender adds nothing.
const ClaimBody = "taking this"

// WorkerRunning is what a worker's claim says when it starts on the task at once.
func WorkerRunning(host string) string { return "the worker on " + host + " is running it now" }

// WorkerApproved is the progress a worker sends when the person approved the task it holds.
func WorkerApproved(host string) string {
	return "[worker on " + host + "] approved by the person: running it now."
}

var stateOnlyRe = regexp.MustCompile(`^(the worker on \S+ is running it now|\[worker on \S+\] approved by the person: running it now\.)$`)

// workerNote is what a worker's word that it started adds to the state of its task ("" for any other message).
func workerNote(m Message) string {
	if stateOnlyRe.MatchString(strings.TrimSpace(m.Body)) && (m.Kind == KindClaim || m.Kind == KindProgress) {
		return "a worker is running it"
	}
	return ""
}

// StateOnly reports whether m says no more than that a task was taken or is running: a claim with
// nothing of its sender's own in it, or a worker's word that it started. The nodes keep it, because
// it is what makes the task somebody's, and `status`, `thread` and a wait for the answer show it; it is
// not put before a reader who did not ask.
func StateOnly(m Message) bool {
	if m.Re == "" || m.Retracted != nil || m.Kind != KindClaim && m.Kind != KindProgress {
		return false
	}
	body := strings.TrimSpace(m.Body)
	return m.Kind == KindClaim && (body == ClaimBody || body == "") || workerNote(m) != ""
}
