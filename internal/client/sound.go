package client

import (
	"github.com/baditaflorin/aivoicebus/internal/config"
	"github.com/baditaflorin/aivoicebus/internal/msg"
	"github.com/baditaflorin/aivoicebus/internal/sound"
)

// The taps a person can ask for on the trackpad (`aivoicebus sound`) are asked for here because every command, hook,
// MCP tool and worker reaches the nodes through a Client: one place hears a send, a retraction and
// the mail that arrives. All of it is a no-op until the person turned sounds on, and none of it can
// fail a call.

// The two calls into the sound package, variables so a test can listen instead of tap.
var (
	soundsOn  = sound.Enabled
	playSound = sound.Play
)

// heardAs is the name the messages already announced by a tap are recorded under (config.Told):
// one per machine, so two sessions reading one message make one tap.
const heardAs = "sound-received"

// protocol reports whether m is the bus talking to itself (a claim, a lease), not a message a person
// would count as sent or received.
func protocol(m msg.Message) bool { return m.Kind == msg.KindClaim || m.Kind == msg.KindLease }

// soundSent is the sound of m having gone out. A test-lane message (selftest) and the throwaway probe
// of `join` and `selftest` make none: they are the bus checking itself.
func (c *Client) soundSent(m msg.Message) {
	if c.Lane || m.IsTest() || protocol(m) || msg.IsProbe(m.From) {
		return
	}
	playSound(sound.Sent, sound.Options{})
}

// soundRetracted is the sound of a message of this machine taken back, by the identity by.
func soundRetracted(by string) {
	if !msg.IsProbe(by) {
		playSound(sound.Retracted, sound.Options{})
	}
}

// NoteHeard marks the messages of ms that this machine has not made a sound for before, in the record
// every session shares (config.Told under heardAs), and returns them: the ones that are news. It makes no
// sound itself: soundReceived does for a session's read, and `aivoicebus listen` for mail it sees before any
// session reads it, so that whoever gets there second finds it already counted. A message of me's own, one
// taken back and the bus's own protocol are not news. They are marked as they are counted, in quiet hours
// too, so one that arrived then does not sound when they end.
func NoteHeard(me string, ms []msg.Message) (fresh []msg.Message) {
	for _, m := range ms {
		if m.From == me || m.Retracted != nil || protocol(m) || config.Told(heardAs, m.ID) {
			continue
		}
		config.NoteTold(heardAs, m.ID)
		fresh = append(fresh, m)
	}
	return fresh
}

// feeling is what an arrival is to the person: the event it taps, and whether it is urgent (the one thing
// quiet hours let through).
type feeling struct {
	event  sound.Event
	urgent bool
	from   string // the machine it came from, whose voice it has
}

// What arriving mail is, first match wins: what needs the person (an escalated task, a stuck agent, an
// approval or question), a task, what the sender called urgent, then what happened to a thread (a done, an
// end). A task comes before urgent because every task is urgent unless its sender said otherwise (it is
// shown on the next prompt, outbox.Prepare), so urgent first would make every task sound urgent and leave
// `task` unheard. The message's own fields and the tags this program writes decide, never the rest of its
// text, and whatever is decided only picks a row of the program's table of patterns.
func classify(m msg.Message) sound.Event {
	state, _, _ := msg.StateOf(m)
	switch {
	case msg.IsEscalation(m):
		return sound.Escalated
	case msg.IsStuck(m.Body) || state == msg.StateStuck:
		return sound.Stuck
	case msg.MustAnswer(m) || (msg.PersonOnly(m) && m.Kind == msg.KindTask):
		return sound.Approval
	case m.Kind == msg.KindTask:
		return sound.Task
	case m.Prio == msg.PrioUrgent:
		return sound.Urgent
	case state == msg.StateDone:
		return sound.Done
	case m.Kind == msg.KindEnd:
		return sound.Ended
	}
	return sound.Received
}

// pressing ranks the events by how soon they need the person, for the one tap a read makes.
var pressing = map[sound.Event]int{
	sound.Approval: 8, sound.Escalated: 7, sound.Stuck: 6, sound.Urgent: 5, sound.Task: 4, sound.Done: 3, sound.Ended: 2, sound.Received: 1,
}

// outranks reports whether a is to be felt instead of b: an urgent one first (it is the one that gets
// through quiet hours), then the more pressing event.
func (a feeling) outranks(b feeling) bool {
	if a.urgent != b.urgent {
		return a.urgent
	}
	return pressing[a.event] > pressing[b.event]
}

// TapArrivals makes the one tap for fresh, the messages NoteHeard returned: the one of them that is most
// pressing, in its event's pattern and in the voice of the machine it came from. A session's read does it
// (soundReceived) and so does `aivoicebus listen` for mail it sees first, so the same message is the same tap
// either way. A `fleet update` task that once told the person to install a release is counted by NoteHeard
// but is no tap of its own: it waits for nobody once the machine runs that release. It does nothing for an
// empty fresh, and like every sound it is Play's to silence (the setting, quiet hours, a Focus).
func TapArrivals(fresh []msg.Message) {
	var best feeling
	for _, m := range fresh {
		if msg.UpdateTaskRelease(m) != "" {
			continue
		}
		f := feeling{event: classify(m), urgent: m.Prio == msg.PrioUrgent}
		// A notice of the mesh itself is no machine's voice, and neither is a message whose signature does not
		// hold (it is not what its From says); an unsigned one from an older client still is.
		if !msg.IsSystemSender(m.From) && m.Verified != msg.VerifiedBad && m.Verified != msg.VerifiedChanged {
			f.from = msg.HostOf(m.From)
		}
		if best.event == "" || f.outranks(best) {
			best = f
		}
	}
	if best.event != "" {
		playSound(best.event, sound.Options{Urgent: best.urgent, Machine: best.from})
	}
}

// soundReceived makes one sound for the unread messages ms that session me was just handed and
// this machine has not made a sound for before (NoteHeard), in the voice of the machine it came from
// (TapArrivals).
func soundReceived(me string, ms []msg.Message) {
	if len(ms) == 0 || msg.IsProbe(me) || !soundsOn() {
		return
	}
	TapArrivals(NoteHeard(me, ms))
}
