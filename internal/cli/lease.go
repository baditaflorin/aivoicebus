package cli

import (
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/baditaflorin/aivoicebus/internal/client"
	"github.com/baditaflorin/aivoicebus/internal/identity"
	"github.com/baditaflorin/aivoicebus/internal/msg"
	"github.com/baditaflorin/aivoicebus/internal/myleases"
	"github.com/baditaflorin/aivoicebus/internal/outbox"
	"github.com/baditaflorin/aivoicebus/internal/sshkeys"
	"github.com/baditaflorin/aivoicebus/internal/view"
)

// leaseCmd: `aivoicebus lease take KEY`, `lease wait KEY`, `lease release KEY`, `lease list`,
// `lease run KEY -- CMD`. A lease tells the other agents this session is working on something (a file, a branch, a deploy)
// until a time.
func leaseCmd(args []string, s Streams) error {
	usage := outbox.Usagef("usage: lease take KEY [--ttl 30m] [--note TEXT]   |   lease wait KEY [--for 4h] [--ttl 30m] [--note TEXT]   |   lease release KEY   |   lease list [--json] [GLOB...]   |   lease run KEY [--wait] [--ttl 30m] [--note TEXT] [--override-hold WHY] -- CMD [ARGS...]   (KEY: e.g. hub:server.go, repo/branch, deploy:prod; GLOB: * any run, ? one character, e.g. 'load:prod/*')")
	if len(args) == 0 {
		return usage
	}
	if isHelp(args[0]) { // asked for, not mistyped: the answer and exit 0, with or without a node
		leaseHelp(s.Out)
		return nil
	}
	asked := args[0]
	switch asked { // what agents try first
	case "ls", "status", "show":
		args = append([]string{"list"}, args[1:]...)
	}
	c, err := client.FromEnv()
	if err != nil && args[0] != "run" { // run says what it does about no node (refuse, or --override-hold)
		return err
	}
	me := identity.Me()
	switch args[0] {
	case "list":
		fs := newFlagSet("lease list")
		asJSON := fs.Bool("json", false, "print the holders as JSON")
		var globs []string // flags may follow a glob too
		for rest := args[1:]; ; {
			if err := parseFlags(fs, rest, s); err != nil {
				return err
			}
			if fs.NArg() == 0 {
				break
			}
			globs = append(globs, fs.Arg(0))
			rest = fs.Args()[1:]
		}
		live, err := c.Leases()
		if err != nil {
			return err
		}
		hs := withoutOwnerRecords(matchingHolders(msg.Holders(live), globs), globs)
		if *asJSON {
			out := make([]heldLease, 0, len(hs))
			for _, h := range hs {
				out = append(out, heldLease{h, msg.Line(live, h.Key)})
			}
			return writeJSON(s.Out, out)
		}
		free := freeLines(live, hs, globs)
		if len(hs)+len(free) == 0 && len(globs) > 0 && (asked == "status" || asked == "show") && !slices.ContainsFunc(globs, func(g string) bool { return strings.ContainsAny(g, "*?") }) {
			for _, key := range globs {
				fmt.Fprintf(s.Out, "%s is free\n", view.OneLine(key, 120))
			}
			return nil
		}
		if len(hs)+len(free) == 0 && len(globs) > 0 {
			fmt.Fprintf(s.Out, "(no leases held that match %s)\n", strings.Join(globs, " "))
			return nil
		}
		if len(hs)+len(free) == 0 {
			fmt.Fprintln(s.Out, "(no leases held)")
			return nil
		}
		for _, h := range hs {
			fmt.Fprintln(s.Out, leaseLine(h, me))
			printLine(s, msg.Line(live, h.Key), me)
		}
		for _, key := range free {
			fmt.Fprintf(s.Out, "%s is free\n", key)
			printLine(s, msg.Line(live, key), me)
		}
		return nil
	case "take":
		fs := newFlagSet("lease take")
		ttl := fs.String("ttl", "30m", "how long the lease lasts (take it again to extend it)")
		note := fs.String("note", "", "what you are doing, for the others")
		settle := fs.Duration("settle", time.Second, "how long to wait for a lease taken elsewhere at the same moment")
		if err := parseFlags(fs, args[1:], s); err != nil {
			return err
		}
		if fs.NArg() < 1 || !msg.ValidLeaseKey(fs.Arg(0)) {
			return outbox.Usagef("lease take KEY: one key of 1 to 120 letters, digits and . _ : / @ + -")
		}
		key := fs.Arg(0)
		if err := refuseOwnerKey(key); err != nil {
			return err
		}
		if err := parseFlags(fs, fs.Args()[1:], s); err != nil { // flags may follow the key too
			return err
		}
		if fs.NArg() != 0 {
			return outbox.Usagef("lease take KEY [--ttl 30m] [--note TEXT]: one key, and the note in --note")
		}
		st, err := lookAtKey(c, me, key, claimAgree)
		if err != nil {
			return err
		}
		if st.holder != nil && st.holder.By != me {
			return fmt.Errorf("%s", leaseLine(*st.holder, me)) // nextstep: leaseLine says when it frees up
		}
		if st.holder == nil { // not again at each extension
			warnAlike(key, st.alike, s)
		}
		if why := lineFirst(key, me, st.line); why != "" && st.holder == nil {
			return fmt.Errorf("%s: `aivoicebus lease wait %s` gets in line and returns when it is yours", why, key)
		}
		previous := ""
		if st.holder != nil {
			previous = st.latest
		}
		out, h, err := sendLease(c, me, key, *note, *ttl, previous, st.mine, *settle, s)
		if err != nil {
			return err
		}
		if h != nil {
			return fmt.Errorf("%s (taken at the same moment; yours is withdrawn): `aivoicebus lease wait %s` gets in line for it", leaseLine(*h, me), key)
		}
		myleases.Note(me, key, *note, *ttl, *out.Exp)
		fmt.Fprintf(s.Out, "you hold %s until %s (lease %s); release it with: aivoicebus lease release %s\n", key, view.When(*out.Exp, time.Now()), out.ID, key)
		return nil
	case "wait":
		return leaseWait(c, me, args[1:], s)
	case "run":
		return leaseRun(c, err, me, args[1:], s)
	case "release":
		if len(args) != 2 || !msg.ValidLeaseKey(args[1]) {
			return usage
		}
		if err := refuseOwnerKey(args[1]); err != nil {
			return err
		}
		live, err := c.Leases()
		if err != nil {
			return err
		}
		n, err := releaseLeases(c, live, me, args[1])
		if err != nil {
			return err
		}
		myleases.Forget(me, args[1])
		line, left := msg.Line(live, args[1]), false
		if n == 0 { // a place in the line is given up the same way
			for _, p := range line {
				if p.By != me {
					continue
				}
				for _, id := range p.Tickets {
					if err := c.Release(id, me); err != nil {
						return err
					}
				}
				left = true
			}
			if !left {
				return outbox.NotFoundf("this session holds no lease on %s: `aivoicebus lease list` shows who holds what", args[1])
			}
			fmt.Fprintf(s.Out, "gave up the place in line for %s\n", args[1])
			return nil
		}
		next := ""
		if len(line) > 0 {
			next = fmt.Sprintf("; next in line, and told by the line itself: %s", view.Name(line[0].By, msg.MaxIdentity))
		}
		fmt.Fprintf(s.Out, "released %s%s\n", args[1], next)
		return nil
	}
	return usage
}

func isHelp(a string) bool { return a == "-h" || a == "-help" || a == "--help" || a == "help" }

// leaseHelp is `lease --help`: the subcommands, a line each.
func leaseHelp(w io.Writer) {
	fmt.Fprint(w, `lease: hold a name (a file, a branch, a deploy) so two agents do not work on it at once.

  lease take KEY [--ttl 30m] [--note TEXT]     hold it; refused, with who holds it, when someone else does
  lease release KEY                            done with it
  lease list [GLOB...]                         who holds what (also: ls; status KEY or show KEY says "KEY is free")
  lease wait KEY [--for 4h]                    get in line and return once it is yours (run it in the background)
  lease run KEY [--wait] -- CMD [ARGS...]      run CMD under the lease and free it after (exit 7: held by another)

A lease taken with take or wait is extended by itself while your session stays at work, up to 4 times
its ttl and never when somebody waits for it; you are told when one ends. KEY: e.g. repo/branch,
deploy:prod. More: aivoicebus usage lease
`)
}

// refuseOwnerKey keeps owner records out of the lease commands: they are written and removed by `owner`,
// and "the earliest holder wins" is not how an owner is chosen (msg/owner.go).
func refuseOwnerKey(key string) error {
	if strings.HasPrefix(key, sshkeys.Prefix) {
		return outbox.Usagef("%s is reserved for SSH public-key records", view.OneLine(key, 80))
	}
	if msg.IsLineKey(key) {
		return outbox.Usagef("%s names a waiting line: `aivoicebus lease wait %s` gets in it", view.OneLine(key, 80), view.OneLine(strings.TrimPrefix(key, msg.LinePrefix), 80))
	}
	if msg.IsOwnerKey(key) {
		return outbox.Usagef("%s is in the owner namespace: an owner record is written with `aivoicebus owner set SUBJECT` and removed with `aivoicebus owner rm SUBJECT`, not taken as a lease", view.OneLine(key, 80))
	}
	return nil
}

// withoutOwnerRecords leaves owner records out of `lease list` unless a glob asks for them (owner:*):
// there can be many, and `aivoicebus owner list` is the view of them.
func withoutOwnerRecords(hs []msg.Lease, globs []string) []msg.Lease {
	if slices.ContainsFunc(globs, func(g string) bool { return strings.HasPrefix(g, msg.OwnerPrefix) }) {
		return hs
	}
	return slices.DeleteFunc(slices.Clone(hs), func(h msg.Lease) bool { return msg.IsOwnerKey(h.Key) || strings.HasPrefix(h.Key, sshkeys.Prefix) })
}

// heldLease is one element of `lease list --json`.
type heldLease struct {
	msg.Lease
	Waiting []msg.Place `json:"waiting,omitempty"`
}

// freeLines are the keys nobody holds that somebody waits for: between two holders, or left by a waiter
// that is gone.
func freeLines(live, held []msg.Lease, globs []string) []string {
	var out []string
	for _, l := range live {
		key, ok := strings.CutPrefix(l.Key, msg.LinePrefix)
		if !ok || slices.Contains(out, key) || slices.ContainsFunc(held, func(h msg.Lease) bool { return h.Key == key }) ||
			len(matchingHolders([]msg.Lease{{Key: key}}, globs)) == 0 {
			continue
		}
		out = append(out, key)
	}
	slices.Sort(out)
	return out
}

// printLine lists who waits for a key, in order.
func printLine(s Streams, line []msg.Place, me string) {
	for i, p := range line {
		who := view.Name(p.By, msg.MaxIdentity)
		if p.By == me {
			who = "you"
		}
		text := fmt.Sprintf("  %d. %s, in line since %s", i+1, who, view.When(p.Since, time.Now()))
		if p.Note != "" {
			text += ": " + view.OneLine(p.Note, 120)
		}
		fmt.Fprintln(s.Out, text)
	}
}

func leaseLine(h msg.Lease, me string) string {
	who := view.Name(h.By, msg.MaxIdentity)
	if h.By == me {
		who = "you"
	}
	line := fmt.Sprintf("%s is held by %s until %s", h.Key, who, view.When(h.Until, time.Now()))
	if h.Note != "" {
		line += ": " + view.OneLine(h.Note, 120)
	}
	return line
}

func ttlOf(s string) time.Duration {
	d, err := msg.ParseTTL(s)
	if err != nil {
		return 0
	}
	return d
}

// releaseLeases withdraws every lease of me on key among live and says how many there were.
func releaseLeases(c *client.Client, live []msg.Lease, me, key string) (int, error) {
	n := 0
	for _, l := range live {
		if l.Key == key && l.By == me {
			if err := c.Release(l.ID, me); err != nil {
				return n, err
			}
			n++
		}
	}
	return n, nil
}

// matchingHolders keeps the holders whose key matches one of globs (see msg.MatchKey); with no
// glob it keeps them all.
func matchingHolders(hs []msg.Lease, globs []string) []msg.Lease {
	if len(globs) == 0 {
		return hs
	}
	out := []msg.Lease{}
	for _, h := range hs {
		for _, g := range globs {
			if msg.MatchKey(g, h.Key) {
				out = append(out, h)
				break
			}
		}
	}
	return out
}
