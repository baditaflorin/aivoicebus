package store

import (
	"testing"
	"time"

	"github.com/baditaflorin/aivoicebus/internal/msg"
)

const (
	stuckAgent  = "air/claude.a1"
	stuckSender = "desk/claude.s1"
	stuckPerson = "air/human"
)

// stuckBoard is a board where stuckAgent took a task and said it is stuck on it. Every send is a
// second after the one before it.
type stuckBoard struct {
	t      *testing.T
	s      *Store
	now    time.Time
	task   msg.Message
	notice msg.Message
}

func newStuckBoard(t *testing.T) *stuckBoard {
	t.Helper()
	b := &stuckBoard{t: t, now: time.Date(2026, 12, 22, 1, 0, 0, 0, time.UTC)}
	s, err := Open(t.TempDir(), "n1", WithClock(func() time.Time { return b.now }))
	if err != nil {
		t.Fatal(err)
	}
	b.s = s
	b.task = b.send(msg.Message{From: stuckSender, To: "air", Kind: msg.KindTask, Body: "collect the agent history"})
	b.say(stuckAgent, msg.KindClaim, "on it")
	b.notice = b.send(b.noticeOf("the build host refuses my key"))
	return b
}

func (b *stuckBoard) send(m msg.Message) msg.Message {
	b.t.Helper()
	b.now = b.now.Add(time.Second)
	out, err := b.s.Send(m)
	if err != nil {
		b.t.Fatal(err)
	}
	return out
}

// replacementOf sends a task from the sender with a key or supersedes line.
func (b *stuckBoard) replacementOf(body string, w msg.Wants) msg.Message {
	return b.send(msg.Message{From: stuckSender, To: "air", Kind: msg.KindTask, Body: msg.AppendWants(body, w)})
}

// say is a message in the task's thread.
func (b *stuckBoard) say(from, kind, body string) msg.Message {
	return b.send(msg.Message{From: from, To: stuckSender, Re: b.task.ID, Thread: b.task.Thread, Kind: kind, Body: body})
}

// noticeOf is the person's copy of a stuck call about the task, as tasks.SendStuck writes it.
func (b *stuckBoard) noticeOf(reason string) msg.Message {
	return msg.Message{From: stuckAgent, To: stuckPerson, Prio: msg.PrioUrgent,
		Body: msg.StuckPrefix + reason + msg.StuckWhere("task", b.task.ID, b.task.Thread)}
}

// waits is whether the person is still handed the notice, by their own read and by a look for them.
func (b *stuckBoard) waits(id string) bool {
	b.t.Helper()
	look := false
	for _, m := range b.s.Peek(stuckPerson) {
		look = look || m.ID == id
	}
	if own := inboxHas(b.s, stuckPerson, id); own != look {
		b.t.Fatalf("the inbox (%v) and the look for the person (%v) disagree", own, look)
	}
	return look
}

func TestAStuckNoticeGoesWhenItsSenderAnswersOrEndsTheThread(t *testing.T) {
	for _, kind := range []string{msg.KindAnswer, msg.KindEnd} {
		t.Run(kind, func(t *testing.T) {
			b := newStuckBoard(t)
			if !b.waits(b.notice.ID) {
				t.Fatal("the person is told while the agent is stuck")
			}
			b.say(stuckAgent, kind, "DONE: the key was rotated, the history is collected")
			if b.waits(b.notice.ID) {
				t.Error("the agent moved on: the notice is old news")
			}
			all := false
			for _, m := range b.s.Inbox(stuckPerson, true) {
				all = all || m.ID == b.notice.ID
			}
			if !all {
				t.Error("--all still lists it")
			}
			if th := b.s.Thread(b.notice.ID); len(th) != 1 || th[0].Body != b.notice.Body {
				t.Errorf("a thread still reads it: %+v", th)
			}
		})
	}
}

func TestWhatDoesNotClearAStuckNotice(t *testing.T) {
	for name, after := range map[string]func(b *stuckBoard){
		"progress":      func(b *stuckBoard) { b.say(stuckAgent, msg.KindProgress, "still waiting for the key") },
		"another stuck": func(b *stuckBoard) { b.say(stuckAgent, msg.KindProgress, msg.StuckPrefix+"now the disk is full") },
		"a ready state": func(b *stuckBoard) { b.say(stuckAgent, msg.KindProgress, msg.StateBody(msg.StateReady, "")) },
		"a plain reply": func(b *stuckBoard) { b.say(stuckAgent, "", "I will try again in the morning") },
		"an answer that says stuck": func(b *stuckBoard) {
			b.say(stuckAgent, msg.KindAnswer, msg.StuckPrefix+"I cannot finish this")
		},
		"the other side's answer": func(b *stuckBoard) { b.say(stuckSender, msg.KindAnswer, "use the second key") },
		"another session's answer": func(b *stuckBoard) {
			b.say("air/codex.b2", msg.KindAnswer, "I did the other half")
		},
		"an answer in another thread": func(b *stuckBoard) {
			q := b.send(msg.Message{From: stuckSender, To: stuckAgent, Kind: msg.KindQuestion, Body: "which release runs there?"})
			b.send(msg.Message{From: stuckAgent, To: stuckSender, Re: q.ID, Thread: q.Thread, Kind: msg.KindAnswer, Body: "0.24.0 runs there"})
		},
	} {
		t.Run(name, func(t *testing.T) {
			b := newStuckBoard(t)
			after(b)
			if !b.waits(b.notice.ID) {
				t.Error("the agent may still be stuck: the person must still see it")
			}
		})
	}
}

// Only what the sender says AFTER the notice says it moved on: an agent that answered and then got
// stuck again in the same thread is stuck.
func TestAnEarlierAnswerDoesNotClearAStuckNotice(t *testing.T) {
	b := newStuckBoard(t)
	b.say(stuckAgent, msg.KindAnswer, "the first half is done")
	again := b.send(b.noticeOf("the second half needs a password"))
	if !b.waits(again.ID) {
		t.Error("a notice written after the answer still waits")
	}
	if b.waits(b.notice.ID) {
		t.Error("the one written before it does not")
	}
}

func TestAWithdrawnAnswerDoesNotClearAStuckNotice(t *testing.T) {
	b := newStuckBoard(t)
	a := b.say(stuckAgent, msg.KindAnswer, "DONE: collected")
	if _, err := b.s.Retract(a.ID, stuckAgent, false); err != nil {
		t.Fatal(err)
	}
	if !b.waits(b.notice.ID) {
		t.Error("the answer was taken back, so the agent has not said it moved on")
	}
}

// A notice that names no conversation, and what must be answered, stay whatever the sender says.
func TestWhatAStuckNoticeRuleNeverClears(t *testing.T) {
	b := newStuckBoard(t)
	bare := b.send(msg.Message{From: stuckAgent, To: stuckPerson, Body: msg.StuckPrefix + "the build host is down"})
	asked := b.send(msg.Message{From: stuckAgent, To: stuckPerson,
		Body: msg.ApprovalTag + " run it?" + msg.StuckWhere("task", b.task.ID, b.task.Thread)})
	b.say(stuckAgent, msg.KindEnd, "finished, closing")
	b.send(msg.Message{From: stuckAgent, To: stuckSender, Re: bare.ID, Thread: bare.Thread, Kind: msg.KindAnswer, Body: "it came back"})
	for _, id := range []string{bare.ID, asked.ID} {
		if !b.waits(id) {
			t.Errorf("%s must still wait for the person", id)
		}
	}
}

// The rule is judged when mail is read, so a node that hears the answer before the notice, or starts
// again, says the same.
func TestAClearedStuckNoticeStaysClearedAfterARestartAndInAnyOrder(t *testing.T) {
	dir := t.TempDir()
	a, err := Open(dir, "n1")
	if err != nil {
		t.Fatal(err)
	}
	c, err := Open(t.TempDir(), "n2")
	if err != nil {
		t.Fatal(err)
	}
	task, err := a.Send(msg.Message{From: stuckSender, To: "air", Kind: msg.KindTask, Body: "collect the agent history"})
	if err != nil {
		t.Fatal(err)
	}
	notice, err := a.Send(msg.Message{From: stuckAgent, To: stuckPerson, Body: msg.StuckPrefix + "no key" + msg.StuckWhere("task", task.ID, task.Thread)})
	if err != nil {
		t.Fatal(err)
	}
	b, err := Open(t.TempDir(), "n3")
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(time.Millisecond)
	if _, err := b.Send(msg.Message{From: stuckAgent, To: stuckSender, Re: task.ID, Thread: task.Thread, Kind: msg.KindAnswer, Body: "done"}); err != nil {
		t.Fatal(err)
	}
	for _, from := range []*Store{b, a} {
		if _, err := c.Merge(from.Since(nil, 100)); err != nil {
			t.Fatal(err)
		}
	}
	if inboxHas(c, stuckPerson, notice.ID) {
		t.Error("the node that heard the answer first still hands the notice out")
	}
	if _, err := a.Merge(b.Since(nil, 100)); err != nil {
		t.Fatal(err)
	}
	again, err := Open(dir, "n1")
	if err != nil {
		t.Fatal(err)
	}
	if inboxHas(again, stuckPerson, notice.ID) {
		t.Error("cleared before the restart, handed out after it")
	}
}
