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

// Only an end that answers the task closes it. One further down the chain (the sender telling the agent to
// ask its user, or `thread --close-stale`, which answers the last message) says something about that reply.
func TestAnEndUnderAReplyLeavesTheStuckNotice(t *testing.T) {
	for name, from := range map[string]string{"by the task's sender": stuckSender, "by a bystander": "air/codex.b2"} {
		t.Run(name, func(t *testing.T) {
			b := newStuckBoard(t)
			p := b.say(stuckAgent, msg.KindProgress, msg.StuckPrefix+"the build host refuses my key")
			b.send(msg.Message{From: from, To: stuckAgent, Re: p.ID, Thread: b.task.Thread, Kind: msg.KindEnd, Body: "ask your user"})
			if !b.waits(b.notice.ID) {
				t.Error("the task is not closed: the person is still needed")
			}
		})
	}
}

func TestAStuckNoticeAboutAReplacedTask(t *testing.T) {
	for name, keyed := range map[string]bool{"superseded": false, "keyed": true} {
		board := func(t *testing.T) (*stuckBoard, msg.Wants) {
			b := newStuckBoard(t)
			if !keyed {
				return b, msg.Wants{Supersedes: b.task.ID}
			}
			b.task = b.replacementOf("collect", msg.Wants{Key: "history"})
			b.say(stuckAgent, msg.KindClaim, "on it")
			b.notice = b.send(b.noticeOf("the build host refuses my key"))
			return b, msg.Wants{Key: "history"}
		}
		t.Run(name+" after the notice", func(t *testing.T) {
			b, w := board(t)
			b.replacementOf("collect it again", w)
			if b.waits(b.notice.ID) {
				t.Error("the task it waited for was replaced: nobody needs the person for it")
			}
		})
		t.Run(name+" before the notice", func(t *testing.T) {
			b, w := board(t)
			b.replacementOf("collect it again", w)
			late := b.send(b.noticeOf("still refused"))
			b.now = b.now.Add(time.Minute) // the person reads later than the agent wrote
			if !b.waits(late.ID) {
				t.Error("said after the task was replaced: the person must see it at least once")
			}
			b.send(msg.Message{From: stuckSender, To: stuckAgent, Re: b.task.ID, Thread: b.task.Thread, Kind: msg.KindEnd, Body: "stop"})
			if b.waits(late.ID) {
				t.Error("the sender closed the task after the notice")
			}
		})
	}
}

// An agent that waits for its person is silent by nature: silence says nothing about whether the person
// still has something to do.
func TestSilenceDoesNotClearAStuckNoticeThatWaitsForThePerson(t *testing.T) {
	b := newStuckBoard(t)
	bare := b.send(msg.Message{From: stuckAgent, To: stuckPerson, Body: msg.StuckPrefix + "waiting for a yes on the deploy"})
	b.now = b.now.Add(48 * time.Hour) // past any silence rule, short of the 3 days a message to a person lives
	if !b.waits(bare.ID) || !b.waits(b.notice.ID) {
		t.Error("nothing was done, answered or withdrawn: the person must still see it")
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
		"closed by its sender": func(t *testing.T, s *Store, task, _, _ msg.Message) {
			send(t, s, msg.Message{From: task.From, To: "lap", Re: task.ID, Thread: task.Thread, Kind: msg.KindEnd, Body: "not needed"})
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

// expiredLines counts the "it expired and nobody took it" lines the person is shown for task.
func expiredLines(s *Store, task msg.Message) (n int) {
	for _, m := range s.Peek("lap/human") {
		if msg.IsExpiredLapse(m) && m.Re == task.ID {
			n++
		}
	}
	return n
}

func expire(t *testing.T, clock *time.Time, task msg.Message) {
	t.Helper()
	exp, ok := task.ExpiresAt()
	if !ok {
		t.Fatal("a task to a machine expires")
	}
	*clock = exp.Add(time.Minute)
}

// An "ok, thanks" under a decline, or anybody's but the person's end under the note, closes no task: the
// person goes on being told, and is told when it expires.
func TestAnEndUnderAReplyDoesNotQuietTheNobodyTookItNotice(t *testing.T) {
	for name, under := range map[string]func(t *testing.T, s *Store, task, decl, told msg.Message){
		"ok thanks under the decline": func(t *testing.T, s *Store, task, decl, _ msg.Message) {
			send(t, s, msg.Message{From: task.From, To: decl.From, Re: decl.ID, Thread: task.Thread, Kind: msg.KindEnd, Body: "ok, thanks"})
		},
		"the sender ends under the note": func(t *testing.T, s *Store, task, _, told msg.Message) {
			send(t, s, msg.Message{From: task.From, To: "lap/human", Re: told.ID, Thread: task.Thread, Kind: msg.KindEnd, Body: "ok, thanks"})
		},
		"the person takes their end back": func(t *testing.T, s *Store, task, _, told msg.Message) {
			e := send(t, s, msg.Message{From: "lap/human", To: task.From, Re: told.ID, Thread: task.Thread, Kind: msg.KindEnd, Body: "leave it"})
			if _, err := s.Retract(e.ID, "lap/human", false); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			s, clock, task, decl, told := untaken(t)
			under(t, s, task, decl, told)
			if !inboxHas(s, "lap/human", told.ID) {
				t.Error("the task is still offered: the person is no longer told nobody took it")
			}
			expire(t, clock, task)
			if expiredLines(s, task) != 1 {
				t.Errorf("it expired and nobody is told: %+v", s.Peek("lap/human"))
			}
		})
	}
}

// The person's own end on the note is their word that they are done hearing of it.
func TestThePersonWhoEndedTheNoteIsNotToldItExpired(t *testing.T) {
	s, clock, task, _, told := untaken(t)
	send(t, s, msg.Message{From: "lap/human", To: task.From, Re: told.ID, Thread: task.Thread, Kind: msg.KindEnd, Body: "leave it"})
	expire(t, clock, task)
	if n := expiredLines(s, task); n != 0 {
		t.Errorf("they ended the note: %d line(s)", n)
	}
}
