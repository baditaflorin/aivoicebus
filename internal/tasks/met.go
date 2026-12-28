package tasks

import (
	"fmt"
	"io"

	"github.com/baditaflorin/aivoicebus/internal/client"
	"github.com/baditaflorin/aivoicebus/internal/config"
	"github.com/baditaflorin/aivoicebus/internal/msg"
	"github.com/baditaflorin/aivoicebus/internal/outbox"
	"github.com/baditaflorin/aivoicebus/internal/release"
	"github.com/baditaflorin/aivoicebus/internal/wants"
)

// MaxSettles bounds what one reading writes for messages whose condition came true.
const MaxSettles = 10

// AlreadyDone is the note the sender of a message whose condition is met reads after msg.DoneMetTag.
const AlreadyDone = "already done there"

// NodeSettles reports whether a node that says it runs version v applies a settle (msg.FeatureSettle),
// from the release header of an answer just read, so knowing costs no request. A dev build is current.
func NodeSettles(v string) bool {
	return v == "dev" || (release.ValidVersion(v) && !release.Newer(msg.SettleSince, v))
}

// CloseMet writes the settle of each message whose done-when is true on this machine (read by me), and
// tells its sender with one line (msg.MetKind), so no later session is shown the message and its sender
// stops waiting. Against a node that does not apply settles it writes nothing (each reading would tell the
// sender again) and the next one works it out again.
func CloseMet(c *client.Client, me string, met []wants.Met) {
	if c == nil || len(met) == 0 || !NodeSettles(c.Server.Version) {
		return
	}
	human := msg.HumanOf(me)
	for i, w := range met {
		if i == MaxSettles {
			return
		}
		if err := c.Settle(w.Msg.ID, human); err != nil {
			continue
		}
		config.Audit(me, "done-when", fmt.Sprintf("%s %s", w.Msg.ID, w.Cond))
		if msg.IsSystemSender(w.Msg.From) {
			continue
		}
		plan, err := outbox.Prepare(c, outbox.Request{To: w.Msg.From, Re: w.Msg.ID, Thread: w.Msg.Thread, Kind: msg.MetKind(w.Msg), Body: msg.DoneBody(msg.DoneMetTag, AlreadyDone), TargetSaid: true, From: human}, io.Discard)
		if err == nil {
			_, _ = plan.Send(c)
		}
	}
}

// finishes reports whether m, a status update, nevertheless ends a wait for an answer: the one machine
// the message went to already has what it asked for. It reads the thread to see where that went, only
// for such a note, which a release before msg.MetKind writes as a status update.
func finishes(c *client.Client, m msg.Message) bool {
	if m.Kind != msg.KindProgress || !msg.IsMetNote(m) {
		return false
	}
	ms, err := c.Thread(m.Re)
	if err != nil {
		return false
	}
	for _, x := range ms {
		if x.ID == m.Re {
			return msg.OneHost(x.To) && msg.HostOf(x.To) == msg.HostOf(m.From)
		}
	}
	return false
}

// Open is ms (what me just read with c) as a session may be offered it: without the desired-state
// records, which are no mail, and without what is already done on this machine, which is closed here.
// With a nil c nothing is written.
func Open(c *client.Client, me string, ms []msg.Message) []msg.Message {
	left, met := wants.Split(wants.Local(), msg.DropDesired(ms))
	CloseMet(c, me, met)
	return left
}
