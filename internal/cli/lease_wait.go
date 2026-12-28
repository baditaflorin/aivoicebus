package cli

import (
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"os/signal"
	"slices"
	"syscall"
	"time"

	"github.com/baditaflorin/aivoicebus/internal/client"
	"github.com/baditaflorin/aivoicebus/internal/msg"
	"github.com/baditaflorin/aivoicebus/internal/myleases"
	"github.com/baditaflorin/aivoicebus/internal/outbox"
	"github.com/baditaflorin/aivoicebus/internal/view"
)

// The waiting line of a lease, from the side of one waiter (msg/leaseline.go says how a node keeps it).
// Variables, so a test need not wait them out.
var (
	linePoll = 2 * time.Second // between looks at the key; one small read of one node
	// placeTTL is how long a waiter that was killed keeps its place in the list; it is renewed well
	// before. Shorter costs every waiter more records in every node's log.
	placeTTL = 6 * time.Minute
	// lineSkip is how long each waiter ahead has to take a free key before the next one tries: a dead
	// waiter costs the line this much, not its ticket's whole life. More than a claim takes to settle.
	lineSkip = 20 * time.Second
)

const (
	defaultLineFor = 4 * time.Hour
	maxLineFor     = 24 * time.Hour
)

var (
	errLineTimeout = errors.New("still waiting")                        // nextstep: its callers name the command that goes on from the same place
	errLineOrphan  = errors.New("the session that was waiting is gone") // nextstep: there is nobody left to read one
)

// lineSignal is that a signal ended the wait.
type lineSignal struct{ sig os.Signal }

func (e lineSignal) Error() string { return "stopped by " + e.sig.String() }

// waiter is one session's wait for one key.
type waiter struct {
	c        *client.Client
	me, key  string
	note     string
	ttl      string // of the lease it takes
	settle   time.Duration
	until    time.Time
	sig      <-chan os.Signal
	gone     func() bool // whether whoever the lease is for has ended
	keep     bool        // leave the place standing when the time is up, for the next `lease wait`
	s        Streams
	place    string // the id of its place, once it has one
	since    time.Time
	tickets  []string // the live tickets it wrote or took over
	wrote    time.Time
	joinedAs int // its place when it joined, from 1
}

// writeTicket joins the line, or renews the place.
func (w *waiter) writeTicket() error {
	previous := ""
	if n := len(w.tickets); n > 0 {
		previous = w.tickets[n-1]
	} else {
		w.place, w.since = msg.NewID(), time.Now()
	}
	note := msg.PlaceNote(w.note, w.place, w.since, previous)
	plan, err := outbox.Prepare(w.c, outbox.Request{From: w.me, To: w.me, Body: msg.LeaseBody(msg.LineKey(w.key), note), Kind: msg.KindLease, TTL: placeTTL.String()}, w.s.Err)
	if err != nil {
		return err
	}
	out, err := plan.Send(w.c)
	if err != nil {
		return err
	}
	if previous == "" { // when the nodes say it joined: this machine's clock may be off (msg.Line)
		for _, p := range msg.Line([]msg.Lease{{Key: msg.LineKey(w.key), By: w.me, ID: out.ID, At: out.At, Note: note}}, w.key) {
			w.since = p.Since
		}
	}
	if !slices.Contains(w.tickets, out.ID) {
		w.tickets = append(w.tickets, out.ID)
	}
	if n := len(w.tickets); n > 4 { // the older ones have run out
		w.tickets = w.tickets[n-4:]
	}
	w.wrote = time.Now()
	return nil
}

// leave gives the place up. Best effort: what is not withdrawn runs out by itself.
func (w *waiter) leave() {
	c := leaseClientUntil(w.c, time.Now().Add(5*time.Second))
	for _, id := range w.tickets {
		_ = c.Release(id, w.me)
	}
	w.tickets = nil
}

// wait blocks until this session holds the key and returns its lease. It gives up when the time is up
// (errLineTimeout), on a signal (lineSignal), or when whoever it waits for is gone (errLineOrphan). A
// mesh that stops answering is waited out: only the first look needs a node.
func (w *waiter) wait() (msg.Message, error) {
	live, err := w.c.Leases()
	if err != nil {
		return msg.Message{}, err
	}
	warnAlike(w.key, msg.AlikeLeases(live, w.key, w.me), w.s)
	for _, p := range msg.Line(live, w.key) { // a wait cut short and asked for again keeps its place
		if w.keep && p.By == w.me {
			w.place, w.since, w.tickets = p.ID, p.Since, slices.Clone(p.Tickets)
			break
		}
	}
	if err := w.writeTicket(); err != nil {
		return msg.Message{}, err
	}
	said := false
	var free time.Time // since when the key has been seen free
	for {
		live, err := w.c.Leases()
		at := -1
		if err != nil {
			free = time.Time{}
		} else {
			line := msg.Line(live, w.key)
			at = slices.IndexFunc(line, func(p msg.Place) bool { return p.ID == w.place && p.By == w.me })
			var holder *msg.Lease
			for _, h := range msg.Holders(live) {
				if h.Key == w.key {
					holder = &h
				}
			}
			if at >= 0 && !said {
				said, w.joinedAs = true, at+1
				fmt.Fprintf(w.s.Err, "aivoicebus: %s\n", view.Sanitise(w.standing(holder, at, len(line))))
			}
			switch {
			case holder != nil:
				free = time.Time{}
			case free.IsZero():
				free = time.Now()
			}
		}
		if at >= 0 && !free.IsZero() && time.Since(free) >= time.Duration(at)*lineSkip {
			if m, won := w.try(); won {
				w.leave()
				return m, nil
			}
		}
		switch since := time.Since(w.wrote); {
		case since >= placeTTL*2/5, at < 0 && err == nil && since >= 5*linePoll+3*time.Second: // due, or no node has it any more
			_ = w.writeTicket() // tried again at the next look
		}
		select {
		case sig := <-w.sig:
			w.leave()
			return msg.Message{}, lineSignal{sig}
		case <-time.After(linePoll*3/4 + rand.N(linePoll/2)):
		}
		if w.gone != nil && w.gone() {
			w.leave()
			return msg.Message{}, errLineOrphan
		}
		if !time.Now().Before(w.until) {
			if !w.keep {
				w.leave()
			}
			return msg.Message{}, errLineTimeout
		}
	}
}

// try takes the key if the nodes agree that it is free. What goes wrong is no failure of the wait: the
// key was taken after all, or too few nodes answered, and the next look tells.
func (w *waiter) try() (msg.Message, bool) {
	for end := time.Now().Add(claimAgree); ; time.Sleep(claimPoll) {
		st, err := lookAtKey(w.c, w.me, w.key, 0) // it is this one's turn: who else is in line does not matter
		if st.holder == nil && err == nil {
			break
		}
		if err != nil || !st.split || !time.Now().Before(end) {
			return msg.Message{}, false
		}
	}
	m, rival, err := sendLease(w.c, w.me, w.key, w.note, w.ttl, "", "", w.settle, w.s)
	return m, err == nil && rival == nil
}

// standing is where the waiter stands, in a line.
func (w *waiter) standing(holder *msg.Lease, at, n int) string {
	line := fmt.Sprintf("waiting for %s, place %d of %d", w.key, at+1, n)
	if holder != nil {
		line += ": " + leaseLine(*holder, w.me)
	}
	return line
}

// checkLineKey refuses a key no line can be kept for.
func checkLineKey(key string) error {
	if !msg.ValidLeaseKey(msg.LineKey(key)) {
		return outbox.Usagef("no line can be kept for a key of more than %d characters", 120-len(msg.LinePrefix))
	}
	return nil
}

func checkLineFor(d time.Duration) error {
	if d <= 0 || d > maxLineFor {
		return outbox.Usagef("--for: more than 0 and at most %s", maxLineFor)
	}
	return nil
}

// orphaned reports, each time it is asked, whether the process that started this one has ended: a lease
// taken for a session that is gone would only hold the key until it runs out.
func orphaned() func() bool {
	parent := os.Getppid()
	return func() bool { return os.Getppid() != parent }
}

// leaseWait is `lease wait KEY`: get in line for KEY, block until this session holds it, print one line.
func leaseWait(c *client.Client, me string, args []string, s Streams) error {
	fs := newFlagSet("lease wait")
	ttl := fs.String("ttl", "30m", "how long the lease lasts once it is yours (take it again to extend it)")
	note := fs.String("note", "", "what you are going to do, for the others")
	span := fs.Duration("for", defaultLineFor, "how long to wait at most")
	settle := fs.Duration("settle", time.Second, "how long to wait for a lease taken elsewhere at the same moment")
	if err := parseFlags(fs, args, s); err != nil {
		return err
	}
	if fs.NArg() < 1 || !msg.ValidLeaseKey(fs.Arg(0)) {
		return outbox.Usagef("lease wait KEY: one key of 1 to 120 letters, digits and . _ : / @ + -")
	}
	key := fs.Arg(0)
	if err := parseFlags(fs, fs.Args()[1:], s); err != nil { // flags may follow the key too
		return err
	}
	if fs.NArg() == 1 && isSpan(fs.Arg(0)) {
		return outbox.Usagef("lease wait %s %s: say which it is, --for %s (how long to wait at most) or --ttl %s (how long you hold it once it is yours)", key, fs.Arg(0), fs.Arg(0), fs.Arg(0))
	}
	if fs.NArg() != 0 {
		return outbox.Usagef("lease wait KEY [--for 4h] [--ttl 30m] [--note TEXT]: one key, and the note in --note")
	}
	if err := errors.Join(refuseOwnerKey(key), checkLineKey(key), checkLineFor(*span)); err != nil {
		return err
	}
	if _, err := msg.ParseTTL(*ttl); err != nil {
		return outbox.Usagef("lease wait --ttl: %v", err)
	}
	start := time.Now()
	st, err := lookAtKey(c, me, key, 0)
	if err != nil && !errors.Is(err, errNoMajority) {
		return err
	}
	var out msg.Message
	if st.holder != nil && st.holder.By == me { // already ours: extend it, as `lease take` does
		var rival *msg.Lease
		if out, rival, err = sendLease(c, me, key, *note, *ttl, st.latest, st.mine, *settle, s); err != nil {
			return err
		} else if rival != nil {
			return fmt.Errorf("%s: `aivoicebus lease wait %s` gets in line for it", leaseLine(*rival, me), key)
		}
	} else {
		sigc := make(chan os.Signal, 4)
		signal.Notify(sigc, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
		defer signal.Stop(sigc)
		w := &waiter{c: c, me: me, key: key, note: *note, ttl: *ttl, settle: *settle, until: start.Add(*span), sig: sigc, gone: orphaned(), keep: true, s: s}
		if out, err = w.wait(); err != nil {
			return w.ended(err, *span)
		}
	}
	waited := ""
	if d := time.Since(start); d >= time.Minute {
		waited = fmt.Sprintf(", after %s in line", d.Round(time.Minute))
	}
	myleases.Note(me, key, *note, *ttl, *out.Exp)
	fmt.Fprintf(s.Out, "you hold %s until %s (lease %s)%s; release it with: aivoicebus lease release %s\n", key, view.When(*out.Exp, time.Now()), out.ID, waited, key)
	return nil
}

// ended turns why a wait ended without the key into the exit code and the words for it.
func (w *waiter) ended(err error, span time.Duration) error {
	var sig lineSignal
	switch {
	case errors.As(err, &sig):
		return exitError{signalCode(sig.sig)}
	case errors.Is(err, errLineTimeout):
		fmt.Fprintf(w.s.Err, "aivoicebus: %s is still not free after %s", w.key, span)
		if w.keep {
			fmt.Fprintf(w.s.Err, "; your place is kept for %s: run the same command again to go on waiting, or `aivoicebus lease release %s` to give it up", max(placeTTL-time.Since(w.wrote), 0).Round(time.Minute), w.key)
		}
		fmt.Fprintln(w.s.Err)
		return exitError{exitTimeout}
	case errors.Is(err, errLineOrphan):
		return fmt.Errorf("lease wait: %w, so its place is given up: to wait detached, run what needs the lease with `aivoicebus lease run --wait KEY -- CMD`", err)
	}
	return err
}
