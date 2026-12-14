package cli

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/baditaflorin/aivoicebus/internal/config"
	"github.com/baditaflorin/aivoicebus/internal/identity"
	"github.com/baditaflorin/aivoicebus/internal/msg"
	"github.com/baditaflorin/aivoicebus/internal/needs"
	"github.com/baditaflorin/aivoicebus/internal/outbox"
	"github.com/baditaflorin/aivoicebus/internal/version"
	"github.com/baditaflorin/aivoicebus/internal/view"
	"github.com/baditaflorin/aivoicebus/internal/wants"
	"github.com/baditaflorin/aivoicebus/viewer"
)

// needsReport is `needs --json`.
type needsReport struct {
	Me       string       `json:"me"`
	Scope    string       `json:"scope"` // "this machine" or "all machines"
	Machines []string     `json:"machines"`
	Count    int          `json:"count"`
	Oldest   int64        `json:"oldest_age_seconds"`
	Items    []needs.Item `json:"items"`
	Older    int          `json:"older_not_shown,omitempty"` // left out by --within
	Not      string       `json:"not_checked,omitempty"`     // why the person's inbox was not looked at
}

// needsCmd is the one place that lists everything waiting for the person, oldest first: each item with
// its age, machine, sender, kind, a safe one-line subject, the thread id and the exact command the
// person types. It only reads, and prints commands, never runs them: answering, approving, denying and
// settling stay typed commands in the person's own terminal, and refuse an agent's session.
func needsCmd(args []string, s Streams) error {
	fs := newFlagSet("needs")
	asJSON := fs.Bool("json", false, "print the list as JSON")
	count := fs.Bool("count", false, "print only how many wait (for a status line or a script)")
	all := fs.Bool("all-machines", false, "every machine's person, not only this one's: reads the whole board with the observer token, as `view` does, so it needs that token")
	within := fs.Duration("within", 0, "only what arrived this recently (90m, 24h); older ones are counted, not listed")
	check := fs.Bool("check", false, fmt.Sprintf("exit %d when something waits (0 when nothing does), for scripts", exitWaiting))
	nodes := fs.String("node", "", "with --all-machines: node URLs, comma-separated (default: AIVOICEBUS_URL)")
	tokenFile := fs.String("observer-token-file", "", "with --all-machines: the mesh's read-only observer token (default ~/.config/aivoicebus/observer-token)")
	allowFull := fs.Bool("allow-full-token", false, "with --all-machines: accept a token that can also send and read inboxes (it only reads with it)")
	if err := parseFlags(fs, args, s); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return outbox.Usagef("usage: needs [--json] [--count] [--within 24h] [--check] [--all-machines]   (what waits for the person, oldest first; read-only)")
	}
	if *within < 0 {
		return outbox.Usagef("--within is a span such as 90m or 24h")
	}
	agent, _ := identity.AgentCaller()
	if *all && agent {
		// the observer token is the person's, and the board it reads holds every machine's mail: the user runs this one
		return errors.New("--all-machines is for the user, in their own terminal, not for an agent's session: it reads every machine's mail with the observer token. Run `aivoicebus needs` for this machine's list")
	}

	me := identity.Me()
	here := msg.HostOf(me)
	now := time.Now()
	o := needs.Options{Now: now, Release: version.Release, Here: here, Agent: agent, Local: wantsMet}
	rep := needsReport{Me: me, Scope: "this machine", Machines: []string{view.Name(here, msg.MaxIdentity)}, Items: []needs.Item{}}

	var items []needs.Item
	if *all {
		rep.Scope = "all machines"
		var err error
		if items, rep.Machines, err = allMachinesNeeds(*nodes, *tokenFile, *allowFull, o, s); err != nil {
			return err
		}
	} else {
		c, err := sessionClient()
		if err != nil {
			return err
		}
		if items, rep.Not, err = needs.ForMachine(c, here, o); err != nil {
			return err
		}
	}
	// What was kept from agents on this machine waits for the person to review; the held list is a
	// local file, so the other machines' are not in it.
	items = needs.Merge(items, heldNeeds(here, o))
	if len(items) > needs.MaxItems {
		items = items[:needs.MaxItems]
	}
	items, rep.Older = needs.Within(items, *within, now)
	rep.Items, rep.Count, rep.Oldest = items, len(items), needs.Oldest(items)
	if rep.Items == nil {
		rep.Items = []needs.Item{}
	}

	switch {
	case *asJSON:
		if *count {
			err := writeJSON(s.Out, map[string]int{"count": rep.Count})
			return waitingExit(err, rep.Count, *check)
		}
		return waitingExit(writeJSON(s.Out, rep), rep.Count, *check)
	case *count:
		fmt.Fprintln(s.Out, rep.Count)
	default:
		renderNeeds(s.Out, rep, agent, *within)
	}
	return waitingExit(nil, rep.Count, *check)
}

// waitingExit is err, or, for `--check` with something waiting, the code that says so.
func waitingExit(err error, n int, check bool) error {
	if err == nil && check && n > 0 {
		return exitError{exitWaiting}
	}
	return err
}

// wantsMet leaves out what this machine's own state already settled: a message whose done-when is
// met here (what status and the hooks do too).
func wantsMet(ms []msg.Message) []msg.Message {
	left, _ := wants.Split(wants.Local(), ms)
	return left
}

// heldNeeds are the messages and shared files kept from agents on this machine that the person has
// not released, as items.
func heldNeeds(host string, o needs.Options) []needs.Item {
	var hs []needs.HeldRecord
	for _, h := range config.ReadHeld() {
		if config.Released(h.ID) {
			continue
		}
		hs = append(hs, needs.HeldRecord{ID: h.ID, Reason: h.Reason, At: h.At, Share: h.Kind == "share", Thread: h.Thread})
	}
	return needs.FromHeld(host, hs, o)
}

// allMachinesNeeds reads the whole board the way `view` does (a private replica through the observer
// token, removed on exit) and lists what waits for every machine's person, by the viewer's own code.
func allMachinesNeeds(nodes, tokenFile string, allowFull bool, o needs.Options, s Streams) ([]needs.Item, []string, error) {
	c, err := observerClient(nodes, tokenFile, allowFull, s)
	if err != nil {
		return nil, nil, err
	}
	tmp, err := os.MkdirTemp("", "aivoicebus-needs-*") // 0700, and it holds every message in clear text
	if err != nil {
		return nil, nil, err
	}
	defer os.RemoveAll(tmp)
	v, err := viewer.Open(viewer.Options{Nodes: c.URLs, Token: c.Token, Dir: filepath.Join(tmp, "replica"), Timeout: 20 * time.Second})
	if err != nil {
		return nil, nil, err
	}
	fmt.Fprintln(s.Err, "reading the board (it can take a while on a big mesh)...")
	if err := v.Pull(); err != nil {
		return nil, nil, fmt.Errorf("reading the board: %v", err)
	}
	n := v.Needs(o)
	return n.Items, n.Machines, nil
}

// renderNeeds prints the list: a head line, then for each item, oldest first, one line of what it is
// and one of what the person types. Everything a peer wrote is already one safe line.
func renderNeeds(w io.Writer, r needsReport, agent bool, within time.Duration) {
	st := view.StyleOf(w)
	scope := r.Scope
	if r.Scope == "this machine" && len(r.Machines) == 1 {
		scope = r.Machines[0]
	}
	if r.Count == 0 {
		fmt.Fprintf(w, "%s nothing waits for the person (%s)\n", st.Heading("aivoicebus needs"), scope)
		if r.Older > 0 {
			fmt.Fprintf(w, "%s\n", st.Dim(fmt.Sprintf("%d older than %s not listed: run it without --within", r.Older, within)))
		}
		if r.Not != "" {
			fmt.Fprintf(w, "%s not checked: %s; `aivoicebus answer` lists the questions\n", st.Warn("?"), r.Not)
		}
		return
	}
	fmt.Fprintf(w, "%s (%s) %s\n", st.Heading("aivoicebus needs"), scope, needs.Summary(r.Items))
	fmt.Fprintln(w, st.UntrustedBanner())
	if agent {
		fmt.Fprintln(w, st.Notice(" These wait for the person, not for you: answering, approving, denying and settling are the user's commands, typed in their own terminal, and they refuse an agent's session. Tell the user once; do not run them."))
	}
	many := len(r.Machines) > 1
	for i, it := range r.Items {
		head := fmt.Sprintf("%2d. %-7s %-9s", i+1, needs.Age(it.AgeSec), it.Kind)
		if it.Kind == needs.KindHeld {
			head += st.Dim(" on " + it.Machine)
		} else {
			head += " " + st.From(it.From)
			if many {
				head += st.Dim(" -> " + it.Machine)
			}
		}
		if it.Prio == msg.PrioUrgent {
			head += " " + st.Urgent("urgent")
		}
		fmt.Fprintln(w, head)
		line := "    " + it.Subject
		if len(it.Choices) > 0 {
			line += "  [" + strings.Join(it.Choices, "/") + "]"
		}
		if it.Held && it.Kind != needs.KindHeld {
			line += "  " + st.Warn("(held from agents)")
		}
		if it.Expires != nil {
			line += "  " + st.Dim("(expires "+view.When(*it.Expires, time.Now())+")")
		}
		fmt.Fprintln(w, line)
		where := ""
		if it.Thread != "" { // what was held back with no message on the board has none
			where = st.Dim("thread " + it.Thread + ": ")
		}
		fmt.Fprintln(w, "    "+where+commandLine(it, st))
	}
	if r.Older > 0 {
		fmt.Fprintf(w, "%s\n", st.Dim(fmt.Sprintf("%d older than %s not listed: run it without --within", r.Older, within)))
	}
	if r.Not != "" {
		fmt.Fprintf(w, "%s not checked: %s\n", st.Warn("?"), r.Not)
	}
}

// commandLine is what the person types for it: each command in turn, with "on MACHINE:" first when
// it is not typed on the machine that ran this.
func commandLine(it needs.Item, st view.Style) string {
	var parts []string
	for _, c := range it.Commands {
		parts = append(parts, st.Cmd(c.Run))
	}
	line := strings.Join(parts, st.Dim("  or  "))
	if !it.Here {
		line = st.Dim("on "+it.Machine+": ") + line
	}
	return line
}
