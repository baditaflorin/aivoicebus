package viewer

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/baditaflorin/aivoicebus/internal/msg"
	"github.com/baditaflorin/aivoicebus/internal/needs"
	"github.com/baditaflorin/aivoicebus/internal/view"
)

// NeedsView is what waits for the people on the mesh, machine by machine, oldest first: the Needs tab
// and `aivoicebus needs --all-machines`. It is built by the same code as `aivoicebus needs`
// (package needs) from what a node would hand each machine's person (the replica's Peek of
// <machine>/human, which applies the nodes' own rules for read, retracted, expired and settled), so
// the two cannot disagree. It names no answer, approval or denial: the commands in it are text for
// the person to type in their own terminal on that machine.
type NeedsView struct {
	Machines []string     `json:"machines"` // the machines looked at
	Count    int          `json:"count"`
	Oldest   int64        `json:"oldest_age_seconds"`
	Summary  string       `json:"summary"`
	Items    []needs.Item `json:"items"`
	Clipped  int          `json:"clipped,omitempty"` // items past needs.MaxItems, not listed
}

// peeker is what the replica says waits for an identity: *store.Store.
type peeker interface{ Peek(me string) []msg.Message }

// maxNeedsMachines bounds how many machines one list looks at: anyone may address a message to as many
// machines as they like.
const maxNeedsMachines = 200

// needsHosts are the machines with a person to look for: every machine the roster has seen, and every
// machine a message for a person is addressed to (a machine that never joined still has mail waiting).
func needsHosts(roster []msg.RosterEntry, ms []msg.Message) []string {
	seen := map[string]bool{}
	add := func(h string) {
		if h != "" && h != "*" && h != "all" && !strings.HasPrefix(h, "@") && msg.ValidIdentity(h+"/human") {
			seen[h] = true
		}
	}
	for _, e := range roster {
		add(msg.HostOf(e.Me))
	}
	for _, m := range ms {
		if msg.PersonOnly(m) {
			add(msg.HostOf(m.To))
		}
	}
	hosts := make([]string, 0, len(seen))
	for h := range seen {
		hosts = append(hosts, h)
	}
	sort.Strings(hosts)
	return hosts
}

// BuildNeeds lists what waits for each machine's person in the replica st. o.Here and o.Local describe the machine that
// asks, if there is one (a viewer has none): its own release and state judge only its own list.
func BuildNeeds(st peeker, roster []msg.RosterEntry, ms []msg.Message, o needs.Options) NeedsView {
	hosts := needsHosts(roster, ms)
	if len(hosts) > maxNeedsMachines {
		hosts = hosts[:maxNeedsMachines]
	}
	out := NeedsView{Machines: []string{}, Items: []needs.Item{}}
	var items []needs.Item
	for _, h := range hosts {
		out.Machines = append(out.Machines, view.Name(h, msg.MaxIdentity))
		items = append(items, needs.FromMessages(h, st.Peek(h+"/human"), o)...)
	}
	needs.Sort(items)
	if len(items) > needs.MaxItems {
		out.Clipped = len(items) - needs.MaxItems
		items = items[:needs.MaxItems]
	}
	out.Items, out.Count, out.Oldest, out.Summary = items, len(items), needs.Oldest(items), needs.Summary(items)
	if out.Items == nil {
		out.Items = []needs.Item{}
	}
	return out
}

// Needs is BuildNeeds over this viewer's replica and roster, with now taken from o.Now.
func (v *Viewer) Needs(o needs.Options) NeedsView {
	roster, _, _, _ := v.snapshot()
	return BuildNeeds(v.st, roster, v.st.Messages(), o)
}

// needsView is what the Needs tab shows, kept while the replica, the roster and the minute stay the
// same (a lifetime ends on the node's clock, so the list is looked at again every minute): the page
// asks every few seconds, and every machine's person is a look at the whole replica. A list kept from
// earlier is aged to now, so what has waited does not read shorter than it has.
func (v *Viewer) needsView(now time.Time) NeedsView {
	roster, rev, _, _ := v.snapshot()
	key := fmt.Sprintf("%d/%d", rev, now.Unix()/60)
	v.mu.Lock()
	if v.needsKey == key {
		n, at := v.needsVal, v.needsAt
		v.mu.Unlock()
		return aged(n, now.Sub(at))
	}
	v.mu.Unlock()
	n := BuildNeeds(v.st, roster, v.st.Messages(), needs.Options{Now: now})
	v.mu.Lock()
	v.needsKey, v.needsVal, v.needsAt = key, n, now
	v.mu.Unlock()
	return n
}

// aged is n as it reads d later: every wait is d longer, and the summary says so.
func aged(n NeedsView, d time.Duration) NeedsView {
	secs := int64(d / time.Second)
	if secs <= 0 || len(n.Items) == 0 {
		return n
	}
	items := make([]needs.Item, len(n.Items)) // the kept list is shared with the next request: not changed in place
	copy(items, n.Items)
	for i := range items {
		items[i].AgeSec += secs
	}
	n.Items, n.Oldest, n.Summary = items, needs.Oldest(items), needs.Summary(items)
	return n
}
