package cli

import (
	"strings"
	"testing"
	"time"

	"github.com/baditaflorin/aivoicebus/internal/client"
	"github.com/baditaflorin/aivoicebus/internal/msg"
	"github.com/baditaflorin/aivoicebus/internal/tasks"
)

// whileWaiting makes reader run each time the sender's wait starts, as a session on the other machine
// would read its mail while the sender waits.
func whileWaiting(t *testing.T, reader func(c *client.Client)) {
	t.Helper()
	old := replyWaitFor
	t.Cleanup(func() { replyWaitFor = old })
	replyWaitFor = func(c *client.Client, me string, f tasks.Filter, window, every time.Duration) ([]msg.Message, error) {
		reader(c)
		return old(c, me, f, window, every)
	}
}

func readsAt(me string) func(*client.Client) {
	return func(c *client.Client) {
		if ms, err := c.Inbox(me, false); err == nil {
			tasks.Open(c, me, ms)
		}
	}
}

// What a machine already has ends the sender's wait as an answer does: it does not run out, and
// --fallback does not give the work to another machine.
func TestAMetConditionEndsTheSendersWait(t *testing.T) {
	for name, args := range map[string][]string{
		"a task":                 {"task", "lap", "--install", "aivoicebus", "0.20.0"},
		"a task with a fallback": {"task", "lap", "--install", "aivoicebus", "0.20.0", "--fallback", "desk2", "--claim-within", "5s", "--quiet-after", "1s"},
		"a plain message":        {"send", "--to", "lap", "update aivoicebus", "--done-when", "release>=0.20.0"},
	} {
		t.Run(name, func(t *testing.T) {
			mesh(t)
			releaseIs(t, "0.30.0")
			present(t, sa)
			present(t, "desk2/claude.q7")
			whileWaiting(t, readsAt(sa))
			t.Setenv("AIVOICEBUS_ME", boss)
			code, out, e := run(t, "", append(args, "--wait-reply", "8s")...)
			if code != 0 || !strings.Contains(out, "already done there") || strings.Contains(e, "gave it to") {
				t.Fatalf("%d\n%s\n%s", code, out, e)
			}
		})
	}
}

// A machine on an older release says it as a status update: to one machine that ends the wait too.
func TestAMetNoteSaidAsProgressEndsTheWaitForOneMachine(t *testing.T) {
	mesh(t)
	present(t, sa)
	said := false
	whileWaiting(t, func(c *client.Client) {
		ms, _ := c.Inbox(sa, false)
		for _, m := range ms {
			if m.Kind == msg.KindTask && !said {
				_, err := c.Send(msg.Message{ID: msg.NewID(), From: "lap/human", To: m.From, Re: m.ID, Thread: m.Thread, Kind: msg.KindProgress, Body: msg.DoneBody(msg.DoneMetTag, tasks.AlreadyDone)})
				said = err == nil
			}
		}
	})
	t.Setenv("AIVOICEBUS_ME", boss)
	code, out, e := run(t, "", "task", "lap", "update it", "--wait-reply", "8s", "--fallback", "desk2", "--claim-within", "5s", "--quiet-after", "1s")
	if code != 0 || !strings.Contains(out, "already done there") || strings.Contains(e, "gave it to") {
		t.Fatalf("%d\n%s\n%s", code, out, e)
	}
}

// One machine of several having it finishes nothing for the others: the sender goes on waiting, and
// the task is nobody's.
func TestOneMachineOfAGroupHavingItDoesNotFinishTheTask(t *testing.T) {
	mesh(t)
	releaseIs(t, "0.30.0")
	present(t, sa)
	whileWaiting(t, readsAt(sa))
	t.Setenv("AIVOICEBUS_ME", boss)
	code, out, e := run(t, "", "task", "all", "--install", "aivoicebus", "0.20.0", "--wait-reply", "4s", "--quiet-after", "1s", "--why", "every machine needs it")
	if code != exitTimeout || !strings.Contains(e, msg.DoneMetTag) || strings.Contains(e, "has been silent") {
		t.Fatalf("%d\n%s\n%s", code, out, e)
	}
	id, _ := sentID(t, out)
	for _, m := range sentMsgs(t, id) {
		if m.Kind == msg.KindEnd || m.Kind == msg.KindAnswer {
			t.Errorf("one machine closed a task to all: %+v", m)
		}
	}
}

// The sender's own words are work a version check cannot see: the task carries no done-when then, so
// it is offered to a session instead of closing itself.
func TestInstallWithOtherWordsCarriesNoDoneWhen(t *testing.T) {
	mesh(t)
	present(t, sa)
	present(t, "desk2/claude.q7")
	t.Setenv("AIVOICEBUS_ME", boss)
	const words = "then restart the service and send me the log"
	const want = words + "\nInstall or update gh to 2.50.0 or newer."
	code, out, e := run(t, "", "task", "lap", words, "--install", "gh", "2.50.0")
	if code != 0 {
		t.Fatalf("%d %s", code, e)
	}
	id, _ := sentID(t, out)
	if got := sentMsgs(t, id)[0].Body; got != want {
		t.Errorf("body: %q", got)
	}
	if !strings.Contains(e, "no done-when") {
		t.Errorf("the sender is not told: %q", e)
	}
	// a key the sender chose stays; the done-when does not come back with it
	code, out, e = run(t, "", "task", "lap", words, "--install", "gh", "2.50.0", "--key", "mine")
	if code != 0 {
		t.Fatalf("%d %s", code, e)
	}
	id, _ = sentID(t, out)
	if got := sentMsgs(t, id)[0].Body; got != want+"\n[key: mine]" {
		t.Errorf("body with a key: %q", got)
	}
	code, out, e = run(t, "", "task", "--each", "lap,desk2", words, "--install", "gh", "2.50.0", "--json")
	if code != 0 || strings.Count(e, "no done-when") != 1 {
		t.Fatalf("%d %s", code, e)
	}
	var sent int
	for _, line := range strings.Split(e, "\n") {
		if f := strings.Fields(line); len(f) == 4 && f[0] == "sent" {
			sent++
			if got := sentMsgs(t, f[1])[0].Body; strings.Contains(got, "[done-when:") || !strings.Contains(got, words) {
				t.Errorf("--each: %q", got)
			}
		}
	}
	if sent != 2 {
		t.Errorf("--each: %q %q", out, e)
	}
}
