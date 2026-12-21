package view

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/baditaflorin/aivoicebus/internal/msg"
)

// The compact roster: what `who` and the MCP who tool print unless more is asked for. A mesh with a
// hundred live sessions is 50 000 characters when every session gets a line with every label, and an
// agent pays for each of them in its context to learn one address. So the default is one row per
// machine that names the sessions to write to, under a budget, and the rest is one command away.

const (
	// RosterBudget is the most characters the compact roster prints, header and footer included.
	RosterBudget = 1900

	rosterNamed = 3   // sessions a machine's row names at most
	rosterTitle = 24  // runes of a title in the compact roster
	rosterRepo  = 32  // runes of a repository name
	rosterRepos = 3   // other repositories a row lists
	rosterRest  = 200 // runes of the line that stands for the machines left out
)

// Roster is what the compact roster is drawn from: sessions already narrowed to the window (and
// the selector) that was asked for.
type Roster struct {
	Sessions []msg.RosterEntry
	Now      time.Time
	Live     time.Duration // seen this recently counts as active; a session in a wait always does
	Me       string        // the reader, named after the others of its machine and marked
	Style    Style
}

// Lines is the whole compact roster: its rows (one a machine; one a session for a selector's
// preview), a count, and more, the caller's line on how to see the rest. selector is "" without one,
// window says which sessions these are ("in the last 24h"), and reserve is what the caller prints
// besides. Nothing is returned for no sessions.
func (r Roster) Lines(selector, window, more string, reserve int) []string {
	if len(r.Sessions) == 0 {
		return nil
	}
	live := fmt.Sprintf("%dm", int(r.Live/time.Minute))
	count := fmt.Sprintf("%d session(s) on %d machine(s) seen %s, %d active (in a wait, or seen in the last %s).",
		len(r.Sessions), r.Machines(), window, r.ActiveCount(), live)
	if selector != "" {
		count = fmt.Sprintf("%d session(s) seen %s match %s, %d active.", len(r.Sessions), window, selector, r.ActiveCount())
	}
	foot := []string{r.Style.Dim(count), r.Style.Dim(more)}
	budget := RosterBudget - reserve - runesOf([]string{count, more})
	if selector == "" {
		return append(r.ByMachine(budget), foot...)
	}
	rows, _ := r.BySession(budget)
	return append(rows, foot...)
}

// Active reports whether e is one to write to now: in a wait, or seen within Live.
func (r Roster) Active(e msg.RosterEntry) bool {
	return e.Listening || e.Waits != nil || r.Now.Sub(e.Seen) <= r.Live
}

// ActiveCount is how many of the sessions are.
func (r Roster) ActiveCount() (n int) {
	for _, e := range r.Sessions {
		if r.Active(e) {
			n++
		}
	}
	return n
}

// Machines is how many machines the sessions are on.
func (r Roster) Machines() int { return len(r.byMachine()) }

// order puts the sessions to write to first: listening, then the most recently seen, the reader last.
func (r Roster) order(a, b msg.RosterEntry) int {
	rank := func(e msg.RosterEntry) int {
		switch {
		case e.Me == r.Me:
			return 2
		case e.Listening:
			return 0
		}
		return 1
	}
	if c := cmp.Compare(rank(a), rank(b)); c != 0 {
		return c
	}
	if c := b.Seen.Compare(a.Seen); c != 0 {
		return c
	}
	return cmp.Compare(a.Me, b.Me)
}

// byMachine is the sessions grouped by machine, each group and then the groups in order: a machine
// with somebody listening first, then the most recently heard.
func (r Roster) byMachine() [][]msg.RosterEntry {
	at := map[string]int{}
	var out [][]msg.RosterEntry
	for _, e := range r.Sessions {
		h := msg.HostOf(e.Me)
		i, ok := at[h]
		if !ok {
			i = len(out)
			at[h] = i
			out = append(out, nil)
		}
		out[i] = append(out[i], e)
	}
	listening := func(es []msg.RosterEntry) bool {
		return slices.ContainsFunc(es, func(e msg.RosterEntry) bool { return e.Listening })
	}
	newest := func(es []msg.RosterEntry) (t time.Time) {
		for _, e := range es {
			if e.Seen.After(t) {
				t = e.Seen
			}
		}
		return t
	}
	for _, es := range out {
		slices.SortFunc(es, r.order)
	}
	slices.SortFunc(out, func(a, b []msg.RosterEntry) int {
		if la, lb := listening(a), listening(b); la != lb {
			if la {
				return -1
			}
			return 1
		}
		if c := newest(b).Compare(newest(a)); c != 0 {
			return c
		}
		return cmp.Compare(msg.HostOf(a[0].Me), msg.HostOf(b[0].Me))
	})
	return out
}

// entry is one session in the compact roster: Session with a short title, and its repository.
func (r Roster) entry(e msg.RosterEntry, st Style, title bool) string {
	if title {
		e.Title = OneLine(msg.CleanTitle(e.Title), rosterTitle)
	} else {
		e.Title = ""
	}
	s := SessionIn(e, r.Now, st)
	if repo := e.Labels["repo"]; repo != "" {
		s += " " + st.Dim("repo="+Name(repo, rosterRepo))
	}
	if e.Me == r.Me {
		s += st.Dim(" (you)")
	}
	return s
}

// row is one machine's line, naming at most named sessions.
func (r Roster) row(es []msg.RosterEntry, named int, title bool, st Style) string {
	var active []msg.RosterEntry
	for _, e := range es {
		if r.Active(e) {
			active = append(active, e)
		}
	}
	list := active[:min(named, len(active))]
	if len(active) == 0 { // nobody to write to now: say who was there last
		list = es[:1]
	}
	parts := make([]string, 0, len(list)+1)
	shown := map[string]bool{}
	for _, e := range list {
		parts = append(parts, r.entry(e, st, title))
		shown[e.Labels["repo"]] = true
	}
	if more := len(active) - len(list); more > 0 {
		var repos []string
		for _, e := range active[len(list):] {
			if repo := e.Labels["repo"]; repo != "" && !shown[repo] && len(repos) < rosterRepos {
				shown[repo] = true
				repos = append(repos, Name(repo, rosterRepo))
			}
		}
		s := fmt.Sprintf("+%d more active", more)
		if len(repos) > 0 {
			s += " (also repo=" + strings.Join(repos, ", ") + ")"
		}
		parts = append(parts, st.Dim(s))
	}
	return fmt.Sprintf("%s %d active/%d: %s", st.paint(RoleHeading, Name(msg.HostOf(es[0].Me), msg.MaxLabelValue)),
		len(active), len(es), strings.Join(parts, " | "))
}

func runesOf(lines []string) (n int) {
	for _, l := range lines {
		n += utf8.RuneCountInString(l) + 1
	}
	return n
}

// ByMachine is one line per machine, at most budget characters in all: rows name fewer sessions,
// then drop titles, before any machine is left out, and the machines left out are counted and named.
func (r Roster) ByMachine(budget int) []string {
	groups := r.byMachine()
	draw := func(named int, title bool, st Style) []string {
		out := make([]string, len(groups))
		for i, es := range groups {
			out[i] = r.row(es, named, title, st)
		}
		return out
	}
	for named := rosterNamed; named >= 1; named-- {
		if runesOf(draw(named, true, Style{})) <= budget {
			return draw(named, true, r.Style)
		}
	}
	names := make([]string, len(groups))
	for i, es := range groups {
		names[i] = Name(msg.HostOf(es[0].Me), msg.MaxLabelValue)
	}
	lines, _ := fit(draw(1, false, Style{}), draw(1, false, r.Style), budget, func(from int) string {
		return OneLine(fmt.Sprintf("+%d more machine(s): %s", len(groups)-from, strings.Join(names[from:], ", ")), rosterRest)
	})
	return lines
}

// BySession is one line per session, the ones to write to first, at most budget characters in all:
// what a selector's preview shows. left says how many did not fit.
func (r Roster) BySession(budget int) (lines []string, left int) {
	es := slices.Clone(r.Sessions)
	slices.SortFunc(es, r.order)
	plain, styled := make([]string, len(es)), make([]string, len(es))
	for i, e := range es {
		plain[i], styled[i] = r.entry(e, Style{}, true), r.entry(e, r.Style, true)
	}
	lines, kept := fit(plain, styled, budget, func(from int) string { return fmt.Sprintf("+%d more", len(es)-from) })
	return lines, len(es) - kept
}

// fit is the styled lines whose plain text is within budget. When they do not all fit, the first
// kept of them are followed by rest(kept), which stands for the others.
func fit(plain, styled []string, budget int, rest func(from int) string) (lines []string, kept int) {
	if runesOf(plain) <= budget {
		return styled, len(styled)
	}
	n := len(plain) - 1
	for n > 0 && runesOf(plain[:n])+utf8.RuneCountInString(rest(n))+1 > budget {
		n--
	}
	return append(slices.Clip(styled[:n]), rest(n)), n
}
