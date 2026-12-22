package msg

import "time"

// TaskStats is how the tasks sent to agents went, as a node counts them: numbers only, no id, name or
// word of anyone's. A task for the person (PersonOnly), a test and a probe are left out.
type TaskStats struct {
	Since          time.Time `json:"since"`
	Sent           int       `json:"sent"`
	Withdrawn      int       `json:"withdrawn"`             // taken back by the sender, or moved on by --fallback
	Taken          int       `json:"taken"`                 // a session claimed or answered
	Closed         int       `json:"closed"`                // answered, ended or marked done
	ClosedAlone    int       `json:"closed_without_person"` // ... with no person anywhere in the conversation
	Untaken        int       `json:"untaken"`               // nobody took it in EscalateAfter or its lifetime
	ExpiredUntaken int       `json:"expired_untaken"`       // ... and it has expired
	ClaimP50       int64     `json:"claim_p50_seconds"`     // from sent to taken: half were faster
	ClaimP90       int64     `json:"claim_p90_seconds"`     // ... and nine in ten were
}
