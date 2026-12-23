package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/baditaflorin/aivoicebus/internal/client"
	"github.com/baditaflorin/aivoicebus/internal/msg"
	"github.com/baditaflorin/aivoicebus/internal/server"
	"github.com/baditaflorin/aivoicebus/internal/store"
)

const lineKey = "test:queue/line"

// pair is two nodes that pull from each other over a link a test can cut, on a clock it can move.
type pair struct {
	stores [2]*store.Store
	urls   [2]string
	cut    atomic.Bool  // the nodes cannot reach each other
	ahead  atomic.Int64 // how far the nodes' clock is ahead, in nanoseconds
	down   [2]atomic.Bool
}

func newPair(t *testing.T) *pair {
	t.Helper()
	p := &pair{}
	for i, name := range []string{"a", "b"} {
		clock := func() time.Time { return time.Now().Add(time.Duration(p.ahead.Load())) }
		s, err := store.Open(t.TempDir(), name, store.WithClock(clock))
		if err != nil {
			t.Fatal(err)
		}
		s.SetSendLimit(1 << 20)
		s.SetRetractLimit(1 << 20)
		h := server.NewHandler(s, "tok", server.WithNode(name))
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if p.down[i].Load() {
				http.Error(w, "down", http.StatusServiceUnavailable)
				return
			}
			h.ServeHTTP(w, r)
		}))
		t.Cleanup(srv.Close)
		p.stores[i], p.urls[i] = s, srv.URL
	}
	ctx, cancel := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	for i := range p.stores {
		wg.Go(func() {
			for ctx.Err() == nil {
				if !p.cut.Load() {
					_, _ = server.PullOnce(p.stores[i], p.urls[1-i], "tok")
				}
				select {
				case <-ctx.Done():
				case <-time.After(40 * time.Millisecond):
				}
			}
		})
	}
	t.Cleanup(func() { cancel(); wg.Wait() })
	t.Setenv("HOME", t.TempDir())
	t.Setenv("AIVOICEBUS_URL", p.urls[0]+","+p.urls[1])
	t.Setenv("AIVOICEBUS_TOKEN", "tok")
	t.Setenv("AIVOICEBUS_AGENT", "")
	t.Setenv("AIVOICEBUS_ME", "lap/claude.main")
	t.Setenv("AIVOICEBUS_HOST", "lap")
	for _, v := range []struct {
		at *time.Duration
		to time.Duration
	}{{&linePoll, 40 * time.Millisecond}, {&lineSkip, 700 * time.Millisecond}, {&claimPoll, 15 * time.Millisecond}, {&claimAgree, time.Second}, {&claimPatience, 1500 * time.Millisecond}} {
		old := *v.at
		*v.at = v.to
		t.Cleanup(func() { *v.at = old })
	}
	return p
}

// client reaches the nodes in this order, of the two there are.
func (p *pair) client(order ...int) *client.Client {
	c := &client.Client{Token: "tok", Timeout: 2 * time.Second, Warn: io.Discard, NoSign: true}
	for _, i := range order {
		c.URLs = append(c.URLs, p.urls[i])
	}
	return c
}

func quiet() Streams { return Streams{In: strings.NewReader(""), Out: io.Discard, Err: io.Discard} }

func (p *pair) waiter(me string, c *client.Client) *waiter {
	return &waiter{c: c, me: me, key: lineKey, ttl: "10m", until: time.Now().Add(20 * time.Second), sig: make(chan os.Signal), s: quiet()}
}

// inLine blocks until both nodes list n waiters.
func (p *pair) inLine(t *testing.T, n int) {
	t.Helper()
	p.until(t, fmt.Sprintf("%d in line", n), func(live []msg.Lease) bool { return len(msg.Line(live, lineKey)) == n })
}

func (p *pair) until(t *testing.T, what string, ok func([]msg.Lease) bool) {
	t.Helper()
	for end := time.Now().Add(15 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		if ok(p.stores[0].Leases()) && ok(p.stores[1].Leases()) {
			return
		}
	}
	t.Fatalf("not on both nodes: %s: %+v / %+v", what, p.stores[0].Leases(), p.stores[1].Leases())
}

// guarded is what the key protects: it knows who came in and whether anyone was ever inside with another.
type guarded struct {
	mu     sync.Mutex
	inside []string
	pairs  []string // who was inside when somebody else came in
	order  []string
}

func (g *guarded) enter(who string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	for _, other := range g.inside {
		g.pairs = append(g.pairs, other+" and "+who)
	}
	g.inside, g.order = append(g.inside, who), append(g.order, who)
}

func (g *guarded) exit(who string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.inside = slices.DeleteFunc(g.inside, func(w string) bool { return w == who })
}

func (g *guarded) check(t *testing.T, want ...string) {
	t.Helper()
	g.mu.Lock()
	defer g.mu.Unlock()
	if len(g.pairs) > 0 {
		t.Errorf("held the key at once: %v", g.pairs)
	}
	if want != nil && !slices.Equal(g.order, want) {
		t.Errorf("order %v, want %v", g.order, want)
	}
}

func giveBack(t *testing.T, c *client.Client, id, me string) {
	t.Helper()
	if _, err := c.Retract(id, me, false, false); err != nil {
		t.Error(err)
	}
}

// A held key is handed down the line in the order the waiters joined, whichever node each talks to first,
// one at a time.
func TestLeaseLineHandsOverInOrder(t *testing.T) {
	p := newPair(t)
	first, rival, err := sendLease(p.client(0, 1), "lap/claude.h0", lineKey, "", "10m", "", "", 0, quiet())
	if err != nil || rival != nil {
		t.Fatal(rival, err)
	}
	g := &guarded{}
	g.enter("lap/claude.h0")
	var wg sync.WaitGroup
	var want = []string{"lap/claude.h0"}
	for i := range 4 {
		me, c := fmt.Sprintf("lap/claude.w%d", i+1), p.client(i%2, 1-i%2)
		want = append(want, me)
		wg.Go(func() {
			m, err := p.waiter(me, c).wait()
			if err != nil {
				t.Errorf("%s: %v", me, err)
				return
			}
			g.enter(me)
			time.Sleep(60 * time.Millisecond)
			g.exit(me)
			giveBack(t, c, m.ID, me)
		})
		p.inLine(t, i+1)
	}
	_, out, _ := run(t, "", "lease", "list")
	for i, me := range want[1:] {
		if !strings.Contains(out, fmt.Sprintf("  %d. %s, in line since ", i+1, me)) {
			t.Errorf("lease list does not show place %d: %q", i+1, out)
		}
	}
	_, out, _ = run(t, "", "lease", "list", "--json")
	var listed []heldLease
	if err := json.Unmarshal([]byte(out), &listed); err != nil || len(listed) != 1 || len(listed[0].Waiting) != 4 || listed[0].By != "lap/claude.h0" {
		t.Errorf("lease list --json: %v %s", err, out)
	}
	g.exit("lap/claude.h0")
	giveBack(t, p.client(0, 1), first.ID, "lap/claude.h0")
	wg.Wait()
	g.check(t, want...)
	p.until(t, "nothing left", func(live []msg.Lease) bool { return len(live) == 0 })
}

// With the nodes cut off from each other, a session that reaches only one of them never gets a key, held
// or free: another may hold it on the far side. The line goes on once it can see both.
func TestLeaseLineAcrossAPartition(t *testing.T) {
	p := newPair(t)
	p.cut.Store(true)
	// one node of the two is all these sessions reach, each another one
	reach := func(i int) *client.Client {
		c := p.client(0, 1)
		c.URLs[1-i] = "http://127.0.0.1:1" // refuses the connection
		return c
	}
	for i, me := range []string{"lap/claude.a0", "lap/claude.b1"} {
		if m, rival, err := sendLease(reach(i), me, lineKey, "", "10m", "", "", 0, quiet()); err == nil && rival == nil {
			t.Fatalf("%s holds the key with one node of two: %+v", me, m)
		}
		if _, err := lookAtKey(reach(i), me, lineKey, 0); err == nil {
			t.Errorf("%s was told who holds the key by one node of two", me)
		}
	}
	p.until(t, "the refused claims withdrawn", func(live []msg.Lease) bool { return len(live) == 0 })

	g := &guarded{}
	var wg sync.WaitGroup
	var healed atomic.Bool
	for i, me := range []string{"lap/claude.a0", "lap/claude.b1"} {
		c := reach(i)
		both := p.client(0, 1)
		w := p.waiter(me, c)
		wg.Go(func() {
			w.gone = func() bool { // each look: is the network back?
				if healed.Load() {
					w.c = both
				}
				return false
			}
			m, err := w.wait()
			if err != nil {
				t.Errorf("%s: %v", me, err)
				return
			}
			if !healed.Load() {
				t.Errorf("%s got the key during the partition", me)
			}
			g.enter(me)
			time.Sleep(60 * time.Millisecond)
			g.exit(me)
			giveBack(t, both, m.ID, me)
		})
	}
	for i := range p.stores { // each side sees its own waiter only
		for end := time.Now().Add(10 * time.Second); len(msg.Line(p.stores[i].Leases(), lineKey)) != 1; time.Sleep(10 * time.Millisecond) {
			if time.Now().After(end) {
				t.Fatal("the waiters did not join")
			}
		}
	}
	time.Sleep(3 * lineSkip) // long enough for either to try
	g.check(t, []string{}...)
	p.cut.Store(false)
	healed.Store(true)
	wg.Wait()
	g.check(t)
	if len(g.order) != 2 {
		t.Errorf("after the partition %v had the key, want both", g.order)
	}
}

// A holder that dies keeps the key until its lease runs out; then the line goes on, past a waiter that died
// too, whose place is gone once its ticket ran out.
func TestLeaseLineWhenAHolderAndAWaiterDie(t *testing.T) {
	p := newPair(t)
	c := p.client(0, 1)
	if _, rival, err := sendLease(c, "lap/claude.h0", lineKey, "", "3m", "", "", 0, quiet()); err != nil || rival != nil {
		t.Fatal(rival, err)
	}
	dead := p.waiter("lap/claude.dead1", c)
	if err := dead.writeTicket(); err != nil {
		t.Fatal(err)
	}
	p.inLine(t, 1)
	g := &guarded{}
	done := make(chan msg.Message, 1)
	go func() {
		m, err := p.waiter("lap/claude.w2", p.client(1, 0)).wait()
		if err != nil {
			t.Error(err)
		}
		g.enter("lap/claude.w2")
		done <- m
	}()
	p.inLine(t, 2)
	select {
	case <-done:
		t.Fatal("the key was handed over while it was held")
	case <-time.After(2 * lineSkip):
	}
	p.ahead.Store(int64(3*time.Minute + time.Second)) // the lease runs out, the dead waiter's ticket does not
	var got msg.Message
	select {
	case got = <-done:
	case <-time.After(15 * time.Second):
		t.Fatal("a dead waiter blocks the line")
	}
	g.check(t, "lap/claude.w2")
	p.until(t, "the dead waiter alone in line", func(live []msg.Lease) bool {
		l := msg.Line(live, lineKey)
		return len(l) == 1 && l[0].By == "lap/claude.dead1"
	})
	p.ahead.Store(int64(7 * time.Minute))
	p.inLine(t, 0)
	if hs := msg.Holders(p.stores[1].Leases()); len(hs) != 1 || hs[0].ID != got.ID {
		t.Errorf("holders %+v", hs)
	}
}

// oldTake is how a release before the line took a lease: write it, settle, ask one node, and go by the
// earliest timestamp.
func oldTake(c *client.Client, me string) (string, bool) {
	free := func() (msg.Lease, bool) {
		live, err := c.Leases()
		if err != nil {
			return msg.Lease{}, false
		}
		for _, h := range msg.Holders(live) {
			if h.Key == lineKey {
				return h, false
			}
		}
		return msg.Lease{}, true
	}
	if _, ok := free(); !ok {
		return "", false
	}
	m, err := c.Send(msg.Message{ID: msg.NewID(), From: me, To: me, Kind: msg.KindLease, TTL: 600, Body: msg.LeaseBody(lineKey, fmt.Sprint("old ", time.Now().UnixNano()))})
	if err != nil {
		return "", false
	}
	time.Sleep(150 * time.Millisecond) // more than a pull takes here, as the settle second is not on a real mesh
	if h, ok := free(); ok || h.By != me {
		_, _ = c.Retract(m.ID, me, false, false)
		return "", false
	}
	return m.ID, true
}

// Sessions in line, sessions that only `take`, and sessions of an older release want one key all the time,
// through two nodes whose link comes and goes. Whoever gets it by the majority is alone with it. Two of the
// older release can still both believe they have it, by the rule they go by; that is counted, not judged.
func TestLeaseNeverHasTwoHolders(t *testing.T) {
	p := newPair(t)
	g := &guarded{}
	var got [3]atomic.Int32
	stop := time.Now().Add(8 * time.Second)
	var wg sync.WaitGroup
	wg.Go(func() { // the link: short cuts, as a node restart makes
		for time.Now().Before(stop) {
			time.Sleep(300 * time.Millisecond)
			p.cut.Store(true)
			time.Sleep(60 * time.Millisecond)
			p.cut.Store(false)
		}
	})
	for i := range 6 {
		kind := i % 3
		me, c := fmt.Sprintf("lap/claude.%s%d", []string{"line", "take", "old"}[kind], i), p.client(i%2, 1-i%2)
		wg.Go(func() {
			for time.Now().Before(stop) {
				id := ""
				switch kind {
				case 0:
					w := p.waiter(me, c)
					w.until = stop
					if m, err := w.wait(); err == nil {
						id = m.ID
					}
				case 1:
					if st, err := lookAtKey(c, me, lineKey, 0); err == nil && st.holder == nil {
						if m, rival, err := sendLease(c, me, lineKey, fmt.Sprint(time.Now().UnixNano()), "10m", "", "", 0, quiet()); err == nil && rival == nil {
							id = m.ID
						}
					}
				case 2:
					id, _ = oldTake(c, me)
				}
				if id != "" {
					got[kind].Add(1)
					g.enter(me)
					time.Sleep(30 * time.Millisecond)
					g.exit(me)
					giveBack(t, c, id, me)
				}
				if kind > 0 {
					time.Sleep(100*time.Millisecond + rand.N(400*time.Millisecond))
				}
			}
		})
	}
	wg.Wait()
	old := 0
	g.pairs = slices.DeleteFunc(g.pairs, func(pair string) bool {
		both := strings.Count(pair, "claude.old") == 2
		if both {
			old++
		}
		return both
	})
	g.check(t)
	if got[0].Load() == 0 || got[1].Load() == 0 || got[2].Load() == 0 {
		t.Errorf("too few to show anything")
	}
	t.Logf("in line %d, take %d, older release %d; two of the older release together %d times", got[0].Load(), got[1].Load(), got[2].Load(), old)
}

// The commands: `lease wait` prints one line once the key is its own, a session behind others is not let
// past them, and a wait that timed out keeps its place for the next one.
func TestLeaseWaitCommand(t *testing.T) {
	p := newPair(t)
	t.Setenv("AIVOICEBUS_ME", sa)
	if code, _, e := run(t, "", "lease", "take", lineKey, "--settle", "0s"); code != 0 {
		t.Fatal(e)
	}
	t.Setenv("AIVOICEBUS_ME", sb)
	code, out, e := run(t, "", "lease", "wait", lineKey, "--for", "200ms", "--note", "second load", "--settle", "0s")
	if code != exitTimeout || out != "" || !strings.Contains(e, "place 1 of 1: "+lineKey+" is held by "+sa) || !strings.Contains(e, "your place is kept") {
		t.Fatalf("a wait that timed out: %d %q %q", code, out, e)
	}
	p.inLine(t, 1)
	place := msg.Line(p.stores[0].Leases(), lineKey)[0]
	if place.By != sb || place.Note != "second load" {
		t.Errorf("place %+v", place)
	}
	t.Setenv("AIVOICEBUS_ME", sa)
	if _, out, _ := run(t, "", "lease", "release", lineKey); !strings.Contains(out, "released "+lineKey) || !strings.Contains(out, sb) {
		t.Errorf("release does not name who is next: %q", out)
	}
	for _, args := range [][]string{{"lease", "take", lineKey, "--settle", "0s"}, {"lease", "run", lineKey, "--settle", "0s", "--", "true"}} {
		if code, _, e := run(t, "", args...); code == 0 || !strings.Contains(e, sb) || !strings.Contains(e, "wait") {
			t.Errorf("%v went past the line: %d %q", args, code, e)
		}
	}
	t.Setenv("AIVOICEBUS_ME", sb)
	code, out, e = run(t, "", "lease", "wait", lineKey, "--for", "10s", "--settle", "0s")
	if code != 0 || strings.Count(out, "\n") != 1 || !strings.Contains(out, "you hold "+lineKey) {
		t.Errorf("the wait: %d %q %q", code, out, e)
	}
	if !strings.Contains(e, "place 1 of 1") {
		t.Errorf("the second wait did not go on from its place: %q", e)
	}
	p.inLine(t, 0)
	if code, out, e := run(t, "", "lease", "wait", lineKey, "--settle", "0s"); code != 0 || !strings.Contains(out, "you hold") {
		t.Errorf("waiting for a key that is already its own: %d %q %q", code, out, e)
	}
	if code, _, _ := run(t, "", "lease", "wait", msg.LineKey(lineKey)); code != exitUsage {
		t.Errorf("a line for a line: %d", code)
	}
}

// A place is given up with `lease release`, and by a waiter that is told to stop.
func TestLeaseLinePlaceIsGivenUp(t *testing.T) {
	p := newPair(t)
	t.Setenv("AIVOICEBUS_ME", sa)
	if code, _, e := run(t, "", "lease", "take", lineKey, "--settle", "0s"); code != 0 {
		t.Fatal(e)
	}
	t.Setenv("AIVOICEBUS_ME", sb)
	if code, _, _ := run(t, "", "lease", "wait", lineKey, "--for", "100ms"); code != exitTimeout {
		t.Fatal(code)
	}
	p.inLine(t, 1)
	if code, out, e := run(t, "", "lease", "release", lineKey); code != 0 || !strings.Contains(out, "gave up the place") {
		t.Errorf("release of a place: %d %q %q", code, out, e)
	}
	p.inLine(t, 0)
	sig := make(chan os.Signal, 1)
	w := p.waiter("lap/claude.w3", p.client(0, 1))
	w.sig = sig
	done := make(chan error, 1)
	go func() { _, err := w.wait(); done <- err }()
	p.inLine(t, 1)
	sig <- syscall.SIGTERM
	if err := <-done; err == nil || w.ended(err, 0) != (exitError{128 + int(syscall.SIGTERM)}) {
		t.Errorf("a wait told to stop: %v", err)
	}
	p.inLine(t, 0)
	gone := p.waiter("lap/claude.w4", p.client(0, 1))
	gone.gone = func() bool { return true }
	if _, err := gone.wait(); err != errLineOrphan {
		t.Errorf("a wait whose session is gone: %v", err)
	}
	p.inLine(t, 0)
}

// `lease run --wait` runs its command when its turn comes, and not at all when it does not.
func TestLeaseRunWaits(t *testing.T) {
	p := newPair(t)
	c := p.client(0, 1)
	held, _, err := sendLease(c, sa, lineKey, "", "10m", "", "", 0, quiet())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("AIVOICEBUS_ME", sb)
	if code, out, _ := run(t, "", "lease", "run", lineKey, "--wait", "--for", "150ms", "--", "echo", "ran"); code != exitTimeout || out != "" {
		t.Errorf("a run whose turn did not come: %d %q", code, out)
	}
	p.inLine(t, 0) // it does not come back for its place
	if code, _, _ := run(t, "", "lease", "run", lineKey, "--wait", "--override-hold", "the owner agreed to it", "--", "true"); code != exitUsage {
		t.Errorf("--wait and --override-hold together: %d", code)
	}
	var out, errOut bytes.Buffer
	done := make(chan error, 1)
	go func() {
		done <- leaseRun(c, nil, sb, []string{lineKey, "--wait", "--settle", "0s", "--", "echo", "ran"}, Streams{In: strings.NewReader(""), Out: &out, Err: &errOut})
	}()
	p.inLine(t, 1)
	giveBack(t, c, held.ID, sa)
	if err := <-done; exitCode(err) != 0 || out.String() != "ran\n" {
		t.Errorf("the run after its turn came: %v %q %q", err, out.String(), errOut.String())
	}
	p.until(t, "all given back", func(live []msg.Lease) bool { return len(live) == 0 })
}

// While a command runs, a node of two that goes away does not stop it as long as the last lease both had
// lasts, and the renewal goes on when the node is back.
func TestLeaseRunRenewalWaitsForANodeThatRestarts(t *testing.T) {
	p := newPair(t)
	oldEvery, oldCheck := leaseRenewEvery, leaseRecheck
	leaseRenewEvery = func(time.Duration) time.Duration { return 50 * time.Millisecond }
	leaseRecheck = 30 * time.Millisecond
	t.Cleanup(func() { leaseRenewEvery, leaseRecheck = oldEvery, oldCheck })
	dir := t.TempDir()
	var errOut bytes.Buffer
	done := make(chan error, 1)
	go func() {
		done <- leaseRun(p.client(0, 1), nil, sb, []string{lineKey, "--settle", "0s", "--", "sh", "-c", `: > "$1"; while [ ! -e "$2" ]; do sleep 0.02; done; exit 3`, "x", dir + "/started", dir + "/stop"}, Streams{In: strings.NewReader(""), Out: io.Discard, Err: &errOut})
	}()
	waitFile(t, dir+"/started")
	p.down[1].Store(true)
	time.Sleep(400 * time.Millisecond)
	select {
	case err := <-done:
		t.Fatalf("the run ended with its node: %v %s", err, errOut.String())
	default:
	}
	p.down[1].Store(false)
	time.Sleep(300 * time.Millisecond)
	if err := os.WriteFile(dir+"/stop", nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := <-done; exitCode(err) != 3 {
		t.Errorf("exit %v, want the command's 3: %s", err, errOut.String())
	}
	p.until(t, "all given back", func(live []msg.Lease) bool { return len(live) == 0 })
}
