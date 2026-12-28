// Package myleases keeps a lease from running out under a session that is still at work. `lease take`
// and `lease wait` note locally what a session holds; whenever that session next shows a sign of life
// (a hook at its start or at a prompt, or an aivoicebus command it runs), Tend looks at the note and
// extends a lease that is past half its time, or says that one ended. Nothing is asked of the nodes
// until a lease is due, and `lease run` needs none of this: it renews its own.
package myleases

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/baditaflorin/aivoicebus/internal/client"
	"github.com/baditaflorin/aivoicebus/internal/config"
	"github.com/baditaflorin/aivoicebus/internal/identity"
	"github.com/baditaflorin/aivoicebus/internal/msg"
	"github.com/baditaflorin/aivoicebus/internal/outbox"
	"github.com/baditaflorin/aivoicebus/internal/view"
)

const (
	// file is the note, in the config directory.
	file = "my-leases.json"
	// stretches is how many times its own ttl a lease is extended to by itself, counted from when it was
	// taken, and longest the most that ever comes to: a session that forgot the lease does not keep it
	// for good.
	stretches = 4
	longest   = 12 * time.Hour
	// forget is how long a note outlives its lease when nobody of its session comes back to hear of it.
	forget = 24 * time.Hour
)

// OffEnv set to "off" stops leases being extended by themselves; a lapse is still said.
const OffEnv = "AIVOICEBUS_LEASE_RENEW"

// held is one lease a session on this machine holds.
type held struct {
	Me    string    `json:"me"`
	Key   string    `json:"key"`
	Note  string    `json:"note,omitempty"`
	TTL   string    `json:"ttl"`
	Since time.Time `json:"since"` // when it was taken, not when it was last extended
	Until time.Time `json:"until"`
	// Repo and Origin are where the session worked when it took the lease (empty outside a repository),
	// so the session that works there next can be told of it (InRepo).
	Repo   string `json:"repo,omitempty"`
	Origin string `json:"origin,omitempty"`
}

func decode(text string) []held {
	var hs []held
	_ = json.Unmarshal([]byte(text), &hs) // a note that cannot be read is no note: the lease still ends by its ttl
	return hs
}

func edit(change func([]held) []held) {
	_ = config.UpdateSmall(file, func(old string) (string, error) {
		hs := change(decode(old))
		hs = slices.DeleteFunc(hs, func(h held) bool { return time.Since(h.Until) > forget })
		if len(hs) == 0 {
			if old == "" {
				return old, nil
			}
			return "[]\n", nil
		}
		b, err := json.Marshal(hs)
		return string(b) + "\n", err
	})
}

func same(me, key string) func(held) bool {
	return func(h held) bool { return h.Me == me && h.Key == key }
}

// Note records that me holds key until until. Taking a lease again keeps the time it was first taken,
// so extending by hand does not start the limit anew unless the lease had ended.
func Note(me, key, note, ttl string, until time.Time) {
	l := identity.Labels("")
	edit(func(hs []held) []held {
		h := held{Me: me, Key: key, Note: note, TTL: ttl, Since: time.Now().UTC(), Until: until.UTC(), Repo: l["repo"], Origin: l["origin"]}
		if i := slices.IndexFunc(hs, same(me, key)); i >= 0 {
			if time.Now().Before(hs[i].Until) {
				h.Since = hs[i].Since
			}
			hs = slices.Delete(hs, i, i+1)
		}
		return append(hs, h)
	})
}

// Held is a lease a session on this machine took and has not released: it may have run out.
type Held struct {
	Me, Key, Note, Origin string
	Until                 time.Time
}

// InRepo is the leases noted in the repository repo and not released, oldest first, at most forget
// past their end.
func InRepo(repo string) []Held {
	dir := config.Dir()
	if dir == "" || repo == "" {
		return nil
	}
	text, err := config.ReadSmall(dir + "/" + file)
	if err != nil {
		return nil
	}
	var out []Held
	for _, h := range decode(text) {
		if h.Repo == repo && time.Since(h.Until) <= forget {
			out = append(out, Held{Me: h.Me, Key: h.Key, Note: h.Note, Origin: h.Origin, Until: h.Until})
		}
	}
	return out
}

// Forget drops the note on key: it was released.
func Forget(me, key string) {
	if path := config.Dir(); path == "" {
		return
	} else if _, err := os.Stat(path + "/" + file); err != nil {
		return
	}
	edit(func(hs []held) []held { return slices.DeleteFunc(hs, same(me, key)) })
}

// Due says what Tend has to look at for me at now: nothing, in all but the rare case, at the price of
// reading one small file.
func Due(me string, now time.Time) bool {
	return len(due(me, now)) > 0
}

func due(me string, now time.Time) []held {
	dir := config.Dir()
	if dir == "" {
		return nil
	}
	text, err := config.ReadSmall(dir + "/" + file)
	if err != nil {
		return nil
	}
	return slices.DeleteFunc(decode(text), func(h held) bool {
		ttl, err := msg.ParseTTL(h.TTL)
		return h.Me != me || err != nil || now.Before(h.Until.Add(-ttl/2))
	})
}

// Tend extends or reports the leases of me that are past half their time, and returns the lines the
// session is to be told. now is when it looks.
func Tend(c *client.Client, me string, now time.Time) []string {
	hs := due(me, now)
	if len(hs) == 0 {
		return nil
	}
	var out []string
	var live []msg.Lease
	asked, answered := false, false
	for _, h := range hs {
		if !now.Before(h.Until) {
			out = append(out, fmt.Sprintf("[aivoicebus] your lease %s ended at %s without being released. Still working on it: aivoicebus lease take %s", h.Key, view.When(h.Until, now), h.Key))
			edit(func(all []held) []held { return slices.DeleteFunc(all, same(me, h.Key)) })
			continue
		}
		if !asked {
			asked = true
			views, err := c.LeaseViews()
			if err == nil && len(views) >= msg.LeaseMajority(len(c.URLs)) {
				live, answered = slices.Concat(views...), true
			}
		}
		if !answered {
			continue // too few nodes to say who holds it: the next sign of life asks again
		}
		if line := tendOne(c, me, h, live, now); line != "" {
			out = append(out, line)
		}
	}
	return out
}

// tendOne is what becomes of a lease that is past half its time and not over.
func tendOne(c *client.Client, me string, h held, live []msg.Lease, now time.Time) string {
	holders := msg.Holders(live)
	i := slices.IndexFunc(holders, func(l msg.Lease) bool { return l.Key == h.Key })
	if i < 0 || holders[i].By != me { // released from another place, or somebody else's by now
		edit(func(all []held) []held { return slices.DeleteFunc(all, same(me, h.Key)) })
		return ""
	}
	ttl, err := msg.ParseTTL(h.TTL)
	if err != nil {
		return ""
	}
	until := view.When(h.Until, now)
	if j := slices.IndexFunc(msg.Line(live, h.Key), func(p msg.Place) bool { return p.By != me }); j >= 0 {
		waiter := msg.Line(live, h.Key)[j].By
		return fmt.Sprintf("[aivoicebus] your lease %s ends at %s and %s waits for it, so it is not extended by itself: aivoicebus lease release %s (or lease take %s to keep it)",
			h.Key, until, view.Name(waiter, msg.MaxIdentity), h.Key, h.Key)
	}
	if strings.EqualFold(os.Getenv(OffEnv), "off") {
		return ""
	}
	if !now.Add(ttl).Before(h.Since.Add(min(stretches*ttl, longest))) {
		return fmt.Sprintf("[aivoicebus] your lease %s ends at %s and is not extended by itself any further. To keep it: aivoicebus lease take %s", h.Key, until, h.Key)
	}
	latest := msg.LatestClaim(live, holders[i])
	plan, err := outbox.Prepare(c, outbox.Request{From: me, To: me, Body: msg.LeaseBody(h.Key, msg.RenewalNote(h.Note, latest)), Kind: msg.KindLease, TTL: h.TTL}, io.Discard)
	if err != nil {
		return ""
	}
	start := time.Now()
	sent, err := plan.Send(c)
	if err != nil || sent.Exp == nil {
		return ""
	}
	end := *sent.Exp
	if latestEnd := start.Add(ttl); end.After(latestEnd) { // a node whose clock runs ahead is not believed further
		end = latestEnd
	}
	edit(func(all []held) []held {
		if k := slices.IndexFunc(all, same(me, h.Key)); k >= 0 {
			all[k].Until = end.UTC()
		}
		return all
	})
	return fmt.Sprintf("[aivoicebus] extended your lease %s until %s, since you are still at work (done with it: aivoicebus lease release %s)", h.Key, view.When(end, now), h.Key)
}
