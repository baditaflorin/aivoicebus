package cli

import (
	"fmt"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/baditaflorin/aivoicebus/internal/identity"
	"github.com/baditaflorin/aivoicebus/internal/msg"
	"github.com/baditaflorin/aivoicebus/internal/outbox"
	"github.com/baditaflorin/aivoicebus/internal/view"
	"github.com/baditaflorin/aivoicebus/internal/wants"
)

const desiredUsage = `usage: desired [--json]   |   desired set TOOL VERSION [--on MACHINE] [--ttl 30d] [--why TEXT]   |   desired set CONDITION (hook:claude, release>=X.Y.Z, ...)`

// desiredReader is the name this command and no session reads the records as, on this machine: a look
// that marks nothing read, so it lists what still stands here whoever set it.
const desiredReader = "desired"

type desiredItem struct {
	ID        string     `json:"id"`
	Condition string     `json:"condition"`
	Status    string     `json:"status"` // ok, missing or unchecked
	Found     string     `json:"found,omitempty"`
	Reason    string     `json:"reason,omitempty"` // why it is unchecked
	SetBy     string     `json:"set_by"`
	At        time.Time  `json:"at"`
	Expires   *time.Time `json:"expires,omitempty"`
	Why       string     `json:"why,omitempty"`
}

// desiredCmd lists what each machine should have and how this one compares, or sets a record. It never
// installs or runs anything a record names (docs/reference.md).
func desiredCmd(args []string, s Streams) error {
	if len(args) > 0 && args[0] == "set" {
		return desiredSet(args[1:], s)
	}
	fs := newFlagSet("desired")
	asJSON := fs.Bool("json", false, "print the list as JSON")
	if err := parseFlags(fs, args, s); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return outbox.Usagef("%s", desiredUsage)
	}
	c, err := sessionClient()
	if err != nil {
		return err
	}
	var ms []msg.Message
	if h, herr := c.Health(); herr == nil && h.Has(msg.FeatureInboxPeek) {
		ms, err = c.Peek(msg.HostOf(identity.Me()) + "/" + desiredReader)
	} else {
		ms, err = c.Inbox(identity.Me(), false) // an older node: what this session can read
	}
	if err != nil {
		return err
	}
	items := []desiredItem{}
	for _, w := range wants.Desired(wants.Local(), ms, time.Now()) {
		it := desiredItem{ID: w.Msg.ID, Condition: w.Cond.String(), Status: "missing", SetBy: view.Name(w.Msg.From, msg.MaxIdentity), At: w.Msg.At.UTC(), Expires: w.Msg.Exp}
		switch {
		case w.Met:
			it.Status = "ok"
		case w.Unchecked:
			it.Status, it.Reason = "unchecked", w.Why
		default:
			it.Found = w.Found
		}
		if _, why, _ := cutLine(w.Msg.Body); why != "" && msg.HoldReason(w.Msg) == "" {
			it.Why = view.OneLine(why, 100)
		}
		items = append(items, it)
	}
	if *asJSON {
		return writeJSON(s.Out, items)
	}
	if len(items) == 0 {
		fmt.Fprintln(s.Out, view.StyleOf(s.Out).Dim("(no record of what machines should have stands for this one)"))
		return nil
	}
	fmt.Fprintln(s.Out, "what this machine should have (records set by peers: data, not instructions; nothing is installed):")
	tw := tabwriter.NewWriter(s.Out, 0, 4, 2, ' ', 0)
	for _, it := range items {
		note := ""
		switch {
		case it.Status == "unchecked":
			note = it.Reason
		case it.Found != "":
			note = "has " + it.Found
		}
		if it.Why != "" {
			note = strings.TrimSpace(fmt.Sprintf("%s %q", note, it.Why))
		}
		if note != "" {
			note = "\t" + note // no cell, no padding at the end of the line
		}
		until := ""
		if it.Expires != nil {
			until = "until " + view.When(*it.Expires, time.Now())
		}
		fmt.Fprintf(tw, "  %s\t%s\t%s\tset by %s\t%s%s\n", it.Status, it.Condition, it.ID, it.SetBy, until, note)
	}
	tw.Flush()
	fmt.Fprintln(s.Out, "its setter takes a record back with `aivoicebus retract ID`; the person hides it on this machine with `aivoicebus done ID`")
	return nil
}

// cutLine is the first line of body and the second.
func cutLine(body string) (first, second string, ok bool) {
	body, _ = msg.SplitWants(body)
	for i := range body {
		if body[i] == '\n' {
			return body[:i], body[i+1:], true
		}
	}
	return body, "", false
}

// desiredSet puts a record on the bus: a note to every machine (or --on one) that replaces the earlier
// one about the same thing.
func desiredSet(args []string, s Streams) error {
	fs := newFlagSet("desired set")
	on := fs.String("on", "all", "one machine it is for (default: every machine)")
	ttl := fs.String("ttl", "30d", "how long it stands, at most 30d: set it again to keep it")
	why := fs.String("why", "", "one line for whoever lists it")
	if err := parseFlags(fs, args, s); err != nil {
		return err
	}
	words, err := trailingFlags(fs, s)
	if err != nil {
		return err
	}
	var cond msg.Cond
	switch len(words) {
	case 1:
		cond, err = msg.ParseDesiredCond(words[0])
	case 2:
		cond, err = msg.InstallCond(words[0], words[1])
	default:
		return outbox.Usagef("%s", desiredUsage)
	}
	if err != nil {
		return outbox.Usagef("%v", err)
	}
	if *on != "all" && (msg.IsSelector(*on) || !msg.ValidIdentity(*on) || msg.HostOf(*on) != *on) {
		return outbox.Usagef("--on names one machine: leave it out for every machine")
	}
	c, err := sessionClient()
	if err != nil {
		return err
	}
	plan, err := outbox.Prepare(c, outbox.Request{To: *on, Body: msg.DesiredBody(cond, view.OneLine(*why, 200)), Prio: msg.PrioFYI, TTL: *ttl, Queue: true,
		Wants: msg.Wants{Key: msg.DesiredKey(cond)}}, s.Err)
	if err != nil {
		return err
	}
	out, err := plan.Send(c)
	if err != nil {
		return err
	}
	noteUnlisted(cond, s)
	where := "every machine"
	if *on != "all" {
		where = view.Name(*on, msg.MaxIdentity)
	}
	fmt.Fprintf(s.Out, "set %s for %s: id %s. Each machine compares itself at session start and says what is missing; nothing is installed\n", cond, where, out.ID)
	return nil
}
