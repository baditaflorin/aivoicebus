package view

import (
	"fmt"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/baditaflorin/aivoicebus/internal/msg"
)

var rosterNow = time.Date(2026, 12, 22, 15, 0, 0, 0, time.Local)

// busyMesh is a roster of the shape measured on a real client on 2026-12-22: 114 sessions on five
// machines in 24 hours, 30 of them seen in the last 30 minutes, 85 with a title, and a dozen labels
// each (the full `who` of it was 53 000 characters). The names are invented.
func busyMesh() []msg.RosterEntry {
	var out []msg.RosterEntry
	i := 0
	for m, n := range []int{45, 30, 23, 15, 1} {
		for j := range n {
			age := time.Duration(i%4) * time.Minute // seen just now
			if i%4 != 0 {
				age = time.Duration(31+i*12) * time.Minute // and three in four a while ago
			}
			repo := []string{"aivoicebus", "domainscope", "fleet-state", "go-common", "services-registry", "web"}[(i+m)%6]
			e := msg.RosterEntry{Me: fmt.Sprintf("mac1%d-m4-mbp/claude.%04x", m, 0x1a00+j), Seen: rosterNow.Add(-age), Labels: msg.Labels{
				"host": fmt.Sprintf("mac1%d", m), "machine": fmt.Sprintf("mac1%d-m4-mbp", m), "tool": "claude", "chip": "m4", "product": "mbp",
				"model": "claude-opus-5-6", "repo": repo, "origin": "someone/" + repo, "branch": "feature/a-branch-name",
				"has": "release-key+deploy-token+fleet-guard:0.3.15", "ssh": "build+bastion", "caps": "ask+run",
			}}
			if i%4 != 3 {
				e.Title = fmt.Sprintf("Fix the login redirect number %d", i)
			}
			out = append(out, e)
			i++
		}
	}
	return out
}

func rosterOf(es []msg.RosterEntry) Roster {
	return Roster{Sessions: es, Now: rosterNow, Live: 30 * time.Minute}
}

func compactText(r Roster, selector string) string {
	return strings.Join(r.Lines(selector, "in the last 24h", "More: who --full", 0), "\n")
}

// fullText is what `who --full` prints for the same sessions, which is what `who` printed before.
func fullText(es []msg.RosterEntry) string {
	var b strings.Builder
	for _, e := range es {
		fmt.Fprintf(&b, "%s  %s  can: %s\n", Session(e, rosterNow), e.Labels, strings.Join(msg.CapsOf(e.Me, e.Labels), " "))
	}
	return b.String()
}

func TestTheCompactRosterOfABusyMeshIsAFewLines(t *testing.T) {
	es := busyMesh()
	out := compactText(rosterOf(es), "")
	before, after := utf8.RuneCountInString(fullText(es)), utf8.RuneCountInString(out)
	t.Logf("114 sessions on 5 machines: full %d characters, compact %d", before, after)
	if after > RosterBudget {
		t.Errorf("%d characters, the budget is %d:\n%s", after, RosterBudget, out)
	}
	if before < 40000 || after*20 > before {
		t.Errorf("the fixture should show the saving: %d -> %d", before, after)
	}
	lines := strings.Split(out, "\n")
	if len(lines) != 5+2 {
		t.Errorf("one row a machine, a count and how to see more, got %d lines:\n%s", len(lines), out)
	}
	for _, want := range []string{"114 session(s) on 5 machine(s) seen in the last 24h, 29 active", "more active", "repo=", "mac14-m4-mbp 0 active/1: mac14-m4-mbp/claude."} {
		if !strings.Contains(out, want) {
			t.Errorf("lacks %q:\n%s", want, out)
		}
	}
	for _, not := range []string{"chip=", "can:", "origin=", "branch="} {
		if strings.Contains(out, not) {
			t.Errorf("a label that picks no target (%s):\n%s", not, out)
		}
	}
}

// The one to write to comes first: listening before recently seen, the reader last.
func TestARowNamesTheSessionToWriteToFirst(t *testing.T) {
	ago := func(m int) time.Time { return rosterNow.Add(-time.Duration(m) * time.Minute) }
	r := rosterOf([]msg.RosterEntry{
		{Me: "a/claude.self", Seen: ago(0)},
		{Me: "a/claude.new1", Seen: ago(1), Labels: msg.Labels{"repo": "api"}},
		{Me: "a/claude.old1", Seen: ago(200)},
		{Me: "a/claude.wait", Seen: ago(9), Listening: true, Waits: &msg.WaitScope{}},
		{Me: "b/codex.gone", Seen: ago(300), Labels: msg.Labels{"repo": "web"}},
	})
	r.Me = "a/claude.self"
	rows := r.ByMachine(RosterBudget)
	if len(rows) != 2 {
		t.Fatalf("%q", rows)
	}
	want := []string{"a 3 active/4: ", "a/claude.wait (listening)", "a/claude.new1 (seen ", "repo=api", "a/claude.self (seen ", "(you)"}
	at := 0
	for _, w := range want {
		i := strings.Index(rows[0][at:], w)
		if i < 0 {
			t.Fatalf("%q is missing or out of order in %q", w, rows[0])
		}
		at += i
	}
	if strings.Contains(rows[0], "claude.old1") {
		t.Errorf("a session that is not active takes no room beside ones that are: %q", rows[0])
	}
	if !strings.HasPrefix(rows[1], "b 0 active/1: b/codex.gone (seen ") || !strings.Contains(rows[1], "repo=web") {
		t.Errorf("a quiet machine says who was there last: %q", rows[1])
	}
}

// The budget holds whatever peers called themselves and however many machines there are.
func TestTheCompactRosterNeverPassesItsBudget(t *testing.T) {
	long := strings.Repeat("x", 190)
	for name, es := range map[string][]msg.RosterEntry{
		"200 machines": func() (es []msg.RosterEntry) {
			for i := range 200 {
				es = append(es, msg.RosterEntry{Me: fmt.Sprintf("host%03d/claude.a", i), Seen: rosterNow, Title: long, Labels: msg.Labels{"repo": long}})
			}
			return es
		}(),
		"one machine with huge names": {
			{Me: long + "/claude.a", Seen: rosterNow, Title: long, Labels: msg.Labels{"repo": long}},
			{Me: long + "/claude.b", Seen: rosterNow, Title: long, Labels: msg.Labels{"repo": long + "y"}},
		},
		"500 sessions on one machine": func() (es []msg.RosterEntry) {
			for i := range 500 {
				es = append(es, msg.RosterEntry{Me: fmt.Sprintf("host/claude.%d", i), Seen: rosterNow, Title: long, Labels: msg.Labels{"repo": fmt.Sprintf("repo%d", i)}})
			}
			return es
		}(),
	} {
		for _, selector := range []string{"", "@repo=*"} {
			if out := compactText(rosterOf(es), selector); utf8.RuneCountInString(out) > RosterBudget {
				t.Errorf("%s %q: %d characters:\n%s", name, selector, utf8.RuneCountInString(out), out)
			}
		}
	}
	var many []msg.RosterEntry
	for i := range 40 {
		many = append(many, msg.RosterEntry{Me: fmt.Sprintf("host%02d/claude.a", i), Seen: rosterNow.Add(-time.Duration(i) * time.Minute)})
	}
	out := compactText(rosterOf(many), "")
	if !strings.Contains(out, "more machine(s): host") || !strings.HasPrefix(out, "host00 1 active/1: ") {
		t.Errorf("the machines left out are counted and named, the most recent kept:\n%s", out)
	}
}

// A selector's preview is a line a session, and says how many it left out.
func TestTheCompactPreviewCountsWhatItLeavesOut(t *testing.T) {
	lines, left := rosterOf(busyMesh()).BySession(1000)
	if left <= 0 || left+len(lines)-1 != 114 || lines[len(lines)-1] != fmt.Sprintf("+%d more", left) {
		t.Errorf("%d left, %d lines, last %q", left, len(lines), lines[len(lines)-1])
	}
	lines, left = rosterOf(busyMesh()[:3]).BySession(1000)
	if left != 0 || len(lines) != 3 {
		t.Errorf("%d left of %q", left, lines)
	}
}

func TestTheCompactRosterSanitisesEveryPeerString(t *testing.T) {
	bad := "x\x1b[2J\u202e"
	es := []msg.RosterEntry{{Me: bad + "/claude." + bad, Seen: rosterNow, Title: bad, Labels: msg.Labels{"repo": bad, "tool": bad}}}
	for _, selector := range []string{"", "@repo=*"} {
		if out := compactText(rosterOf(es), selector); strings.ContainsAny(out, "\x1b\u202e") {
			t.Errorf("%q", out)
		}
	}
}
