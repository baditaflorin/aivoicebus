package cli

import (
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/baditaflorin/aivoicebus/internal/client"
	"github.com/baditaflorin/aivoicebus/internal/config"
	"github.com/baditaflorin/aivoicebus/internal/msg"
	"github.com/baditaflorin/aivoicebus/internal/myleases"
)

const keepMe = "lap/claude.keeper"

// keeping is one node and a session on it.
func keeping(t *testing.T) *client.Client {
	t.Helper()
	mesh(t)
	t.Setenv("AIVOICEBUS_ME", keepMe)
	old := claimAgree
	claimAgree = time.Second
	t.Cleanup(func() { claimAgree = old })
	c, err := client.FromEnv()
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func holderOf(t *testing.T, c *client.Client, key string) (msg.Lease, bool) {
	t.Helper()
	live, err := c.Leases()
	if err != nil {
		t.Fatal(err)
	}
	hs := msg.Holders(live)
	i := slices.IndexFunc(hs, func(h msg.Lease) bool { return h.Key == key })
	if i < 0 {
		return msg.Lease{}, false
	}
	return hs[i], true
}

// noteSet changes one field of the only note of a held lease, as time passing would.
func noteSet(t *testing.T, field string, at time.Time) {
	t.Helper()
	path := config.Dir() + "/my-leases.json"
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var hs []map[string]any
	if err := json.Unmarshal(b, &hs); err != nil || len(hs) != 1 {
		t.Fatalf("note: %v %s", err, b)
	}
	hs[0][field] = at.UTC().Format(time.RFC3339Nano)
	if b, err = json.Marshal(hs); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, b, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestLeaseHelpAndAliases(t *testing.T) {
	keeping(t)
	for _, a := range []string{"--help", "-h", "help"} {
		if code, out, e := run(t, "", "lease", a); code != 0 || !strings.Contains(out, "lease take KEY") {
			t.Errorf("lease %s: code=%d out=%q err=%q", a, code, out, e)
		}
	}
	if code, _, e := run(t, "", "lease", "take", "repo/x"); code != 0 {
		t.Fatalf("take: %d %q", code, e)
	}
	for _, args := range [][]string{{"lease", "ls"}, {"lease", "status"}, {"lease", "status", "repo/x"}, {"lease", "show", "repo/x"}} {
		if code, out, e := run(t, "", args...); code != 0 || !strings.Contains(out, "repo/x") {
			t.Errorf("%v: code=%d out=%q err=%q", args, code, out, e)
		}
	}
	if code, out, _ := run(t, "", "lease", "status", "repo/y"); code != 0 || strings.TrimSpace(out) != "repo/y is free" {
		t.Errorf("status of a free key: code=%d out=%q", code, out)
	}
	t.Setenv("AIVOICEBUS_URL", "")
	if code, out, _ := run(t, "", "lease", "--help"); code != 0 || !strings.Contains(out, "lease run KEY") {
		t.Errorf("help needs no node: code=%d out=%q", code, out)
	}
}

func TestLeaseIsExtendedWhileItsSessionIsAtWork(t *testing.T) {
	c := keeping(t)
	if code, _, e := run(t, "", "lease", "take", "repo/x", "--ttl", "10m", "--note", "building"); code != 0 {
		t.Fatalf("take: %d %q", code, e)
	}
	first, _ := holderOf(t, c, "repo/x")
	if myleases.Due(keepMe, time.Now().Add(4*time.Minute)) {
		t.Error("due before half its time")
	}
	lines := myleases.Tend(c, keepMe, time.Now().Add(6*time.Minute))
	if len(lines) != 1 || !strings.Contains(lines[0], "extended your lease repo/x") {
		t.Fatalf("tend: %q", lines)
	}
	after, held := holderOf(t, c, "repo/x")
	if !held || after.By != keepMe || after.Until.Before(first.Until) {
		t.Errorf("after: %+v (held %v), first until %s", after, held, first.Until)
	}
}

func TestLeaseIsNotExtendedPastItsLimit(t *testing.T) {
	c := keeping(t)
	if code, _, e := run(t, "", "lease", "take", "repo/x", "--ttl", "10m"); code != 0 {
		t.Fatalf("take: %d %q", code, e)
	}
	noteSet(t, "since", time.Now().Add(-35*time.Minute)) // of at most four times ten minutes
	lines := myleases.Tend(c, keepMe, time.Now().Add(6*time.Minute))
	if len(lines) != 1 || !strings.Contains(lines[0], "not extended by itself any further") {
		t.Fatalf("tend: %q", lines)
	}
}

func TestLeaseSomebodyWaitsForIsNotExtended(t *testing.T) {
	c := keeping(t)
	old := linePoll
	linePoll = 40 * time.Millisecond
	t.Cleanup(func() { linePoll = old })
	if code, _, e := run(t, "", "lease", "take", "repo/x", "--ttl", "10m"); code != 0 {
		t.Fatalf("take: %d %q", code, e)
	}
	w := &waiter{c: c, me: "lap/claude.next", key: "repo/x", ttl: "10m", until: time.Now().Add(3 * time.Second), sig: make(chan os.Signal), s: quiet()}
	done := make(chan struct{})
	go func() { defer close(done); _, _ = w.wait() }()
	t.Cleanup(func() { <-done })
	for end := time.Now().Add(2 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if live, err := c.Leases(); err == nil && len(msg.Line(live, "repo/x")) > 0 {
			break
		}
		if time.Now().After(end) {
			t.Fatal("nobody got in line")
		}
	}
	lines := myleases.Tend(c, keepMe, time.Now().Add(6*time.Minute))
	if len(lines) != 1 || !strings.Contains(lines[0], "waits for it") {
		t.Fatalf("tend: %q", lines)
	}
}

func TestLeaseThatEndedIsSaidOnceAndAReleasedOneNever(t *testing.T) {
	c := keeping(t)
	if code, _, e := run(t, "", "lease", "take", "repo/x", "--ttl", "10m"); code != 0 {
		t.Fatalf("take: %d %q", code, e)
	}
	lines := myleases.Tend(c, keepMe, time.Now().Add(11*time.Minute))
	if len(lines) != 1 || !strings.Contains(lines[0], "your lease repo/x ended") {
		t.Fatalf("tend: %q", lines)
	}
	if again := myleases.Tend(c, keepMe, time.Now().Add(12*time.Minute)); len(again) != 0 {
		t.Errorf("said twice: %q", again)
	}
	if code, _, e := run(t, "", "lease", "take", "repo/y", "--ttl", "10m"); code != 0 {
		t.Fatalf("take: %d %q", code, e)
	}
	if code, _, e := run(t, "", "lease", "release", "repo/y"); code != 0 {
		t.Fatalf("release: %d %q", code, e)
	}
	if myleases.Due(keepMe, time.Now().Add(time.Hour)) {
		t.Error("a released lease is still noted")
	}
}

func TestAnyCommandOfAnAgentSessionTendsItsLeases(t *testing.T) {
	keeping(t)
	if code, _, e := run(t, "", "lease", "take", "repo/x", "--ttl", "10m"); code != 0 {
		t.Fatalf("take: %d %q", code, e)
	}
	noteSet(t, "until", time.Now().Add(-time.Minute))
	t.Setenv("AIVOICEBUS_AGENT", "claude.keeper")
	code, out, e := run(t, "", "whoami")
	if code != 0 || !strings.Contains(e, "your lease repo/x ended") || strings.Contains(out, "lease") {
		t.Errorf("code=%d out=%q err=%q", code, out, e)
	}
}
