package hook

import (
	"fmt"
	"time"

	"github.com/baditaflorin/aivoicebus/internal/msg"
)

// The right moment. A message that waits for the next session start reaches a working agent hours late; one
// that is pushed into the work at once turns the agents to talking with each other. So each message has a
// moment: MomentNow is after the tool call that is running, MomentBreak is where the work pauses anyway (the
// end of a turn, or the person's next prompt), and MomentQuiet is the next session start. Decide says which,
// and May says whether a moment has come. Both are pure: what they need to know is in their arguments.

// Moment is when a message may be shown to the session it is for.
type Moment int

const (
	MomentQuiet Moment = iota // at the next session start
	MomentBreak               // at the end of the turn, or with the person's next prompt
	MomentNow                 // after the tool call that is running
)

func (m Moment) String() string { return [...]string{"quiet", "break", "now"}[m] }

// Point is where in a session's work a hook runs.
type Point string

const (
	AfterTool Point = "tool"   // a tool call ended; the agent is in the middle of a step
	TurnEnd   Point = "turn"   // the agent is about to stop
	OnPrompt  Point = "prompt" // the person wrote
)

const (
	// interruptEvery is the least time between two interruptions of one session's work, and between two
	// turns kept going for a message.
	interruptEvery = 10 * time.Minute
	// threadLimit is how often one thread may come up in a session before the person writes again.
	threadLimit = 2
	// coldAfter is how long a session may be idle before its prompt cache is taken for gone: what is shown
	// to it then costs the whole conversation again, so only the person wakes it.
	coldAfter = 50 * time.Minute
)

// Waiting is what the policy needs to know of one unread message.
type Waiting struct {
	ID      string    `json:"id"`
	Thread  string    `json:"thread"`
	Prio    string    `json:"prio,omitempty"`
	Kind    string    `json:"kind,omitempty"`
	At      time.Time `json:"at"`
	Exp     time.Time `json:"exp,omitzero"`
	Direct  bool      `json:"direct,omitempty"`  // addressed to this session alone
	Answers bool      `json:"answers,omitempty"` // it replies to a message this session sent
	Offered bool      `json:"offered,omitempty"` // a task the nodes offer to this session alone
	Notice  bool      `json:"notice,omitempty"`  // a node's own notice, not an agent's words
	Brake   bool      `json:"brake,omitempty"`   // a pause or resume of the whole mesh
	Person  bool      `json:"person,omitempty"`  // the person signed it with their fingerprint
}

// waitingOf reads what the policy needs from m, for session me; sent reports whether me sent a message.
func waitingOf(m msg.Message, me string, sent func(id string) bool) Waiting {
	w := Waiting{ID: m.ID, Thread: m.Thread, Prio: m.Priority(), Kind: m.Kind, At: m.At,
		Direct: m.To == me || m.Inherited != "", Offered: m.Offer != nil, Notice: m.From == noticeFrom || msg.IsSystemSender(m.From),
		Person: m.Person != ""}
	if w.Thread == "" {
		w.Thread = m.ID
	}
	if m.Exp != nil {
		w.Exp = *m.Exp
	}
	_, _, pause := msg.ParsePause(m.Body)
	w.Brake = pause || msg.IsResume(m.Body)
	w.Answers = isReplyCandidate(m, me) && sent != nil && sent(m.Re)
	return w
}

// Working is what the policy needs to know of the session.
type Working struct {
	Shown      time.Time      // when a message was last shown in the middle of its work or kept its turn going
	Continued  time.Time      // when its turn was last kept going for a message
	Active     time.Time      // the last sign of the agent at work; zero when not known
	Threads    map[string]int // how often each thread came up since the person last wrote
	QuietHours bool           // the person's do-not-disturb setting is on
	Stopping   bool           // this end of turn already follows one a hook kept going
}

// Decide says which moment is the right one for m, and why.
func Decide(m Waiting, s Working, now time.Time) (Moment, string) {
	switch {
	case !m.Exp.IsZero() && !now.Before(m.Exp):
		return MomentQuiet, "expired"
	case m.Brake:
		return MomentNow, "a pause or resume of the mesh"
	case m.Person && m.Direct:
		return MomentNow, "the person signed it"
	case m.Offered && m.Prio != msg.PrioFYI:
		return quietHours(s, MomentBreak, "a task offered to this session")
	case !m.Direct:
		return MomentQuiet, "to a group"
	case m.Prio == msg.PrioUrgent:
		return brakes(m, s, now, "urgent")
	case m.Notice:
		return MomentQuiet, "a node's notice"
	case m.Prio == msg.PrioFYI:
		return MomentQuiet, "fyi"
	case m.Kind == msg.KindProgress || m.Kind == msg.KindClaim || m.Kind == msg.KindLease:
		return MomentQuiet, m.Kind
	case m.Answers && (m.Kind == msg.KindAnswer || m.Kind == msg.KindEnd || m.Kind == ""):
		if s.QuietHours {
			return MomentQuiet, "quiet hours"
		}
		return brakes(m, s, now, "an answer to this session")
	case m.Kind == msg.KindQuestion || m.Kind == msg.KindTask:
		return quietHours(s, MomentBreak, "a "+m.Kind)
	}
	return quietHours(s, MomentBreak, "to this session")
}

func quietHours(s Working, m Moment, why string) (Moment, string) {
	if s.QuietHours {
		return MomentQuiet, "quiet hours"
	}
	return m, why
}

// brakes holds back what would be shown now when the session was interrupted just before, or by the same
// thread too often.
func brakes(m Waiting, s Working, now time.Time, why string) (Moment, string) {
	if n := s.Threads[m.Thread]; n >= threadLimit {
		return MomentBreak, fmt.Sprintf("%s, but its thread came up %d times already", why, n)
	}
	if ago := now.Sub(s.Shown); !s.Shown.IsZero() && ago < interruptEvery {
		return MomentBreak, fmt.Sprintf("%s, but interrupted %dm ago", why, int(ago.Minutes()))
	}
	return MomentNow, why
}

// May reports whether a message whose moment is when may be shown at point p. A turn is kept going only
// once: not when it was already kept going, by this hook or another, not for a thread that came up threadLimit
// times (urgent ones excepted), and not in a session that has gone cold.
func May(m Waiting, when Moment, p Point, s Working, now time.Time) bool {
	switch p {
	case AfterTool:
		return when == MomentNow
	case OnPrompt:
		return when >= MomentBreak
	case TurnEnd:
		return when >= MomentBreak && !s.Stopping &&
			(s.Continued.IsZero() || now.Sub(s.Continued) >= interruptEvery) &&
			(s.Active.IsZero() || now.Sub(s.Active) < coldAfter) &&
			(s.Threads[m.Thread] < threadLimit || m.Prio == msg.PrioUrgent || m.Brake)
	}
	return false
}
