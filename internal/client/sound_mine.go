package client

import (
	"strings"

	"github.com/baditaflorin/aivoicebus/internal/msg"
	"github.com/baditaflorin/aivoicebus/internal/sound"
)

// What comes back to the sender. The person who delegates a task to another machine feels it taken
// (`claimed`) and answered (`answered`), in the voice of the machine that did it, so a conversation that
// goes out and comes back is felt both ways. It is a small step of its own on top of classify: classify says
// what a message is by itself, this says what it is to the machine that sent the message it replies to.
//
// What this machine sent is remembered by the outbox (~/.config/aivoicebus/sent.json: ids, senders, targets
// and times, never text; the last ten, at most a day old). The outbox imports this package, so it cannot be read
// from here directly: the program hands the reading in (SentRecord), and with none (a test, a process that
// never sets it) nothing is mine and every message is what classify says.

// SentRecord says which messages the machine host sent lately: id to the identity that sent it. The
// program sets it once at start (internal/cli) to what the outbox remembers. Nil, or a record that cannot
// be read, means none: the feeling for what comes back is simply absent, never an error.
var SentRecord func(host string) map[string]string

// sentOf is what the machine host sent lately, as ids of messages a person delegated or asked: a message sent by a
// worker is left out, because it is the machine's plumbing (an answer, a heartbeat, an approval request) and
// not something the person at the desk delegated; replies to it would tap for nobody's task.
type sentOf struct {
	host string
	ids  map[string]string // nil until read
	read bool
}

// newSentOf is the sent record of host, read the first time something asks (most reads see no reply at all).
func newSentOf(host string) *sentOf { return &sentOf{host: strings.ToLower(host)} }

func (s *sentOf) mine(id string) bool {
	if id == "" {
		return false
	}
	if !s.read {
		s.read = true
		if SentRecord != nil {
			s.ids = SentRecord(s.host)
		}
	}
	from, ok := s.ids[id]
	return ok && !isWorker(from)
}

// isWorker reports whether an identity is a worker session ("host/worker", "host/codex.worker"): the program's
// own writer of answers and heartbeats, not a session a person works in.
func isWorker(identity string) bool {
	_, agent, _ := strings.Cut(identity, "/")
	return agent == "worker" || strings.HasSuffix(agent, ".worker")
}

// back is what m, an arrival that classify made `received` (the weakest event), is to the machine that sent
// what it replies to: `claimed` for a claim of a message this machine sent, `answered` for an answer or a plain
// reply to one. "" when it is neither. A message that classify gave a stronger event keeps it: a reply that is
// also urgent, an approval, a stuck agent or a done is felt as that, never as `answered`, because this only looks at
// the one event nothing else claimed.
//
// Only a message whose signature holds counts: a forged claim or answer would otherwise make the person
// feel a task taken that nobody took (the nodes already close nothing on one). An unsigned message from an
// older client still counts, as it does for a voice. The bus's own notices, the throwaway probe and the
// test lane are never anyone's reply.
func (s *sentOf) back(m msg.Message) sound.Event {
	if m.Re == "" || m.Retracted != nil || m.IsTest() || msg.IsProbe(m.From) || msg.IsSystemSender(m.From) ||
		m.Verified == msg.VerifiedBad || m.Verified == msg.VerifiedChanged {
		return ""
	}
	var e sound.Event
	switch m.Kind {
	case msg.KindClaim:
		e = sound.Claimed
	case msg.KindAnswer, "":
		e = sound.Answered
	default:
		return "" // a question, a task, an end, a state or a decline in a thread of mine says what it is by itself
	}
	if !s.mine(m.Re) {
		return ""
	}
	return e
}

// claimOfMine reports whether m is the bus's own claim of a task this machine sent: the one protocol message
// a person is told of, because it is the answer to "did anyone take it".
func (s *sentOf) claimOfMine(m msg.Message) bool {
	return m.Kind == msg.KindClaim && s.back(m) == sound.Claimed
}
