package msg

import (
	"slices"
	"sort"
	"strings"
	"time"
)

// The waiting line of a lease. A place in it is a lease of its own, on the key LineKey(KEY), that the
// waiting command renews while it waits: every node since LeaseSince stores, replicates and expires it
// unchanged, so the line needs no node of a newer release, a waiter that dies loses its place when its
// ticket runs out, and an older client shows it as one more lease. The order is by when each waiter
// joined, which every ticket says in the last lines of its note, with the id of the place: the node's own
// timestamp would not do, as each of the two nodes a ticket is written to stamps it, and two waiters who
// join at once could each be told that the other is first.
//
// The line decides who tries first and nothing else: a waiter whose turn it is takes the lease like
// anyone (JudgeClaim), so a wrong or forged line can cost somebody their turn, never give a key two holders.

// LinePrefix starts the key of a place in a line.
const LinePrefix = "waiting:"

// LineKey is the key the places in the line for key are kept under. It may be too long to be a lease key
// (ValidLeaseKey), and then key can have no line.
func LineKey(key string) string { return LinePrefix + key }

// IsLineKey reports whether key is that of a line rather than of something held.
func IsLineKey(key string) bool { return strings.HasPrefix(key, LinePrefix) }

const (
	placeMark   = "place "
	renewalMark = "renewal of "
	// placeSkew is how far the clock of a waiter's machine may be off a node's for its own word on when it
	// joined to count; beyond it the node's does.
	placeSkew = 2 * time.Second
)

// Place is one waiter in a line.
type Place struct {
	ID      string    `json:"id"`
	By      string    `json:"by"`
	Since   time.Time `json:"since"`
	Until   time.Time `json:"until"` // when the place lapses unless its waiter renews it
	Note    string    `json:"note,omitempty"`
	Tickets []string  `json:"-"` // its live tickets, oldest first
}

// PlaceNote is the note of a ticket for the place id, held since since: the first one, or the one after
// previous.
func PlaceNote(note, id string, since time.Time, previous string) string {
	note = strings.TrimSpace(strings.TrimSpace(note) + "\n" + placeMark + id + " " + since.UTC().Format(time.RFC3339Nano))
	if previous == "" {
		return note
	}
	return RenewalNote(note, previous)
}

// RenewalNote is the note of a lease that replaces previous. Two identical bodies are one message to a node,
// so a renewal has to say something its predecessor did not.
func RenewalNote(note, previous string) string {
	return strings.TrimSpace(strings.TrimSpace(note) + "\n" + renewalMark + previous)
}

// Renews reports whether l says it replaces an earlier lease: only the holder of a key writes that.
func (l Lease) Renews() bool {
	i := strings.LastIndex(l.Note, renewalMark)
	return i >= 0 && (i == 0 || l.Note[i-1] == '\n') && ValidID(l.Note[i+len(renewalMark):])
}

// Line is who waits for key among live leases, first in line first.
func Line(live []Lease, key string) []Place {
	at := map[string]int{}
	var out []Place
	for _, l := range live {
		if l.Key != LineKey(key) {
			continue
		}
		p := placeOf(l)
		i, known := at[p.ID]
		if known && out[i].By != p.By { // a place is its waiter's: another's ticket that names it is a place of its own
			p.ID, p.Since = l.ID, l.At
			i, known = at[p.ID]
		}
		if !known {
			at[p.ID] = len(out)
			out = append(out, p)
			continue
		}
		cur := &out[i]
		cur.Tickets = append(cur.Tickets, l.ID)
		if l.Until.After(cur.Until) {
			cur.Until, cur.Note = l.Until, p.Note
		}
		if p.Since.Before(cur.Since) {
			cur.Since = p.Since
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		return (TakeRef{ID: out[i].ID, At: out[i].Since}).Earlier(TakeRef{ID: out[j].ID, At: out[j].Since})
	})
	return out
}

// placeOf reads one ticket.
func placeOf(l Lease) Place {
	p := Place{ID: l.ID, By: l.By, Since: l.At, Until: l.Until, Tickets: []string{l.ID}}
	lines, renews := strings.Split(l.Note, "\n"), l.Renews()
	if renews {
		lines = lines[:len(lines)-1]
	}
	if n := len(lines); n > 0 {
		if rest, ok := strings.CutPrefix(lines[n-1], placeMark); ok {
			if id, at, _ := strings.Cut(rest, " "); ValidID(id) {
				p.ID, lines = id, lines[:n-1]
				t, err := time.Parse(time.RFC3339Nano, at)
				if off := l.At.Sub(t); err == nil && off >= -placeSkew && (renews || off <= placeSkew) {
					p.Since = t
				}
			}
		}
	}
	p.Note = strings.TrimSpace(strings.Join(lines, "\n"))
	return p
}

// ClaimVerdict is what the nodes say of a claim on a key.
type ClaimVerdict int

const (
	ClaimPending ClaimVerdict = iota // the nodes that answered do not settle it yet
	ClaimWon                         // it holds the key
	ClaimLost                        // another claim does, or goes first
	ClaimMissing                     // every node answered and none has it
)

// ClaimCount is a ClaimVerdict and what it was counted from.
type ClaimCount struct {
	Verdict  ClaimVerdict
	For      int   // nodes on which the claim holds the key
	Answered int   // nodes that answered
	Need     int   // nodes it must hold it on
	Rival    Lease // who holds it instead, when any node names one
}

// LeaseMajority is how many of nodes must agree on who holds a key.
func LeaseMajority(nodes int) int { return nodes/2 + 1 }

// JudgeClaim says whether the claim with this id holds key, from each answering node's list of live
// leases, in the order the node lists them.
//
// Each node backs the live claim that reached it first: every release lists leases in that order, and
// the order never changes, so a node backs one claim until that one is released or expires. A claim
// holds the key when more than half of the configured nodes back it. Two such halves share a node, so
// two claims cannot both have one, whatever the partition; with only a minority of the nodes in reach
// nobody gets the key. (Who is earliest by the nodes' timestamps, the only rule before, does not settle
// it: a claim written to two nodes is stamped by each, so two nodes can name two holders.)
//
// A claim also yields to one that is earlier by those timestamps, which is what an older client goes by,
// and to a renewal, whose holder had the key before the claim it replaced was withdrawn. renews is the id
// of the claim that this one replaces, which must have won ("" for a new claim): a node that still lists
// that one backs its renewal, whatever else came in.
func JudgeClaim(views [][]Lease, nodes int, key, claim, renews string) ClaimCount {
	out := ClaimCount{Answered: len(views), Need: LeaseMajority(nodes)}
	against, present := 0, false
	for _, view := range views {
		var here []Lease
		for _, l := range view {
			if l.Key == key {
				here = append(here, l)
			}
		}
		has := slices.ContainsFunc(here, func(l Lease) bool { return l.ID == claim })
		present = present || has
		rival, lost := rivalOn(here, claim, renews)
		switch {
		case lost:
			if against++; against == 1 || rival.ID < out.Rival.ID {
				out.Rival = rival
			}
		case has:
			out.For++
		}
	}
	switch {
	case against >= out.Need:
		out.Verdict = ClaimLost
	case !present && len(views) >= nodes:
		out.Verdict = ClaimMissing
	case out.For >= out.Need && against == 0:
		out.Verdict = ClaimWon
	case against > 0 && out.For < out.Need && out.Rival.ID < claim && renews == "":
		out.Verdict = ClaimLost // the nodes are split between two new claims: the lower id waits for the other to withdraw
	}
	return out
}

// rivalOn is the claim one node puts before claim, among the live leases it lists on a key.
func rivalOn(here []Lease, claim, renews string) (Lease, bool) {
	if len(here) == 0 || renews != "" && slices.ContainsFunc(here, func(l Lease) bool { return l.ID == renews }) {
		return Lease{}, false
	}
	if here[0].ID != claim {
		return here[0], true
	}
	first := here[0]
	for _, l := range here[1:] {
		if l.Renews() {
			return l, true
		}
		if (TakeRef{ID: l.ID, At: l.At}).Earlier(TakeRef{ID: first.ID, At: first.At}) {
			first = l
		}
	}
	return first, first.ID != claim
}
