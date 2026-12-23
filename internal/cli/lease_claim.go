package cli

import (
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/baditaflorin/aivoicebus/internal/client"
	"github.com/baditaflorin/aivoicebus/internal/msg"
	"github.com/baditaflorin/aivoicebus/internal/outbox"
	"github.com/baditaflorin/aivoicebus/internal/view"
)

// How long a claim waits for the nodes to agree on it. A client writes to two nodes and the others
// pull from them every few seconds, so on a mesh of four a claim needs a pull before most have it.
// Variables, so a test need not wait them out.
var (
	claimPatience = 15 * time.Second // for a majority to have a new claim
	claimAgree    = 6 * time.Second  // for the nodes to agree on whether a key is free: a release is still on its way
	claimPoll     = 300 * time.Millisecond
)

// errNoMajority is that too few of the configured nodes answered to say who holds a key.
var errNoMajority = errors.New("fewer than half of the configured nodes can vouch for the lease") // nextstep: noMajority wraps it and says what to do

// noMajority explains errNoMajority: with a minority of the nodes in reach, another session may hold the
// key on the other side, so nobody gets it here.
func noMajority(got, nodes int) error {
	return fmt.Errorf("%w: %d of %d confirm it, %d are needed so that two sessions cannot both get it: run `aivoicebus doctor` (it says which node fails), and take a node that is gone for good out of AIVOICEBUS_URL", errNoMajority, got, nodes, msg.LeaseMajority(nodes))
}

// keyState is what the nodes say of a key before a claim is written.
type keyState struct {
	holder *msg.Lease  // nil: free
	split  bool        // some nodes say it is held and some that it is not
	latest string      // the id of the holder's latest live claim on it, which its renewal names
	mine   string      // the claim by which most nodes say me holds it, if they do
	line   []msg.Place // who waits for it
	alike  []msg.Lease // held by others under keys that look like this one
}

// warnAlike says that key looks like another spelling of one that somebody holds. It only warns: two
// keys are two leases, and whether they are one thing is for the session to say.
func warnAlike(key string, alike []msg.Lease, s Streams) {
	for i, l := range alike {
		if i == 2 {
			fmt.Fprintf(s.Err, "  and %d more: aivoicebus lease list\n", len(alike)-i)
			return
		}
		fmt.Fprintf(s.Err, "[aivoicebus] warning: %s looks like %s, which %s holds until %s. If it is the same thing, use that key: aivoicebus lease wait %s\n",
			key, l.Key, view.Name(l.By, msg.MaxIdentity), view.When(l.Until, time.Now()), l.Key)
	}
}

// lookAtKey asks the nodes who holds key and who is first in line for it. While they differ, something is
// still replicating (a release, a claim, a place given up), so it asks again for at most agree before it
// takes the key as held, or the line as it was.
func lookAtKey(c *client.Client, me, key string, agree time.Duration) (keyState, error) {
	for end := time.Now().Add(agree); ; time.Sleep(claimPoll) {
		views, err := c.LeaseViews()
		if err != nil {
			return keyState{}, err
		}
		if len(views) < msg.LeaseMajority(len(c.URLs)) {
			return keyState{}, noMajority(len(views), len(c.URLs))
		}
		var st keyState
		held, firsts := 0, map[string]bool{}
		for _, v := range views {
			l, first := msg.Line(v, key), ""
			if len(l) > 0 {
				first = l[0].ID
			}
			if firsts[first] = true; len(l) > len(st.line) {
				st.line = l
			}
			i := slices.IndexFunc(msg.Holders(v), func(h msg.Lease) bool { return h.Key == key })
			if i < 0 {
				continue
			}
			if held++; st.holder == nil {
				h := msg.Holders(v)[i]
				st.holder, st.latest = &h, latestClaim(v, h)
			}
		}
		if st.holder != nil && st.holder.By == me {
			st.mine = winnerOf(views, len(c.URLs), key, me)
		}
		st.split = held > 0 && held < len(views)
		st.alike = msg.AlikeLeases(slices.Concat(views...), key, me)
		if held == len(views) || held == 0 && len(firsts) == 1 || !time.Now().Before(end) {
			return st, nil
		}
	}
}

// winnerOf is the claim by which me holds key, the one that lasts longest when it was renewed: each is
// judged without the others of me, which are no rivals to it. "" when most nodes back none.
func winnerOf(views [][]msg.Lease, nodes int, key, me string) string {
	id, until := "", time.Time{}
	for _, l := range slices.Concat(views...) {
		if l.Key != key || l.By != me || !l.Until.After(until) {
			continue
		}
		alone := make([][]msg.Lease, len(views))
		for i, v := range views {
			alone[i] = slices.DeleteFunc(slices.Clone(v), func(o msg.Lease) bool { return o.Key == key && o.By == me && o.ID != l.ID })
		}
		if msg.JudgeClaim(alone, nodes, key, l.ID, "").Verdict == msg.ClaimWon {
			id, until = l.ID, l.Until
		}
	}
	return id
}

// latestClaim is the id of the newest live claim of h's holder on its key: the provenance of a renewal.
func latestClaim(live []msg.Lease, h msg.Lease) string {
	latest := h
	for _, l := range live {
		if l.Key == h.Key && l.By == h.By && (msg.TakeRef{ID: latest.ID, At: latest.At}).Earlier(msg.TakeRef{ID: l.ID, At: l.At}) {
			latest = l
		}
	}
	return latest.ID
}

// writeClaim writes this session's lease on key. Its Exp is no later than the ttl from before it was
// sent, by this machine's own clock, so a node whose clock runs ahead cannot make this side trust a claim
// longer than the nodes do.
func writeClaim(c *client.Client, me, key, note, ttl, previous string, s Streams) (msg.Message, error) {
	// Old nodes deduplicate identical lease bodies. A bounded provenance note
	// distinguishes replacements without self-replies tripping the pair brake.
	if previous != "" {
		note = msg.RenewalNote(note, previous)
	}
	plan, err := outbox.Prepare(c, outbox.Request{From: me, To: me, Body: msg.LeaseBody(key, note), Kind: msg.KindLease, TTL: ttl}, s.Err)
	if err != nil {
		return msg.Message{}, err
	}
	start := time.Now()
	out, err := plan.Send(c)
	if err != nil {
		return msg.Message{}, err
	}
	if end := start.Add(ttlOf(ttl)); out.Exp != nil && out.Exp.After(end) {
		out.Exp = &end
	}
	return out, nil
}

// judgeClaim asks the nodes once what became of claim id (see msg.JudgeClaim).
func judgeClaim(c *client.Client, key, id, renews string) (msg.ClaimCount, error) {
	views, err := c.LeaseViews()
	if err != nil {
		return msg.ClaimCount{}, err
	}
	n := msg.JudgeClaim(views, len(c.URLs), key, id, renews)
	if n.Verdict == msg.ClaimLost { // as `lease list` shows it: until its last renewal ends
		for _, v := range views {
			for _, h := range msg.Holders(v) {
				if h.Key == key && h.By == n.Rival.By && h.Until.After(n.Rival.Until) {
					n.Rival.Until = h.Until
				}
			}
		}
	}
	return n, nil
}

// sendLease claims key for this session and says whether it holds it: it writes the claim, waits settle
// for one taken elsewhere at the same moment, and then until most nodes back this one. A claim that does
// not win is withdrawn, and the lease that goes before it is returned. The caller has already looked for a
// holder it must not take from. previous is the claim this one follows, for its note, and renews the one
// that holds the key for this session now ("" for either: none).
func sendLease(c *client.Client, me, key, note, ttl, previous, renews string, settle time.Duration, s Streams) (msg.Message, *msg.Lease, error) {
	out, err := writeClaim(c, me, key, note, ttl, previous, s)
	if err != nil {
		return msg.Message{}, nil, err
	}
	withdraw := func() {
		_, _ = leaseClientUntil(c, time.Now().Add(5*time.Second)).Retract(out.ID, me, false, false)
	}
	time.Sleep(settle)
	for end := time.Now().Add(claimPatience); ; time.Sleep(claimPoll) {
		n, err := judgeClaim(c, key, out.ID, renews)
		switch {
		case err != nil:
			// A missing answer is not proof that our acquisition won. Retract only
			// the record this attempt wrote; an unavailable node may leave it until
			// its TTL, which is safer than starting an uncoordinated command.
			withdraw()
			return out, nil, fmt.Errorf("could not settle lease ownership: %w", err)
		case n.Verdict == msg.ClaimLost:
			withdraw()
			return out, &n.Rival, nil
		case n.Verdict == msg.ClaimMissing || out.Exp == nil || !out.Exp.After(time.Now()):
			withdraw()
			return out, nil, fmt.Errorf("could not confirm the lease just written: run `aivoicebus doctor`, then try again")
		case n.Verdict == msg.ClaimWon:
			return out, nil, nil
		case !time.Now().Before(end):
			withdraw()
			return out, nil, noMajority(n.For, len(c.URLs))
		}
	}
}

// lineFirst says why a free key is not for the taking: others wait for it and me is not the first of
// them. "" when nobody waits before me.
func lineFirst(key, me string, line []msg.Place) string {
	if len(line) == 0 || line[0].By == me {
		return ""
	}
	return fmt.Sprintf("%s is free but %s is next in the line of %d for it", key, view.Name(line[0].By, msg.MaxIdentity), len(line))
}
