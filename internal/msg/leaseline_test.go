package msg

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"testing"
	"time"
)

var leaseT0 = time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)

func lease(id, key, by string, at time.Duration, note string) Lease {
	return Lease{Key: key, By: by, ID: id, At: leaseT0.Add(at), Until: leaseT0.Add(at + time.Hour), Note: note}
}

// Two sessions claim one key at the same moment and each node stamps the claims itself, so the nodes
// disagree on who is earliest: by that rule alone each session, asking another node, is the holder.
func TestClaimsStampedApartHaveOneHolder(t *testing.T) {
	const a, b = "aaaaaaaaaa", "bbbbbbbbbb"
	views := [][]Lease{
		{lease(a, "k", "m/a", 200*time.Millisecond, ""), lease(b, "k", "n/b", 250*time.Millisecond, "")},
		{lease(b, "k", "n/b", 100*time.Millisecond, ""), lease(a, "k", "m/a", 300*time.Millisecond, "")},
	}
	if Holders(views[0])[0].By == Holders(views[1])[0].By {
		t.Fatal("the fixture's nodes agree: it shows nothing")
	}
	va, vb := JudgeClaim(views, 2, "k", a, ""), JudgeClaim(views, 2, "k", b, "")
	if va.Verdict == ClaimWon || vb.Verdict == ClaimWon {
		t.Errorf("a split vote was won: %+v %+v", va, vb)
	}
	if va.Verdict != ClaimPending || vb.Verdict != ClaimLost {
		t.Errorf("one of the two must wait for the other to withdraw: %+v %+v", va, vb)
	}
	left := [][]Lease{{views[0][0]}, {views[1][1]}}
	if got := JudgeClaim(left, 2, "k", a, ""); got.Verdict != ClaimWon {
		t.Errorf("after the other withdrew: %+v", got)
	}
}

func TestJudgeClaim(t *testing.T) {
	mine := lease("aaaaaaaaaa", "k", "m/a", time.Second, "")
	other := lease("bbbbbbbbbb", "k", "n/b", 2*time.Second, "")
	older := lease("cccccccccc", "k", "n/c", 0, "")
	renewal := lease("dddddddddd", "k", "n/d", 3*time.Second, RenewalNote("load", "0123456789"))
	for name, tc := range map[string]struct {
		views [][]Lease
		nodes int
		want  ClaimVerdict
	}{
		"alone on the only node":               {[][]Lease{{mine}}, 1, ClaimWon},
		"one of two nodes answers":             {[][]Lease{{mine}}, 2, ClaimPending},
		"two of three nodes back it":           {[][]Lease{{mine}, {mine, other}}, 3, ClaimWon},
		"half of four is not a majority":       {[][]Lease{{mine}, {mine}, {}, {}}, 4, ClaimPending},
		"it reached a majority second":         {[][]Lease{{other, mine}, {other, mine}, {mine}}, 3, ClaimLost},
		"one node backs a claim that yields":   {[][]Lease{{mine}, {mine}, {other, mine}}, 3, ClaimPending},
		"no node has it":                       {[][]Lease{{}, {}}, 2, ClaimMissing},
		"no node that answers has it yet":      {[][]Lease{{}, {}}, 3, ClaimPending},
		"an earlier stamp (an older client)":   {[][]Lease{{mine, older}}, 1, ClaimLost},
		"a renewal of the lease that was held": {[][]Lease{{mine, renewal}}, 1, ClaimLost},
		"a place in the line is no claim":      {[][]Lease{{lease("eeeeeeeeee", LineKey("k"), "n/e", 0, ""), mine}}, 1, ClaimWon},
	} {
		if got := JudgeClaim(tc.views, tc.nodes, "k", mine.ID, ""); got.Verdict != tc.want {
			t.Errorf("%s: %+v, want verdict %d", name, got, tc.want)
		}
	}
	// a renewal of my own claim, while that one stands and after it is gone
	next := lease("ffffffffff", "k", "m/a", time.Minute, RenewalNote("", mine.ID))
	if got := JudgeClaim([][]Lease{{mine, next}}, 1, "k", next.ID, mine.ID); got.Verdict != ClaimWon {
		t.Errorf("my renewal: %+v", got)
	}
	if got := JudgeClaim([][]Lease{{older, other, mine, next}}, 1, "k", next.ID, mine.ID); got.Verdict != ClaimWon {
		t.Errorf("my renewal on a node that also lists claims about to be withdrawn: %+v", got)
	}
	if got := JudgeClaim([][]Lease{{other, next}}, 1, "k", next.ID, mine.ID); got.Verdict != ClaimLost {
		t.Errorf("my renewal after my lease ran out and another took the key: %+v", got)
	}
}

// Nodes that take in claims, releases and renewals in any order and with any delay, claimants that see
// any majority of them at any moment, and clocks that stamp up to two seconds apart: however it falls,
// no two claimants ever hold the key together. (With who is earliest as the rule this fails at once.)
func TestNoScheduleGivesAKeyTwoHolders(t *testing.T) {
	type op struct { // what a node has yet to take in
		add *Lease
		del string
	}
	won := 0
	for seed := range uint64(6000) {
		r := rand.New(rand.NewPCG(seed, 1))
		n := 2 + r.IntN(4) // nodes
		views, queue, skew := make([][]Lease, n), make([][]op, n), make([]time.Duration, n)
		for i := range skew {
			skew[i] = time.Duration(r.IntN(2000)) * time.Millisecond
		}
		now, ids := time.Duration(0), 0
		type actor struct {
			claim, old string // the claim it is waiting on or holds, and the one that renews
			holds      bool
		}
		actors := make([]actor, 2+r.IntN(3))
		apply := func(i int) {
			o := queue[i][0]
			queue[i] = queue[i][1:]
			if o.add != nil {
				views[i] = append(views[i], *o.add)
				return
			}
			views[i] = slices.DeleteFunc(views[i], func(l Lease) bool { return l.ID == o.del })
		}
		spread := func(o func(i int) op) { // written to two nodes at once, on its way to the rest
			for k, i := range r.Perm(n) {
				if queue[i] = append(queue[i], o(i)); k < 2 {
					for len(queue[i]) > 0 {
						apply(i)
					}
				}
			}
		}
		write := func(a int, note string) string {
			ids++
			id := fmt.Sprintf("%010x", r.Uint64()&0xffffffff<<8|uint64(ids))
			spread(func(i int) op {
				l := lease(id, "k", fmt.Sprintf("m/%d", a), now+skew[i], note)
				return op{add: &l}
			})
			return id
		}
		drop := func(id string) { spread(func(int) op { return op{del: id} }) }
		look := func() [][]Lease {
			var out [][]Lease
			for _, i := range r.Perm(n)[:1+r.IntN(n)] {
				out = append(out, slices.Clone(views[i]))
			}
			return out
		}
		for range 120 {
			now += time.Duration(r.IntN(300)) * time.Millisecond
			if i := r.IntN(n); len(queue[i]) > 0 {
				apply(i)
			}
			i := r.IntN(len(actors))
			a := &actors[i]
			switch {
			case a.claim == "":
				a.claim = write(i, "")
			case !a.holds, a.old != "":
				old := a.old
				switch v := JudgeClaim(look(), n, "k", a.claim, old); {
				case v.Verdict == ClaimWon && old != "":
					drop(old)
					a.old = ""
				case v.Verdict == ClaimWon:
					a.holds = true
					won++
				case v.Verdict == ClaimLost && old == "":
					drop(a.claim)
					*a = actor{}
				case v.Verdict == ClaimLost:
					t.Fatalf("seed %d: a holder lost its key to %s while renewing", seed, v.Rival.By)
				}
			case r.IntN(3) == 0:
				a.old, a.claim = a.claim, write(i, RenewalNote("", a.claim))
			case r.IntN(3) == 0:
				drop(a.claim)
				*a = actor{}
			}
			holding := 0
			for _, a := range actors {
				if a.holds {
					holding++
				}
			}
			if holding > 1 {
				t.Fatalf("seed %d: %d claimants hold one key on %d nodes", seed, holding, n)
			}
		}
	}
	if won < 1000 {
		t.Fatalf("only %d claims were won: the schedules test nothing", won)
	}
}

func TestLineKeepsThePlaceThroughRenewals(t *testing.T) {
	first := lease("aaaaaaaaaa", LineKey("k"), "m/a", 0, "ship 1.2")
	second := lease("bbbbbbbbbb", LineKey("k"), "n/b", time.Minute, "")
	renewed := lease("cccccccccc", LineKey("k"), "m/a", 5*time.Minute, PlaceNote("ship 1.2", first.ID, first.At, first.ID))
	for name, live := range map[string][]Lease{"both tickets": {first, second, renewed}, "the first ran out": {second, renewed}} {
		line := Line(append(live, lease("dddddddddd", LineKey("other"), "o/o", 0, "")), "k")
		if len(line) != 2 || line[0].By != "m/a" || line[1].By != "n/b" || line[0].Note != "ship 1.2" ||
			!line[0].Since.Equal(first.At) || !line[0].Until.Equal(renewed.Until) || line[0].ID != first.ID {
			t.Errorf("%s: %+v", name, line)
		}
	}
	if hs := Holders([]Lease{first, second}); len(hs) != 0 {
		t.Errorf("a place in a line is listed as a held key: %+v", hs)
	}
	// a ticket cannot take over someone else's place, or one from the future
	stolen := lease("eeeeeeeeee", LineKey("k"), "x/x", 2*time.Minute, PlaceNote("", first.ID, first.At, first.ID))
	early := lease("ffffffffff", LineKey("k"), "y/y", 3*time.Minute, PlaceNote("", "0123456789", leaseT0.Add(time.Hour), first.ID))
	line := Line([]Lease{first, second, stolen, early}, "k")
	if len(line) != 4 || line[0].By != "m/a" || line[2].By != "x/x" || line[3].By != "y/y" {
		t.Errorf("forged places: %+v", line)
	}
}

// Two waiters who join in the same moment are stamped by each node as its clock and the network have it.
// Both nodes must still give one order, or each waiter believes the other is first.
func TestLineIsTheSameOnEveryNode(t *testing.T) {
	const a, b = "aaaaaaaaaa", "bbbbbbbbbb"
	noteA, noteB := PlaceNote("", "0000000001", leaseT0, ""), PlaceNote("x", "0000000002", leaseT0.Add(time.Millisecond), "")
	n1 := []Lease{lease(a, LineKey("k"), "m/a", 10*time.Millisecond, noteA), lease(b, LineKey("k"), "n/b", 12*time.Millisecond, noteB)}
	n2 := []Lease{lease(b, LineKey("k"), "n/b", 3*time.Millisecond, noteB), lease(a, LineKey("k"), "m/a", 40*time.Millisecond, noteA)}
	for i, live := range [][]Lease{n1, n2} {
		if l := Line(live, "k"); len(l) != 2 || l[0].By != "m/a" || l[1].Note != "x" {
			t.Errorf("node %d: %+v", i+1, l)
		}
	}
	// a machine whose clock is an hour slow does not get to the front by it
	slow := lease("cccccccccc", LineKey("k"), "o/c", time.Second, PlaceNote("", "0000000003", leaseT0.Add(-time.Hour), ""))
	if l := Line(append(n1, slow), "k"); len(l) != 3 || l[2].By != "o/c" {
		t.Errorf("a slow clock: %+v", l)
	}
}
