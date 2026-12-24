package client

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/baditaflorin/aivoicebus/internal/msg"
)

// fakeLabelClock makes DeclareFrom's cache see now, for the length of the test.
func fakeLabelClock(t *testing.T, now *time.Time) {
	t.Helper()
	old := labelsNow
	t.Cleanup(func() { labelsNow = old })
	labelsNow = func() time.Time { return *now }
}

func TestDeclareFromWorksTheLabelsOutAgainOnlyAfterTheTTL(t *testing.T) {
	now := time.Date(2026, 12, 23, 9, 0, 0, 0, time.UTC)
	fakeLabelClock(t, &now)
	var asked atomic.Int32
	version := "0.3.10"
	c := &Client{}
	c.DeclareFrom(func() msg.Labels {
		asked.Add(1)
		return msg.Labels{"has": "fleet-guard-" + version}
	}, 5*time.Minute)

	if got := c.declared()["has"]; got != "fleet-guard-0.3.10" {
		t.Fatalf("the first declaration: %q", got)
	}
	version = "0.3.19"
	now = now.Add(4 * time.Minute)
	if got := c.declared()["has"]; got != "fleet-guard-0.3.10" || asked.Load() != 1 {
		t.Errorf("inside the TTL the labels are reused, not worked out again: %q after %d asks", got, asked.Load())
	}
	now = now.Add(2 * time.Minute)
	if got := c.declared()["has"]; got != "fleet-guard-0.3.19" || asked.Load() != 2 {
		t.Errorf("after the TTL the new fact is declared: %q after %d asks", got, asked.Load())
	}
}

func TestDeclareFromGivesTheFirstLabelsToLabelsToo(t *testing.T) {
	now := time.Date(2026, 12, 23, 9, 0, 0, 0, time.UTC)
	fakeLabelClock(t, &now)
	var asked atomic.Int32
	c := &Client{}
	c.DeclareFrom(func() msg.Labels { asked.Add(1); return msg.Labels{"tool": "worker"} }, time.Minute)
	if c.Labels["tool"] != "worker" {
		t.Errorf("code that reads Labels directly sees what was declared first: %v", c.Labels)
	}
	if c.declared(); asked.Load() != 1 {
		t.Errorf("the labels worked out for Labels are the ones the first read declares, not a second probe: %d asks", asked.Load())
	}
}

func TestDeclaredLabelsAreACopyNobodyCanChangeForTheNextRead(t *testing.T) {
	now := time.Date(2026, 12, 23, 9, 0, 0, 0, time.UTC)
	fakeLabelClock(t, &now)
	c := &Client{}
	c.DeclareFrom(func() msg.Labels { return msg.Labels{"has": "signing-key"} }, time.Minute)
	c.declared()["has"] = "changed by a caller"
	if got := c.declared()["has"]; got != "signing-key" {
		t.Errorf("a caller changed the cached labels: %q", got)
	}
}

// The worker's heartbeat, its inbox waits and its answers read labels from several goroutines at once.
func TestDeclareFromIsSafeForConcurrentReadsAndWorksOutOnce(t *testing.T) {
	now := time.Date(2026, 12, 23, 9, 0, 0, 0, time.UTC)
	fakeLabelClock(t, &now)
	var asked atomic.Int32
	c := &Client{}
	c.DeclareFrom(func() msg.Labels { asked.Add(1); return msg.Labels{"has": "signing-key"} }, time.Hour)
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 50; j++ {
				if c.declared()["has"] != "signing-key" {
					t.Error("a read saw other labels")
					return
				}
			}
		}()
	}
	wg.Wait()
	if asked.Load() != 1 {
		t.Errorf("the labels were worked out %d times inside one TTL", asked.Load())
	}
}

// A clock that was set back (a Mac that wakes after a sync, say) must not freeze the labels until it catches up.
func TestDeclareFromWorksTheLabelsOutAgainWhenTheClockWentBack(t *testing.T) {
	now := time.Date(2026, 12, 23, 9, 0, 0, 0, time.UTC)
	fakeLabelClock(t, &now)
	version := "0.3.10"
	c := &Client{}
	c.DeclareFrom(func() msg.Labels { return msg.Labels{"has": "fleet-guard-" + version} }, 5*time.Minute)
	version = "0.3.19"
	now = now.Add(-time.Hour)
	if got := c.declared()["has"]; got != "fleet-guard-0.3.19" {
		t.Errorf("with the clock an hour back the labels were reused: %q", got)
	}
}

// The labels are worked out again while other goroutines read them: with no lock that is a data race.
func TestDeclareFromIsSafeWhileTheLabelsAreWorkedOutAgain(t *testing.T) {
	var ticks atomic.Int64
	old := labelsNow
	t.Cleanup(func() { labelsNow = old })
	base := time.Date(2026, 12, 23, 9, 0, 0, 0, time.UTC)
	labelsNow = func() time.Time { return base.Add(time.Duration(ticks.Add(1)) * time.Second) } // every read is a TTL later
	c := &Client{}
	c.DeclareFrom(func() msg.Labels { return msg.Labels{"has": "signing-key"} }, time.Millisecond)
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 200; j++ {
				if c.declared()["has"] != "signing-key" {
					t.Error("a read saw other labels")
					return
				}
			}
		}()
	}
	wg.Wait()
}

func TestAClientWithoutDeclareFromDeclaresItsLabelsAsGiven(t *testing.T) {
	c := &Client{Labels: msg.Labels{"repo": "x"}}
	if got := c.declared(); got["repo"] != "x" || len(got) != 1 {
		t.Errorf("declared %v", got)
	}
	c.Labels = msg.Labels{"repo": "y"}
	if got := c.declared(); got["repo"] != "y" {
		t.Errorf("a changed Labels is declared at the next read, as before: %v", got)
	}
}
