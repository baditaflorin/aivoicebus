package status

import (
	"fmt"
	"io"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/baditaflorin/aivoicebus/internal/msg"
	"github.com/baditaflorin/aivoicebus/internal/needs"
	"github.com/baditaflorin/aivoicebus/internal/release"
	"github.com/baditaflorin/aivoicebus/internal/view"
)

// problems lists what to act on, each with the one command that does it, in screen order.
func problems(r *Report) []Problem {
	ps := []Problem{}
	add := func(section, text, fix string) { ps = append(ps, Problem{section, text, fix}) }
	host := msg.HostOf(r.Me.ID)

	if t := r.Token; t != nil {
		switch t.Kind {
		case "rejected":
			add("token", "the nodes refuse this machine's token: no message reaches it", "aivoicebus doctor")
		case msg.TokenReplication:
			add("token", "this machine holds the nodes' replication token, which can neither send nor read mail", "the operator: deploy/machine-token.sh add "+host+" --apply, then aivoicebus token hand "+host)
		case "shared":
			if t.Deploy == 0 { // on the machine you deploy from the shared token is right
				add("token", "the mesh's shared token: whoever holds it can send as this machine", "the operator: deploy/machine-token.sh add "+host+" --apply (not on the machine you deploy from, which keeps it)")
			}
		}
	}
	if rel := r.Release; rel != nil {
		switch a := rel.Auto; {
		case !rel.Update:
		case a.Failed():
			add("release", fmt.Sprintf("release %s is available (this is %s); auto-update did not install %s: %s", rel.Latest, rel.Here, orDash(a.To), view.OneLine(a.Error, 160)), "the person, in a terminal: aivoicebus update")
		case a == nil || !a.On:
			add("release", fmt.Sprintf("release %s is available (this is %s)", rel.Latest, rel.Here), "the person, in a terminal: aivoicebus update (or once, to have it done by itself: aivoicebus update --auto on)")
		case a.skips(rel.Latest):
			add("release", fmt.Sprintf("release %s is available (this is %s); auto-update leaves it out: it was rolled back here", rel.Latest, rel.Here), "the person, in a terminal, if they want it after all: aivoicebus update")
		}
		if len(rel.Nodes) > 1 {
			add("release", "the nodes run different releases: "+releases(rel.Nodes), "aivoicebus mesh")
		}
	}
	if r.NoNodes {
		add("nodes", "no node is configured, so nothing reaches this machine", "aivoicebus join --url URL")
	}
	if n := r.Nodes; n != nil {
		if len(n.Down) > 0 {
			add("nodes", fmt.Sprintf("%d of %d nodes do not answer: %s", len(n.Down), n.Configured, strings.Join(n.Down, ", ")), "aivoicebus mesh")
		}
		if n.PeersOK < n.Peers {
			add("nodes", fmt.Sprintf("%d of %d links between nodes are down", n.Peers-n.PeersOK, n.Peers), "aivoicebus mesh")
		}
		if time.Duration(n.SpreadMs)*time.Millisecond > maxSkew {
			add("nodes", "a node's clock is "+seconds(n.SpreadMs)+" off the others (message expiry uses node clocks)", "aivoicebus mesh")
		}
		if n.Up > 0 && time.Duration(abs(n.LocalMs))*time.Millisecond > maxSkew {
			add("nodes", "this machine's clock is "+seconds(abs(n.LocalMs))+" off the nodes'", clockFix())
		}
		if n.RetiredKept {
			add("nodes", "this machine still uses "+strings.Join(n.Retired, ", ")+", which the signed node list retired: AIVOICEBUS_URL names no node of the mesh", "aivoicebus join --url URL")
		}
	}
	if in := r.Inbox; in != nil && in.Unread > 0 {
		add("inbox", unreadText(in), "aivoicebus inbox")
	}
	if t := r.Tasks; t != nil && t.Waiting > 0 {
		add("tasks", fmt.Sprintf("%d task(s) wait for this session or machine: %s", t.Waiting, strings.Join(first(t.IDs, 3), " ")), "aivoicebus queue")
	}
	if p := r.Person; p != nil {
		// one line, whatever waits: `needs` lists it, oldest first, each with the command to type
		if text := needs.SummaryOf(p.counts(), p.OldestSec); text != "" {
			add("person", text, "the person, in a terminal: aivoicebus needs")
		}
	}
	if h := r.Held; h != nil && h.Count > 0 {
		add("held", fmt.Sprintf("%d message(s) held back from agents", h.Count), "the person, in a terminal: aivoicebus held")
	}
	if p := r.Pause; p != nil && p.Active {
		fix := "a person on " + msg.HostOf(p.By) + ", in a terminal: aivoicebus resume (or wait until " + view.When(*p.Until, time.Now()) + ")"
		if msg.HostOf(p.By) == host {
			fix = "a person here, in a terminal: aivoicebus resume"
		}
		text := "paused by " + p.By + " until " + view.When(*p.Until, time.Now()) + ": agents take no task"
		if p.Reason != "" {
			text += fmt.Sprintf(" (%q)", p.Reason)
		}
		add("pause", text, fix)
	}
	if w := r.Worker; w != nil && w.Service == "stopped" && !w.Running {
		add("worker", "the worker service is installed but not running", "aivoicebus worker status")
	}
	var lost []string
	for _, s := range r.Unknown {
		if !r.NoNodes || !network[s] {
			lost = append(lost, s)
		}
	}
	if len(lost) > 0 {
		add("unknown", fmt.Sprintf("no answer within %s for: %s", (time.Duration(r.BudgetMs)*time.Millisecond).String(), strings.Join(lost, ", ")), "aivoicebus doctor")
	}
	return ps
}

// network names the parts that need the nodes.
var network = map[string]bool{"token": true, "nodes": true, "inbox": true, "tasks": true, "person": true, "pause": true, "standby": true}

func clockFix() string {
	if runtime.GOOS == "darwin" {
		return "sudo sntp -sS time.apple.com"
	}
	return "sudo timedatectl set-ntp true"
}

func releases(m map[string]int) string {
	var parts []string
	for v, n := range m {
		parts = append(parts, fmt.Sprintf("%s on %d", v, n))
	}
	sort.Strings(parts)
	return strings.Join(parts, ", ")
}

func unreadText(in *Inbox) string {
	return fmt.Sprintf("%d unread: %d urgent, %d ask, %d fyi", in.Unread, in.Urgent, in.Ask, in.FYI)
}

// Render prints the report: one line a part, "!" before one to act on (it ends with the command
// that does it), "?" before one that did not answer in time.
func Render(w io.Writer, r Report) {
	st := view.StyleOf(w)
	fixes := map[string][]Problem{}
	for _, p := range r.Problems {
		fixes[p.Section] = append(fixes[p.Section], p)
	}
	unknown := map[string]bool{}
	for _, s := range r.Unknown {
		unknown[s] = true
	}
	// row is one line: the mark, the part's name padded to a column (padded before it is drawn, so
	// the colour never changes the alignment), then the text.
	row := func(mark, markRole, section, text string) {
		m := mark
		switch markRole {
		case "bad":
			m = st.Bad(mark)
		case "warn":
			m = st.Warn(mark)
		}
		name := fmt.Sprintf("%-8s", section)
		if section != "" {
			name = st.Dim(section) + strings.Repeat(" ", max(0, 8-len(section)))
		}
		fmt.Fprintf(w, "%s %s %s\n", m, name, text)
	}
	// problem is "text -> fix": the fix is what to type.
	problem := func(mark, markRole, section string, p Problem) {
		row(mark, markRole, section, p.Text+" "+st.Dim("->")+" "+st.Commands(p.Fix))
	}
	fmt.Fprintf(w, "%s (%s, %dms)\n", st.Heading("aivoicebus status"), r.Me.ID, r.TookMs)
	for _, s := range Sections {
		ps := fixes[s]
		text := ""
		if !unknown[s] {
			text = line(r, s)
		}
		switch {
		case unknown[s] && r.NoNodes && network[s]:
			row("?", "warn", s, "unknown: no node is configured")
		case unknown[s]:
			row("?", "warn", s, fmt.Sprintf("unknown: no answer within %dms", r.BudgetMs))
		case text == "" && len(ps) > 0: // the part is its problem
			problem("!", "bad", s, ps[0])
			ps = ps[1:]
		default:
			row(" ", "", s, text)
		}
		for _, p := range ps {
			problem("!", "bad", "", p)
		}
	}
	for _, p := range fixes["unknown"] {
		problem("?", "warn", "", p)
	}
}

// line is a part's summary when there is nothing to act on; "" leaves the line to the part's problem.
func line(r Report, section string) string {
	switch section {
	case "me":
		if r.Me.Why == "" {
			return r.Me.ID
		}
		return r.Me.ID + " (" + r.Me.Why + ")"
	case "token":
		switch t := r.Token; t.Kind {
		case "machine":
			return "a machine token, bound to " + t.Host
		case "observer":
			return "the observer token: read-only, this machine cannot send"
		case msg.TokenReplication:
			return "" // listed as a problem
		case "shared":
			if t.Deploy > 0 {
				return fmt.Sprintf("the mesh's shared token: right here, this machine deploys (it keeps machine tokens for %d machine(s))", t.Deploy)
			}
			return ""
		case "rejected":
			return ""
		}
		return "kind unknown (the nodes are too old to say)"
	case "release":
		rel := r.Release
		s := rel.Here + " here"
		if len(rel.Nodes) > 0 {
			s += "; nodes run " + releases(rel.Nodes)
		}
		switch {
		case rel.Update && rel.Auto != nil && rel.Auto.On && !rel.Auto.skips(rel.Latest):
			return s + "; " + rel.Latest + " is available: auto-update installs it at a session start (at most once a day)"
		case rel.Update:
			return s + "; " + rel.Latest + " is available"
		case rel.Latest != "":
			s += "; up to date"
		}
		if a := rel.Auto; a != nil && a.On {
			s += "; auto-update on"
		}
		return s
	case "nodes":
		n := r.Nodes
		if n == nil { // no node configured: the problem says so
			return ""
		}
		s := fmt.Sprintf("%d of %d up", n.Up, n.Configured)
		if n.Up > 0 {
			s += fmt.Sprintf("; peers %d/%d ok; clocks within %s, this machine %s off", n.PeersOK, n.Peers, seconds(n.SpreadMs), seconds(abs(n.LocalMs)))
		}
		if len(n.Retired) > 0 && !n.RetiredKept {
			s += "; not asked, retired by the signed node list: " + strings.Join(n.Retired, ", ")
		}
		return s
	case "inbox":
		if r.Inbox.Unread > 0 {
			return ""
		}
		return "nothing unread"
	case "tasks":
		if r.Tasks.Waiting > 0 {
			return ""
		}
		return "none waiting for this session or machine"
	case "person":
		p := r.Person
		if p.NotChecked != "" {
			return "not checked: " + p.NotChecked + "; the person lists them with `aivoicebus answer`"
		}
		if p.total() > 0 {
			return ""
		}
		return "nothing waits for the person"
	case "held":
		if r.Held.Count == 0 {
			return "nothing held back from agents"
		}
		return ""
	case "pause":
		if r.Pause.Active {
			return ""
		}
		return "none"
	case "worker":
		w := r.Worker
		switch {
		case w.Running && w.Detail != "":
			return "running (" + w.Detail + ")"
		case w.Running:
			return "running"
		case w.Service == "stopped":
			return ""
		}
		return "not running (service " + w.Service + ")"
	case "standby":
		if len(r.Standby.Listening) == 0 {
			return "no session here is waiting for a message"
		}
		return fmt.Sprintf("%d listening here: %s", len(r.Standby.Listening), strings.Join(first(r.Standby.Listening, 3), ", "))
	case "quiet":
		q := r.Quiet
		if q.Window == "off" && q.Until == nil {
			return "off"
		}
		var parts []string
		if q.Window != "off" {
			parts = append(parts, q.Window+" daily")
		}
		if q.Until != nil {
			parts = append(parts, "until "+view.When(*q.Until, time.Now()))
		}
		state := "not active now"
		if q.Active {
			state = "active now: only urgent messages reach sessions"
		}
		return strings.Join(parts, ", ") + ", " + state
	}
	return ""
}

func first(xs []string, n int) []string {
	if len(xs) <= n {
		return xs
	}
	return append(xs[:n:n], fmt.Sprintf("and %d more", len(xs)-n))
}

// skips reports whether auto-update leaves release v out: the person rolled it (or a newer one) back here.
func (a *Auto) skips(v string) bool { return a != nil && a.Skip != "" && !release.Newer(v, a.Skip) }

func orDash(v string) string {
	if v == "" {
		return "-"
	}
	return v
}

// counts is how many of each kind wait for the person.
func (p *Person) counts() map[string]int {
	return map[string]int{needs.KindApproval: len(p.Approvals), needs.KindQuestion: len(p.Questions), needs.KindStuck: len(p.Stuck),
		needs.KindToken: p.tokens, needs.KindTask: len(p.Tasks) - p.tokens, needs.KindEscalated: len(p.Escalated), needs.KindMessage: len(p.Messages),
		needs.KindProposal: len(p.Proposals)}
}

func (p *Person) total() int {
	return len(p.Questions) + len(p.Approvals) + len(p.Stuck) + len(p.Tasks) + len(p.Escalated) + len(p.Messages) + len(p.Proposals)
}
