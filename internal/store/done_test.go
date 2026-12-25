package store

import (
	"testing"
	"time"

	"github.com/baditaflorin/aivoicebus/internal/msg"
)

func TestAStuckNoticeGoesOnceItsTaskIsDoneOrWithdrawn(t *testing.T) {
	for name, after := range map[string]func(b *stuckBoard){
		"the sender ends it": func(b *stuckBoard) { b.say(stuckSender, msg.KindEnd, "already done: by hand") },
		"a done state":       func(b *stuckBoard) { b.say(stuckAgent, msg.KindProgress, msg.StateBody(msg.StateDone, "")) },
		"another ends it":    func(b *stuckBoard) { b.say("air/codex.b2", msg.KindEnd, "already done: it is merged") },
		"an end under a reply": func(b *stuckBoard) {
			p := b.say(stuckSender, msg.KindProgress, "never mind, it is sorted")
			b.send(msg.Message{From: stuckSender, To: stuckAgent, Re: p.ID, Thread: b.task.Thread, Kind: msg.KindEnd, Body: "closing"})
		},
		"the sender takes it back": func(b *stuckBoard) {
			b.now = b.now.Add(time.Second)
			if _, err := b.s.Retract(b.task.ID, stuckSender, false); err != nil {
				b.t.Fatal(err)
			}
		},
		"the person settles it": func(b *stuckBoard) {
			b.now = b.now.Add(time.Second)
			if err := b.s.Settle(b.task.ID, stuckPerson); err != nil {
				b.t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			b := newStuckBoard(t)
			after(b)
			if b.waits(b.notice.ID) {
				t.Error("the task is done: nobody needs the person for it")
			}
		})
	}
}

func TestAnEndThatAnswersAnotherTaskOfTheThreadLeavesTheNotice(t *testing.T) {
	b := newStuckBoard(t)
	second := b.send(msg.Message{From: stuckSender, To: "air", Re: b.task.ID, Thread: b.task.Thread, Kind: msg.KindTask, Body: "then clean up"})
	b.send(msg.Message{From: stuckSender, To: "air", Re: second.ID, Thread: b.task.Thread, Kind: msg.KindEnd, Body: "no clean-up needed"})
	if !b.waits(b.notice.ID) {
		t.Error("the end was for the second task: the first is still stuck")
	}
}

func TestAStuckNoticeGoesWithAnAgentNotHeardFromAndComesBack(t *testing.T) {
	b := newStuckBoard(t)
	bare := b.send(msg.Message{From: stuckAgent, To: stuckPerson, Body: msg.StuckPrefix + "the build host is down"})
	b.now = b.now.Add(msg.StuckSenderQuiet - time.Minute)
	if !b.waits(bare.ID) || !b.waits(b.notice.ID) {
		t.Fatal("an agent that waits for its person is quiet for a while: the notice stays")
	}
	b.now = b.now.Add(2 * time.Minute)
	if b.waits(bare.ID) || b.waits(b.notice.ID) {
		t.Error("nobody has heard from the agent for a day: nobody is there to help")
	}
	b.s.Inbox(stuckAgent, false) // it reads again
	if !b.waits(bare.ID) {
		t.Error("the agent is back and nothing says it moved on")
	}
}

// untaken is a task to a machine that one session read and passed on, so that the person was told.
func untaken(t *testing.T) (s *Store, clock *time.Time, task, decl, told msg.Message) {
	t.Helper()
	s, clock = retractStore(t)
	const a = "lap/claude.a1"
	s.InboxFor(a, false, nil)
	task = offerTask(t, s, "lap")
	offered(s, a, task.ID)
	decl = decline(t, s, a, task, "busy")
	var err error
	told, err = s.Send(msg.Message{ID: msg.EscalationID(task.ID), From: a, To: "lap/human", Re: task.ID, Thread: task.Thread,
		Body: msg.PersonTag + " Nobody took task " + task.ID})
	if err != nil {
		t.Fatal(err)
	}
	if !inboxHas(s, "lap/human", told.ID) {
		t.Fatal("the person is told while the task is nobody's")
	}
	*clock = clock.Add(time.Minute)
	return s, clock, task, decl, told
}

func TestTheNobodyTookItNoticeGoesOnceTheTaskIsDone(t *testing.T) {
	for name, after := range map[string]func(t *testing.T, s *Store, task, decl, told msg.Message){
		"ended under the decline": func(t *testing.T, s *Store, task, decl, _ msg.Message) {
			send(t, s, msg.Message{From: task.From, To: decl.From, Re: decl.ID, Thread: task.Thread, Kind: msg.KindEnd, Body: "already done"})
		},
		"ended under the note to the person": func(t *testing.T, s *Store, task, _, told msg.Message) {
			send(t, s, msg.Message{From: "lap/human", To: task.From, Re: told.ID, Thread: task.Thread, Kind: msg.KindEnd, Body: "already done"})
		},
		"settled by the person": func(t *testing.T, s *Store, task, _, _ msg.Message) {
			if err := s.Settle(task.ID, "lap/human"); err != nil {
				t.Fatal(err)
			}
		},
		"claimed and ended": func(t *testing.T, s *Store, task, _, _ msg.Message) {
			send(t, s, msg.Message{From: "lap/claude.b2", To: task.From, Re: task.ID, Thread: task.Thread, Kind: msg.KindClaim, Body: "mine"})
			send(t, s, msg.Message{From: "lap/claude.b2", To: task.From, Re: task.ID, Thread: task.Thread, Kind: msg.KindEnd, Body: "done"})
		},
	} {
		t.Run(name, func(t *testing.T) {
			s, _, task, decl, told := untaken(t)
			after(t, s, task, decl, told)
			if inboxHas(s, "lap/human", told.ID) {
				t.Error("the task is done: the person is still told nobody took it")
			}
		})
	}
}

func send(t *testing.T, s *Store, m msg.Message) msg.Message {
	t.Helper()
	out, err := s.Send(m)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestTheExpiredUntakenLineGoesWhenTheTaskWasEndedUnderAReply(t *testing.T) {
	s, clock, task, decl, _ := untaken(t)
	lapses := func() (n int) {
		for _, m := range s.Peek("lap/human") {
			if msg.IsExpiredLapse(m) && m.Re == task.ID {
				n++
			}
		}
		return n
	}
	exp, ok := task.ExpiresAt()
	if !ok {
		t.Fatal("a task to a machine expires")
	}
	*clock = exp.Add(time.Minute)
	if lapses() != 1 {
		t.Fatalf("the person is told it expired: %+v", s.Peek("lap/human"))
	}
	send(t, s, msg.Message{From: task.From, To: decl.From, Re: decl.ID, Thread: task.Thread, Kind: msg.KindEnd, Body: "already done"})
	if lapses() != 0 {
		t.Error("it was done after all: the line is old news")
	}
}
