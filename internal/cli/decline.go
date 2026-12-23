package cli

import (
	"fmt"
	"strings"

	"github.com/baditaflorin/aivoicebus/internal/config"
	"github.com/baditaflorin/aivoicebus/internal/identity"
	"github.com/baditaflorin/aivoicebus/internal/msg"
	"github.com/baditaflorin/aivoicebus/internal/outbox"
	"github.com/baditaflorin/aivoicebus/internal/tasks"
	"github.com/baditaflorin/aivoicebus/internal/view"
)

// declineCmd is `aivoicebus decline TASK_ID ["why"]`: not this session. The nodes offer a task sent to an
// audience to one session at a time (msg/offer.go); a decline passes it to the next one at once instead of
// after msg.OfferWindow, and tells the sender why. It is not the conversation state `declined`, which says
// the work will not be done at all. `decline --session` says it once for every task: this session has a
// job of its own, and the nodes offer it none from then on (msg.OffersNone).
func declineCmd(args []string, s Streams) error {
	fs := newFlagSet("decline")
	session := fs.Bool("session", false, "for every task, not one: this session has a job of its own and is offered no task from now on (one sent to it by name still reaches it)")
	off := fs.Bool("off", false, "with --session: offer it tasks again")
	if err := parseFlags(fs, args, s); err != nil {
		return err
	}
	if *session || *off {
		return declineSession(*session, *off, strings.Join(fs.Args(), " "), s)
	}
	if fs.NArg() < 1 || !reMsgID.MatchString(fs.Arg(0)) {
		return outbox.Usagef(`usage: decline TASK_ID ["why not this session"]   (the next session is offered it at once)   |   decline --session ["why"]   (offer this session none from now on)`)
	}
	id := fs.Arg(0)
	c, err := sessionClient()
	if err != nil {
		return err
	}
	r, err := tasks.Decline(c, identity.Me(), claimer(), id, strings.Join(fs.Args()[1:], " "), s.Err)
	if err != nil {
		return err
	}
	fmt.Fprintf(s.Out, "declined task %s (%s): %s is told, and the next session is offered it\n", id, r.ID, view.Name(r.Task.From, msg.MaxIdentity))
	if h, herr := c.Health(); herr == nil && !h.Has(msg.FeatureOffers) {
		fmt.Fprintf(s.Out, "  the node runs %s, which shows the task to every session anyway (offers came with the release after 0.13.1)\n", view.OneLine(h.Version, 20))
	}
	switch {
	case r.Told:
		fmt.Fprintf(s.Out, "  nobody else is about to take it: the person on %s was told (%s)\n", view.Name(msg.HostOf(msg.EscalationTo(r.Task)), msg.MaxIdentity), r.Escalated)
	case r.Escalated != "":
		fmt.Fprintf(s.Out, "  the person was told already (%s)\n", r.Escalated)
	}
	return nil
}

// declineSession sets or clears the label that keeps offered tasks from this session, declares it to
// the nodes at once, and passes on what it is offered now.
func declineSession(session, off bool, note string, s Streams) error {
	if !session || off && note != "" {
		return outbox.Usagef(`usage: decline --session ["why"]   |   decline --session --off`)
	}
	if note != "" && reMsgID.MatchString(note) {
		return outbox.Usagef("--session is for every task, so it takes no task id: `aivoicebus decline %s` passes on that one only", note)
	}
	me := identity.Me()
	config.SaveNoOffers(me, !off)
	if config.NoOffers(me) == off {
		return fmt.Errorf("%s is set for this session or its config directory is not writable, so nothing changed: unset it, or set it to %s, and try again", config.OffersEnv, map[bool]string{true: "all", false: "none"}[off])
	}
	c, err := sessionClient() // its labels say it from here on
	if err != nil {
		return err
	}
	if off {
		if _, err := c.Inbox(me, false); err != nil {
			return err
		}
		fmt.Fprintln(s.Out, "this session is offered tasks again")
		return nil
	}
	if note == "" {
		note = "this session has a job of its own"
	}
	ds, err := tasks.DeclineHeld(c, me, claimer(), note, s.Err)
	if err != nil {
		return err
	}
	fmt.Fprintln(s.Out, "this session is offered no task from now on; one sent to it by name still reaches it (aivoicebus decline --session --off takes them again)")
	for _, r := range ds {
		fmt.Fprintf(s.Out, "  declined task %s (%s): the next session is offered it\n", r.Task.ID, r.ID)
	}
	if h, herr := c.Health(); herr == nil && !h.Has(msg.FeatureOffersLabel) {
		fmt.Fprintf(s.Out, "  the node runs %s, which does not know this yet: until it is updated, pass on what it still offers with aivoicebus decline ID\n", view.OneLine(h.Version, 20))
	}
	return nil
}
