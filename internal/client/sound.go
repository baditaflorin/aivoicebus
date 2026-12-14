package client

import (
	"strings"

	"github.com/baditaflorin/aivoicebus/internal/config"
	"github.com/baditaflorin/aivoicebus/internal/msg"
	"github.com/baditaflorin/aivoicebus/internal/sound"
)

// The taps a person can ask for on the trackpad (`aivoicebus sound`) are asked for here because every command, hook,
// MCP tool and worker reaches the nodes through a Client: one place hears a send, a retraction and
// the mail that arrives. All of it is a no-op until the person turned sounds on, and none of it can
// fail a call.

// The two calls into the sound package, variables so a test can listen instead of tap. A session's read is
// announced when any output is on, the trackpad's taps or the keyboard light (sound.Active).
var (
	soundsOn  = sound.Active
	playSound = sound.Play
)

// heardAs is the name the messages already announced by a tap are recorded under (config.Told):
// one per machine, so two sessions reading one message make one tap.
const heardAs = "sound-received"

// protocol reports whether m is the bus talking to itself (a claim, a lease), not a message a person
// would count as sent or received.
func protocol(m msg.Message) bool { return m.Kind == msg.KindClaim || m.Kind == msg.KindLease }

// soundSent is the sound of m having gone out. A test-lane message (selftest) and the throwaway probe
// of `join` and `selftest` make none: they are the bus checking itself. A message for this machine alone is
// sessions talking among themselves (see toThisMachineOnly), so it is the faint `local` tick, not `sent`.
func (c *Client) soundSent(m msg.Message) {
	if c.Lane || m.IsTest() || protocol(m) || msg.IsProbe(m.From) {
		return
	}
	if toThisMachineOnly(m) {
		playSound(sound.Local, sound.Options{})
		return
	}
	playSound(sound.Sent, sound.Options{})
}

// toThisMachineOnly reports whether m, which its sender is sending, goes to the sender's own machine and to no
// other: the whole machine ("host"), all of its agents ("host/*"), one tool ("host/claude") or one session
// ("host/claude.a1b2"). Everything that can reach another machine (all, "*/claude", a selector, whose labels
// no sender can tell the reach of) is not, and neither is the person on the machine ("host/human", or what is
// tagged for them): an agent writing to its person is not sessions chattering.
func toThisMachineOnly(m msg.Message) bool {
	host := msg.HostOf(m.To)
	return host != "" && host == msg.HostOf(m.From) && host != "*" && !strings.EqualFold(m.To, "all") &&
		!msg.IsSelector(m.To) && !msg.PersonOnly(m)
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
// taken back and the bus's own protocol are not news, except a claim of a message this machine sent (the
// task was taken: sound_mine.go). They are marked as they are counted, in quiet hours
// too, so one that arrived then does not sound when they end.
func NoteHeard(me string, ms []msg.Message) (fresh []msg.Message) {
	sent := newSentOf(msg.HostOf(me))
	for _, m := range ms {
		if m.From == me || m.Retracted != nil || (protocol(m) && !sent.claimOfMine(m)) || config.Told(heardAs, m.ID) {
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
// end); what none of those fits is `received`, unless it comes back to something this machine sent (a task
// taken, an answer: `claimed` and `answered`, a step of their own in sound_mine.go that only ever replaces
// `received`, so no stronger event is lost to it). A task comes before urgent because every task is urgent unless its sender said otherwise (it is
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

// chatter is what becomes the faint `local` tick when it comes from another session of the same machine: the
// plain message, a claim or an answer to something this machine sent (what comes back to a sender, sound_mine.go:
// felt in full from another machine, faintly from a session of the same one), and the things that happen between
// two agents in the course of their work, which the person learns of from the screen, or from the agents, when it matters:
//   - a task: agents delegating to each other on one laptop is their plumbing, and a task nobody takes still
//     escalates to the person (`escalated`, at its own strength) while one only the person can do is an `approval`;
//   - a done or an end: one agent reporting to another. What is reported to the person is addressed to the
//     person, which is never local (see isChatter), and so keeps `done` and `ended`.
//
// Everything else keeps its own event at its own strength whoever sent it: escalated, stuck, approval and
// urgent are things the person has to act on or has been told to be woken for. This table is the one place that says so.
var chatter = map[sound.Event]bool{sound.Received: true, sound.Task: true, sound.Done: true, sound.Ended: true, sound.Claimed: true, sound.Answered: true}

// isChatter reports whether m, as a session of machine host reads it, is one session of host writing to another:
// the sender is on host, is neither the person nor the mesh nor a probe, and the message is not for the person
// (addressed to <host>/human or tagged as theirs). The reader's own sends never get here (NoteHeard drops them,
// and a node does not deliver a message to its sender).
func isChatter(host string, m msg.Message) bool {
	return host != "" && msg.HostOf(m.From) == host &&
		!msg.IsHuman(m.From) && !msg.IsSystemSender(m.From) && !msg.IsProbe(m.From) && !msg.PersonOnly(m) &&
		m.Verified != msg.VerifiedBad && m.Verified != msg.VerifiedChanged // a message that is not what its From says is no machine's chatter
}

// feel is what m is to the person reading it on machine host.
func feel(host string, m msg.Message, sent *sentOf) feeling {
	f := feeling{event: classify(m), urgent: m.Prio == msg.PrioUrgent}
	if f.event == sound.Received {
		if e := sent.back(m); e != "" {
			f.event = e // nothing stronger fits it, and it comes back to something this machine sent
		}
	}
	// A notice of the mesh itself is no machine's voice, and neither is a message whose signature does not
	// hold (it is not what its From says); an unsigned one from an older client still is.
	if !msg.IsSystemSender(m.From) && m.Verified != msg.VerifiedBad && m.Verified != msg.VerifiedChanged {
		f.from = msg.HostOf(m.From)
	}
	if chatter[f.event] && isChatter(host, m) {
		// Local never gets through quiet hours: a task is urgent by default and agents talk all night.
		f.event, f.urgent = sound.Local, false
	}
	return f
}

// pressing ranks the events by how soon they need the person, for the one tap a read makes. What comes back to
// a sender sits low: a done above an answer (the work is over), an answer above a task taken. Local is the
// least: a read that has mail from another machine in it taps that.
var pressing = map[sound.Event]int{
	sound.Approval: 10, sound.Escalated: 9, sound.Stuck: 8, sound.Urgent: 7, sound.Task: 6, sound.Done: 5,
	sound.Answered: 4, sound.Claimed: 3, sound.Ended: 2, sound.Received: 1, sound.Local: 0,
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
// pressing, in its event's pattern and in the voice of the machine it came from. host is the machine the reader
// is on (the host part of its identity): mail from another session of that machine is `local`, the faint
// tick of agents talking among themselves, in this machine's own voice (see chatter); a claim or an answer to a
// message this machine sent, from another machine, is `claimed` or `answered` (sound_mine.go), in the voice of
// the machine that took it or answered. A session's read does it
// (soundReceived) and so does `aivoicebus listen` for mail it sees first, so the same message is the same tap
// either way. A `fleet update` task that once told the person to install a release is counted by NoteHeard
// but is no tap of its own: it waits for nobody once the machine runs that release. It does nothing for an
// empty fresh, and like every sound it is Play's to silence (the setting, quiet hours, a Focus).
func TapArrivals(host string, fresh []msg.Message) {
	host = strings.ToLower(host)
	sent := newSentOf(host)
	var best feeling
	for _, m := range fresh {
		if msg.UpdateTaskRelease(m) != "" {
			continue
		}
		if protocol(m) && !sent.claimOfMine(m) {
			continue // the bus talking to itself, and a claim of a task that is not this machine's
		}
		if f := feel(host, m, sent); best.event == "" || f.outranks(best) {
			best = f
		}
	}
	if best.event != "" {
		playSound(best.event, sound.Options{Urgent: best.urgent, Machine: best.from})
	}
}

// soundReceived makes one sound for the unread messages ms that session me was just handed and
// this machine has not made a sound for before (NoteHeard), in the voice of the machine it came from
// (TapArrivals), the faint `local` one when it came from another session of the reader's own machine.
func soundReceived(me string, ms []msg.Message) {
	if len(ms) == 0 || msg.IsProbe(me) || !soundsOn() {
		return
	}
	TapArrivals(msg.HostOf(me), NoteHeard(me, ms))
}
