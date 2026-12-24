package store

import (
	"testing"
	"time"

	"github.com/baditaflorin/aivoicebus/internal/msg"
)

// end sends by's [end] answering message re in the task's thread.
func end(t *testing.T, s *Store, by, to, re string, task msg.Message) msg.Message {
	t.Helper()
	m, err := s.Send(msg.Message{From: by, To: to, Re: re, Thread: task.Thread, Kind: msg.KindEnd, Body: "done, nothing else run"})
	if err != nil {
		t.Fatal(err)
	}
	return m
}

// The case seen on 2026-12-24 (thread 150dccf5ad): a session that had passed the task on did it later,
// when its user said yes, and reported it with `reply --end` without claiming it. The task was then
// offered round for another ten hours, and claimed again.
func TestATaskAnsweredWithAnEndIsOfferedToNoSession(t *testing.T) {
	s, clock := retractStore(t)
	const a, b, c = "lap/claude.a1", "lap/claude.b2", "lap/claude.c3"
	for _, me := range []string{a, b, c} {
		s.InboxFor(me, false, nil)
	}
	task := offerTask(t, s, "lap")
	if offered(s, a, task.ID) == nil {
		t.Fatal("not offered")
	}
	decline(t, s, a, task, "busy")
	if offered(s, b, task.ID) == nil {
		t.Fatal("the next session is not offered it")
	}
	*clock = clock.Add(msg.OfferWindow / 2) // b still holds its offer
	end(t, s, a, offerBoss, task.ID, task)

	for _, after := range []time.Duration{0, msg.OfferWindow, msg.EscalateAfter, 12 * time.Hour} {
		*clock = clock.Add(after)
		for _, me := range []string{a, b, c, "lap/claude.d4"} {
			if offered(s, me, task.ID) != nil {
				t.Errorf("%s is shown the task %s after its [end]", me, after)
			}
		}
	}
}

func TestTheSendersEndCallsItsTaskOff(t *testing.T) {
	s, clock := retractStore(t)
	const a, b = "lap/claude.a1", "lap/claude.b2"
	s.InboxFor(a, false, nil)
	task := offerTask(t, s, "lap")
	told, err := s.Send(msg.Message{ID: msg.EscalationID(task.ID), From: a, To: "lap/human", Re: task.ID, Thread: task.Thread, Body: msg.PersonTag + " nobody took it"})
	if err != nil {
		t.Fatal(err)
	}
	end(t, s, offerBoss, "lap", task.ID, task)
	if containsID(s.Peek("lap/human"), told.ID) {
		t.Error("the person is still told that nobody took a task its sender ended")
	}
	for _, me := range []string{a, b} {
		if offered(s, me, task.ID) != nil {
			t.Errorf("%s is offered a task its sender ended", me)
		}
	}
	*clock = clock.Add(msg.EscalateAfter + time.Minute)
	for _, me := range []string{offerBoss, "lap/human"} {
		for _, m := range s.InboxFor(me, false, nil) {
			if msg.IsLapse(m) {
				t.Errorf("%s is told nobody took a task its sender ended: %q", me, m.Body)
			}
		}
	}
}

// A withdrawn [end] gives the task back; one that answers something else in the thread closes nothing;
// and an agent's [end] does not close a task for the person.
func TestWhichEndsCloseATask(t *testing.T) {
	s, _ := retractStore(t)
	const a, b = "lap/claude.a1", "lap/claude.b2"
	s.InboxFor(a, false, nil)
	s.InboxFor(b, false, nil)

	task := offerTask(t, s, "lap")
	said := decline(t, s, a, task, "busy")
	end(t, s, offerBoss, a, said.ID, task)
	if offered(s, b, task.ID) == nil {
		t.Error("an [end] answering a decline closed the task")
	}
	closing := end(t, s, a, offerBoss, task.ID, task)
	if offered(s, b, task.ID) != nil {
		t.Fatal("still offered after the [end]")
	}
	if r, ok := s.Receipts(task.ID); !ok || r.Owner != nil || r.Closed == nil || r.Closed.By != a || r.Offers[len(r.Offers)-1].Outcome != msg.OfferPassed {
		t.Errorf("receipts do not say who closed it, or leave its offer open: %+v", r)
	}
	if _, err := s.Retract(closing.ID, a, false); err != nil {
		t.Fatal(err)
	}
	if offered(s, b, task.ID) == nil {
		t.Error("a withdrawn [end] did not give the task back")
	}

	person := offerTask(t, s, "lap/human")
	end(t, s, a, offerBoss, person.ID, person)
	if offered(s, "lap/human", person.ID) == nil {
		t.Error("an agent's [end] closed a task for the person")
	}
	end(t, s, "lap/human", offerBoss, person.ID, person)
	if offered(s, "lap/human", person.ID) != nil {
		t.Error("the person's own [end] did not close their task")
	}
}

// `state ID done` and `state ID declined` end a task for everyone, as their help says.
func TestAFinalStateClosesATaskNobodyTook(t *testing.T) {
	s, _ := retractStore(t)
	const a, b = "lap/claude.a1", "lap/claude.b2"
	s.InboxFor(a, false, nil)
	s.InboxFor(b, false, nil)
	for _, state := range []string{msg.StateDone, msg.StateDeclined} {
		// each its own words: the same task sent again within ten minutes is the first one
		task, err := s.Send(msg.Message{From: offerBoss, To: "lap", Kind: msg.KindTask, Body: "roll out, to be " + state})
		if err != nil {
			t.Fatal(err)
		}
		say := func(by, said string) {
			t.Helper()
			if _, err := s.Send(msg.Message{From: by, To: offerBoss, Re: task.ID, Thread: task.Thread, Kind: msg.KindProgress, Body: msg.StateBody(said, "of the task to be "+state)}); err != nil {
				t.Fatal(err)
			}
		}
		say(a, msg.StateStuck)
		say(offerBoss, state) // the sender moves no state
		if offered(s, a, task.ID) == nil && offered(s, b, task.ID) == nil {
			t.Fatalf("stuck, or the sender's own %s, closed the task", state)
		}
		say(a, state)
		for _, me := range []string{a, b} {
			if offered(s, me, task.ID) != nil {
				t.Errorf("%s is shown a task that is %s", me, state)
			}
		}
	}
}
