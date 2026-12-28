package cli

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/baditaflorin/aivoicebus/internal/client"
	"github.com/baditaflorin/aivoicebus/internal/msg"
	"github.com/baditaflorin/aivoicebus/internal/tasks"
	"github.com/baditaflorin/aivoicebus/internal/worker"
)

// phone is a notify URL that records what is posted to it.
func phone(t *testing.T) func() []string {
	t.Helper()
	var mu sync.Mutex
	var posts []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		posts = append(posts, r.Header.Get("Title")+"\n"+string(b))
		mu.Unlock()
	}))
	t.Cleanup(srv.Close)
	t.Setenv("AIVOICEBUS_NOTIFY_URL", srv.URL)
	return func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), posts...)
	}
}

const peerSecret = "rotate the zebra-plan on box9" // task text: a peer's words, never on a phone

// A stuck agent's sender hears it as progress in the task's thread, and the person gets the whole
// reason in their inbox and a short summary on the phone that carries none of the task's text.
func TestStuckTellsTheSenderAndThePerson(t *testing.T) {
	mesh(t)
	posts := phone(t)
	c, _ := client.FromEnv()
	id := sendTask(t, boss, "lap", peerSecret)
	t.Setenv("AIVOICEBUS_ME", sb)
	if code, _, e := run(t, "", "claim", id); code != 0 {
		t.Fatalf("claim: %s", e)
	}
	reason := "waiting for my person's yes before I touch production; " + strings.Repeat("the long tail of the reason ", 6) + "END-OF-REASON"
	code, out, e := run(t, "", "stuck", "--re", id, reason)
	if code != 0 || !strings.Contains(out, "told "+boss) || !strings.Contains(out, "told the person") || !strings.Contains(out, "short summary went to the phone") {
		t.Fatalf("stuck: %d\n%s\n%s", code, out, e)
	}
	ms, _ := c.Thread(id)
	var side *msg.Message
	for i := range ms {
		if ms[i].Kind == msg.KindProgress && ms[i].From == sb {
			side = &ms[i]
		}
	}
	if side == nil || side.To != boss || side.Re != id || !msg.IsStuck(side.Body) || !strings.Contains(side.Body, "END-OF-REASON") {
		t.Fatalf("the sender's copy: %+v", side)
	}
	in, _ := c.Inbox(msg.HumanOf(sb), false)
	if len(in) != 1 || !msg.IsStuck(in[0].Body) || !strings.Contains(in[0].Body, "END-OF-REASON") || !strings.Contains(in[0].Body, id) || in[0].Prio != msg.PrioUrgent {
		t.Fatalf("the person's inbox: %+v", in)
	}
	p := posts()
	if len(p) != 1 || !strings.Contains(p[0], "is stuck on task "+id) || !strings.Contains(p[0], "aivoicebus answer "+in[0].ID) {
		t.Fatalf("phone: %q", p)
	}
	if strings.Contains(p[0], "zebra") || strings.Contains(p[0], "END-OF-REASON") {
		t.Errorf("the phone got more than the summary: %q", p[0])
	}
	// The person lists it and can answer it at a terminal.
	if code, out, _ := run(t, "", "answer"); code != 0 || !strings.Contains(out, in[0].ID) || !strings.Contains(out, "is stuck") {
		t.Errorf("answer lists it: %d %s", code, out)
	}
	// The sender's wait says who is stuck, not "took it".
	var b strings.Builder
	claimProgress(Streams{Err: &b})(*side)
	if !strings.Contains(b.String(), sb+" is STUCK: \"waiting for my person's yes") {
		t.Errorf("wait shows: %s", b.String())
	}
}

// Without --re only the person hears it; a reason is required; --re must be a whole id.
func TestStuckWithoutAThreadAndItsUsage(t *testing.T) {
	mesh(t)
	t.Setenv("AIVOICEBUS_ME", sb)
	c, _ := client.FromEnv()
	if code, out, e := run(t, "", "stuck", "the build host is down"); code != 0 || !strings.Contains(out, "told the person") || strings.Contains(out, "phone") {
		t.Fatalf("%d %s %s", code, out, e)
	}
	if in, _ := c.Inbox(msg.HumanOf(sb), false); len(in) != 1 {
		t.Errorf("inbox: %+v", in)
	}
	if code, _, _ := run(t, "", "stuck"); code != exitUsage {
		t.Errorf("no reason: %d", code)
	}
	if code, _, _ := run(t, "", "stuck", "--re", "abc", "x"); code != exitUsage {
		t.Errorf("short id: %d", code)
	}
	if code, _, _ := run(t, "", "stuck", "--need", "two words", "x"); code != exitUsage {
		t.Errorf("bad need: %d", code)
	}
}

// --need peer goes to a session listening now (not the person); --need WORD to one listening with
// that tool or capability, and to the person when none is.
func TestStuckNeedPeerGoesToAListeningSession(t *testing.T) {
	mesh(t)
	c, _ := client.FromEnv()
	const helper = "box/codex.l2"
	background(t, func(ctx context.Context) { // hold a read open again and again, as a session standing by does
		_, g, err := c.InboxWait(ctx, helper, 0, false, 0)
		for err == nil && ctx.Err() == nil {
			_, g, err = c.InboxWait(ctx, helper, g, true, 30*time.Second)
		}
	})
	time.Sleep(800 * time.Millisecond)
	t.Setenv("AIVOICEBUS_ME", sb)
	code, out, e := run(t, "", "stuck", "--need", "peer", "cannot reach the staging database")
	if code != 0 || !strings.Contains(out, "asked "+helper) || strings.Contains(out, "told the person") {
		t.Fatalf("peer: %d %s %s", code, out, e)
	}
	in, _ := c.Inbox(helper, false)
	if len(in) != 1 || in[0].Kind != msg.KindTask || !msg.IsStuck(in[0].Body) || !strings.Contains(in[0].Body, "staging database") {
		t.Fatalf("the helper got: %+v", in)
	}
	if h, _ := c.Inbox(msg.HumanOf(sb), false); len(h) != 0 {
		t.Errorf("the person was told too: %+v", h)
	}
	time.Sleep(1500 * time.Millisecond) // the helper's next read is held open again
	if code, out, _ := run(t, "", "stuck", "--need", "codex", "need a second pair of eyes on the diff"); code != 0 || !strings.Contains(out, "asked "+helper) {
		t.Errorf("by tool: %d %s", code, out)
	}
	code, out, e = run(t, "", "stuck", "--need", "gpu", "need a gpu for the eval")
	if code != 0 || !strings.Contains(e, "no session with gpu is listening right now: told the person instead") || !strings.Contains(out, "told the person") {
		t.Errorf("nobody with gpu: %d %s %s", code, out, e)
	}
}

// background runs f until the test ends, and the test ends only after f has returned. A goroutine
// that outlives its test reads messages under the next test's HOME, and reading pins the sender's
// machine key there: that test then sees its own messages as signed by a changed key.
func background(t *testing.T, f func(ctx context.Context)) {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); f(ctx) }()
	t.Cleanup(func() { cancel(); <-done }) // before mesh's HOME is put back (cleanups run last first)
}

// pause waits d or until ctx ends, and says whether the test is still on.
func pause(ctx context.Context, d time.Duration) bool {
	select {
	case <-ctx.Done():
		return false
	case <-time.After(d):
		return true
	}
}

// claimAs takes the next task that reaches who, as who (the env names the test's sender meanwhile),
// and returns it (ok false when none came before ctx ended).
func claimAs(ctx context.Context, c *client.Client, who string) (msg.Message, bool) {
	for pause(ctx, 100*time.Millisecond) {
		ms, _ := c.Inbox(who, false)
		for _, m := range ms {
			if m.Kind == msg.KindTask {
				if _, err := c.Send(msg.Message{ID: msg.NewID(), From: who, To: m.From, Re: m.ID, Thread: m.Thread, Kind: msg.KindClaim, Body: "on it"}); err == nil {
					_ = c.Ack(m.ID, who) // handled: the next call takes the next task
					return m, true
				}
			}
		}
	}
	return msg.Message{}, false
}

// Each of these tests names its own machines, so that nothing another test pinned can collide.

// A task taken and then silent for --quiet-after is reported once to the waiting sender, at that
// time and not when a long wait ends: here the answer comes 5s after the claim, long before the
// 30s wait would end, and the alert (due 2s after the claim) is already out.
func TestAWaitSaysOnceWhenATakenTaskGoesSilent(t *testing.T) {
	const taker = "qa-lap/claude.q1"
	mesh(t)
	present(t, taker)
	c, _ := client.FromEnv()
	background(t, func(ctx context.Context) {
		if m, ok := claimAs(ctx, c, taker); ok && pause(ctx, 5*time.Second) {
			c.Send(msg.Message{ID: msg.NewID(), From: taker, To: boss, Re: m.ID, Thread: m.Thread, Kind: msg.KindAnswer, Body: "late but done"})
		}
		// Without an answer the one alert is all (the second task below).
		claimAs(ctx, c, taker)
	})
	t.Setenv("AIVOICEBUS_ME", boss)
	code, out, e := run(t, "", "task", "qa-lap", "silent one", "--wait-reply", "30s", "--quiet-after", "2s")
	if code != 0 || !strings.Contains(out, "late but done") || strings.Count(e, "has been silent since") != 1 || !strings.Contains(e, "was taken by "+taker) {
		t.Fatalf("%d\n%s\n%s", code, out, e)
	}
	code, _, e = run(t, "", "task", "qa-lap", "silent two", "--wait-reply", "7s", "--quiet-after", "2s")
	if code != exitTimeout || strings.Count(e, "has been silent since") != 1 {
		t.Fatalf("%d\n%s", code, e)
	}
}

// Heartbeats reset the waiting sender's quiet timer. Script the wait windows and
// advance its local arrival clock together so a busy CI worker cannot fabricate a
// genuine silence interval just by descheduling the fixture's heartbeat sender.
func TestHeartbeatsKeepATakenTaskFromLookingSilent(t *testing.T) {
	const taker = "qb-lap/claude.q2"
	mesh(t)
	present(t, taker)
	start := time.Now()
	now := start
	rounds, heartbeats := 0, 0
	oldNow, oldWait := replyWaitNow, replyWaitFor
	t.Cleanup(func() { replyWaitNow, replyWaitFor = oldNow, oldWait })
	replyWaitNow = func() time.Time { return now }
	replyWaitFor = func(c *client.Client, me string, f tasks.Filter, window, _ time.Duration) ([]msg.Message, error) {
		t.Helper()
		if me != boss || f.Thread == "" || f.Progress == nil {
			t.Fatal("task reply wait did not request its thread and progress callback")
		}
		send := func(kind, body string) msg.Message {
			t.Helper()
			m, err := c.Send(msg.Message{ID: msg.NewID(), From: taker, To: boss, Re: f.Thread, Thread: f.Thread, Kind: kind, Body: body})
			if err != nil {
				t.Fatal(err)
			}
			return m
		}
		beat := func(second int) {
			now = start.Add(time.Duration(second) * time.Second)
			heartbeats++
			m := send(msg.KindProgress, fmt.Sprintf("still on it %d", heartbeats))
			f.Progress(m)
			if err := c.AckVia(m.ID, me, msg.ViaCLI, 0); err != nil {
				t.Fatal(err)
			}
		}
		rounds++
		switch rounds {
		case 1:
			if window != 4*time.Second {
				t.Fatalf("initial quiet window: got %s, want 4s", window)
			}
			claim := send(msg.KindClaim, "on it")
			f.Progress(claim)
			if err := c.AckVia(claim.ID, me, msg.ViaCLI, 0); err != nil {
				t.Fatal(err)
			}
			for _, second := range []int{1, 2, 3} {
				beat(second)
			}
			now = start.Add(4 * time.Second)
			return nil, tasks.ErrTimeout
		case 2:
			if window != 3*time.Second {
				t.Fatalf("heartbeat did not reset the quiet window: got %s, want 3s", window)
			}
			for _, second := range []int{5, 6} {
				beat(second)
			}
			now = start.Add(7 * time.Second)
			return nil, tasks.ErrTimeout
		case 3:
			if window != 3*time.Second {
				t.Fatalf("second heartbeat did not reset the quiet window: got %s, want 3s", window)
			}
			beat(8)
			now = start.Add(9 * time.Second)
			return []msg.Message{send(msg.KindAnswer, "done after the heartbeats")}, nil
		default:
			t.Fatalf("unexpected extra reply wait after the scripted answer: %d", rounds)
			return nil, tasks.ErrTimeout
		}
	}
	t.Setenv("AIVOICEBUS_ME", boss)
	code, out, e := run(t, "", "task", "qb-lap", "busy one", "--wait-reply", "20s", "--quiet-after", "4s")
	if code != 0 || !strings.Contains(out, "done after the heartbeats") || strings.Contains(e, "has been silent since") || strings.Count(e, "still on it") != 6 || rounds != 3 || heartbeats != 6 {
		t.Fatalf("%d, waits=%d, heartbeats=%d\n%s\n%s", code, rounds, heartbeats, out, e)
	}
}

// With --fallback, a task taken and then silent moves on to the next machine, which answers.
func TestASilentTaskMovesOnToTheFallback(t *testing.T) {
	const taker, helper = "qc-lap/claude.q3", "qc-desk2/claude.q7"
	mesh(t)
	present(t, taker)
	c, _ := client.FromEnv()
	background(t, func(ctx context.Context) { claimAs(ctx, c, taker) })
	background(t, func(ctx context.Context) {
		for pause(ctx, 100*time.Millisecond) {
			ms, _ := c.Inbox(helper, false)
			for _, m := range ms {
				if m.Kind == msg.KindTask {
					c.Send(msg.Message{ID: msg.NewID(), From: helper, To: m.From, Re: m.ID, Thread: m.Thread, Kind: msg.KindAnswer, Body: "done on desk2"})
					return
				}
			}
		}
	})
	t.Setenv("AIVOICEBUS_ME", boss)
	code, out, e := run(t, "", "task", "qc-lap", "build the site", "--wait-reply", "30s", "--claim-within", "5s", "--quiet-after", "2s", "--fallback", "qc-desk2")
	if code != 0 || !strings.Contains(out, "done on desk2") || strings.Count(e, "has been silent since") != 1 || !strings.Contains(e, "said nothing for 2s: took") ||
		strings.Contains(e, "nobody took it") { // it was taken: a window that ends to look at the quiet timer is not --claim-within running out

		t.Fatalf("%d\n%s\n%s", code, out, e)
	}
	first, _ := sentID(t, out)
	if ms, _ := c.Thread(first); len(ms) == 0 || ms[0].Retracted == nil {
		t.Errorf("the silent task was not taken back")
	}
	if code, _, _ := run(t, "", "task", "qc-lap", "x", "--quiet-after", "-1s", "--wait-reply", "1m"); code != exitUsage {
		t.Errorf("negative --quiet-after: %d", code)
	}
}

// watch alerts once on a task taken and then silent, never on one with recent progress or an
// answer, and the alert names ids and sessions only.
func TestWatchAlertsOnceOnATakenSilentTask(t *testing.T) {
	mesh(t)
	posts := phone(t)
	c, _ := client.FromEnv()
	silent := sendTask(t, boss, "lap", peerSecret)
	busy := sendTask(t, boss, "lap", "busy task text")
	done := sendTask(t, boss, "lap", "answered task text")
	t.Setenv("AIVOICEBUS_ME", sa)
	for _, id := range []string{silent, busy, done} {
		if code, _, e := run(t, "", "claim", "--settle", "0s", id); code != 0 {
			t.Fatalf("claim %s: %s", id, e)
		}
	}
	if code, _, e := run(t, "", "reply", "--re", done, "here it is"); code != 0 {
		t.Fatalf("answer: %s", e)
	}
	time.Sleep(2500 * time.Millisecond)
	if code, _, e := run(t, "", "progress", "--re", busy, "zebra progress words"); code != 0 {
		t.Fatalf("progress: %s", e)
	}
	t.Setenv("AIVOICEBUS_ME", boss)
	var out strings.Builder
	n, err := watchOnce(c, time.Hour, 2*time.Second, &out)
	if err != nil || n != 1 || !strings.Contains(out.String(), "task "+silent+" to lap was taken by "+sa) || !strings.Contains(out.String(), "has been silent since") {
		t.Fatalf("%d %v\n%s", n, err, out.String())
	}
	p := posts()
	if len(p) != 1 || !strings.Contains(p[0], silent) || !strings.Contains(p[0], "a task went silent") || strings.Contains(p[0], "zebra") {
		t.Errorf("notify: %q", p)
	}
	if n, _ := watchOnce(c, time.Hour, 2*time.Second, io.Discard); n != 0 {
		t.Errorf("alerted twice: %d", n)
	}
}

// The worker's heartbeat is well inside the default quiet-after, so a running task never trips it.
func TestTheWorkerHeartbeatIsInsideQuietAfter(t *testing.T) {
	if worker.HeartbeatEvery*3 > tasks.QuietAfter {
		t.Errorf("heartbeat every %s, quiet after %s", worker.HeartbeatEvery, tasks.QuietAfter)
	}
}

// The person's copy of a stuck call that names a task goes away by itself once that agent ends the
// task's conversation; while it only reports progress or says stuck again, it stays.
func TestAStuckNoticeClearsWhenTheAgentEndsTheThread(t *testing.T) {
	mesh(t)
	c, _ := client.FromEnv()
	id := sendTask(t, boss, "lap", "collect the history")
	t.Setenv("AIVOICEBUS_ME", sb)
	for _, args := range [][]string{
		{"claim", id},
		{"stuck", "--re", id, "waiting for a key"},
		{"progress", "--re", id, "still waiting for it"},
		{"stuck", "--re", id, "now the disk is full too"},
	} {
		if code, _, e := run(t, "", args...); code != 0 {
			t.Fatalf("%v: %s", args, e)
		}
	}
	if in, _ := c.Inbox(msg.HumanOf(sb), false); len(in) != 2 {
		t.Fatalf("both notices wait while the agent works: %+v", in)
	}
	if code, _, e := run(t, "", "reply", "--re", id, "--end", "DONE: the history is collected"); code != 0 {
		t.Fatalf("end: %s", e)
	}
	if in, _ := c.Inbox(msg.HumanOf(sb), false); len(in) != 0 {
		t.Errorf("still handed to the person: %+v", in)
	}
	if code, out, _ := run(t, "", "answer"); code != 0 || !strings.Contains(out, "no open questions") {
		t.Errorf("answer: %d %s", code, out)
	}
}
