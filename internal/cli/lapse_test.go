package cli

import (
	"net/http/httptest"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/baditaflorin/aivoicebus/internal/client"
	"github.com/baditaflorin/aivoicebus/internal/msg"
	"github.com/baditaflorin/aivoicebus/internal/server"
	"github.com/baditaflorin/aivoicebus/internal/store"
)

// A task that expires with nobody having taken it stays in the person's list, and `done` clears the
// line. The node judges the expiry, so the test moves the node's clock.
func TestNeedsShowsATaskThatExpiredUntakenAndDoneClearsTheLine(t *testing.T) {
	var shift atomic.Int64
	s, err := store.Open(t.TempDir(), "n1")
	if err != nil {
		t.Fatal(err)
	}
	s.SetClock(func() time.Time { return time.Now().Add(time.Duration(shift.Load())) })
	srv := httptest.NewServer(server.NewHandler(s, "tok"))
	t.Cleanup(srv.Close)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("AIVOICEBUS_URL", srv.URL)
	t.Setenv("AIVOICEBUS_TOKEN", "tok")
	asPerson(t)
	c, err := client.FromEnv()
	if err != nil {
		t.Fatal(err)
	}
	task, err := c.Send(msg.Message{ID: msg.NewID(), From: boss, To: "lap", Kind: msg.KindTask, Body: "rotate the staging certificate", TTL: 600})
	if err != nil {
		t.Fatal(err)
	}
	shift.Store(int64(20 * time.Minute)) // past its ten minutes, not yet untaken for long enough to escalate
	_, out, e := run(t, "", "needs")
	m := regexp.MustCompile(`aivoicebus done ([0-9a-f]{10})`).FindStringSubmatch(out)
	if m == nil || m[1] == task.ID || !strings.Contains(out, "expired: nobody took it") || !strings.Contains(out, "aivoicebus thread "+task.ID) {
		t.Fatalf("needs does not say the task expired untaken:\n%s\n%s", out, e)
	}
	code, out, e := run(t, "", "done", m[1])
	if code != 0 || !strings.Contains(out, "cleared the line about task "+task.ID) {
		t.Fatalf("done: %d %q %q", code, out, e)
	}
	if _, out, _ := run(t, "", "needs"); strings.Contains(out, task.ID) {
		t.Errorf("the line is still there after done:\n%s", out)
	}
}

// A decline is news that nobody has the task: --fallback must still move it on, not treat the
// decliner as the one who took it.
func TestAFallbackStillMovesATaskOnThatWasDeclined(t *testing.T) {
	mesh(t)
	present(t, sa)
	c, err := client.FromEnv()
	if err != nil {
		t.Fatal(err)
	}
	const helper = "desk2/claude.q7"
	done := make(chan struct{})
	defer func() { <-done }()
	go func() { // lap's session declines what it is offered; desk2 answers what reaches it
		defer close(done)
		declined := false
		for i := 0; i < 300; i++ {
			if !declined {
				ms, _ := c.Inbox(sa, false)
				for _, m := range ms {
					if m.Kind == msg.KindTask { // as tasks.Decline sends it, from sa: this process's identity is the sender's
						_, err := c.Send(msg.Message{ID: msg.NewID(), From: sa, To: m.From, Re: m.ID, Thread: m.Thread, Kind: msg.KindProgress, Prio: msg.PrioFYI, Body: msg.DeclineBody("busy")})
						declined = err == nil
					}
				}
			}
			ms, _ := c.Inbox(helper, false)
			for _, m := range ms {
				if m.Kind == msg.KindTask {
					_, _ = c.Send(msg.Message{ID: msg.NewID(), From: helper, To: m.From, Re: m.ID, Thread: m.Thread, Kind: msg.KindAnswer, Body: "done on desk2"})
					return
				}
			}
			time.Sleep(100 * time.Millisecond)
		}
	}()
	t.Setenv("AIVOICEBUS_ME", boss)
	code, out, e := run(t, "", "task", "lap", "build the docs", "--wait-reply", "40s", "--claim-within", "5s", "--fallback", "desk2")
	if code != 0 || !strings.Contains(out, "done on desk2") || !strings.Contains(e, "passed it on") {
		t.Fatalf("%d\n%s\n%s", code, out, e)
	}
}
