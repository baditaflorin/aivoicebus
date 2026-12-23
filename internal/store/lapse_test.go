package store

import (
	"strings"
	"testing"
	"time"

	"github.com/baditaflorin/aivoicebus/internal/msg"
)

const (
	lapseAgent  = "lap/claude.a1"
	lapsePerson = "lap/human"
)

// lapses are the lapse lines about task id that me is handed: by its own read, or, for the person,
// by a look on their behalf.
func lapses(s *Store, me, id string) []msg.Message {
	var ms []msg.Message
	if msg.IsHuman(me) {
		ms = s.Peek(me)
	} else {
		ms = s.InboxFor(me, false, nil)
	}
	var out []msg.Message
	for _, m := range ms {
		if m.Re == id && (msg.IsLapse(m) || msg.IsEscalation(m)) {
			out = append(out, m)
		}
	}
	return out
}

func oneLapse(t *testing.T, s *Store, me, id string) msg.Message {
	t.Helper()
	got := lapses(s, me, id)
	if len(got) != 1 {
		t.Fatalf("%s is handed %d lines about task %s, want 1: %+v", me, len(got), id, got)
	}
	return got[0]
}

func TestATaskNobodyReadsIsToldToItsSenderAndItsPerson(t *testing.T) {
	s, clock := retractStore(t)
	task := offerTask(t, s, "lap") // no session on lap has ever been heard from
	*clock = clock.Add(msg.EscalateAfter - time.Second)
	for _, me := range []string{offerBoss, lapsePerson} {
		if got := lapses(s, me, task.ID); len(got) != 0 {
			t.Fatalf("%s is told a second early: %+v", me, got)
		}
	}
	*clock = clock.Add(time.Second)
	sender := oneLapse(t, s, offerBoss, task.ID)
	if sender.From != msg.LapseFrom || sender.Kind != msg.KindProgress || sender.To != offerBoss || !strings.HasPrefix(sender.Body, msg.UntakenTag) ||
		!strings.Contains(sender.Body, "no session it reaches has been heard from in the last") || strings.Contains(sender.Body, task.Body) {
		t.Errorf("the sender's line = %+v", sender)
	}
	person := oneLapse(t, s, lapsePerson, task.ID)
	if person.ID != msg.EscalationID(task.ID) || !msg.IsEscalation(person) || !msg.PersonOnly(person) || !strings.Contains(person.Body, "Nobody took task "+task.ID) || strings.Contains(person.Body, task.Body) {
		t.Errorf("the person's line = %+v", person)
	}
	if err := s.Ack(sender.ID, offerBoss); err != nil {
		t.Fatal(err)
	}
	if got := lapses(s, offerBoss, task.ID); len(got) != 0 {
		t.Errorf("told again after it read the line: %+v", got)
	}
}

func TestAnExpiredTaskIsNotSilent(t *testing.T) {
	s, clock := retractStore(t)
	task, err := s.Send(msg.Message{From: offerBoss, To: "lap", Body: "roll the release out", Kind: msg.KindTask, TTL: int64(time.Hour / time.Second)})
	if err != nil {
		t.Fatal(err)
	}
	*clock = clock.Add(msg.EscalateAfter)
	untaken := oneLapse(t, s, offerBoss, task.ID)
	if err := s.Ack(untaken.ID, offerBoss); err != nil {
		t.Fatal(err)
	}
	*clock = clock.Add(time.Hour) // past its ttl
	sender := oneLapse(t, s, offerBoss, task.ID)
	if sender.ID == untaken.ID || sender.Kind != msg.KindProgress || !strings.HasPrefix(sender.Body, msg.ExpiredTag) || !strings.Contains(sender.Body, "was not done") || !msg.IsExpiredLapse(sender) {
		t.Errorf("the sender's expiry line = %+v", sender)
	}
	person := oneLapse(t, s, lapsePerson, task.ID)
	if person.ID == msg.EscalationID(task.ID) || !msg.IsExpiredLapse(person) || !strings.Contains(person.Body, "aivoicebus done "+person.ID) {
		t.Errorf("the person's expiry line = %+v", person)
	}
	*clock = clock.Add(msg.LapseWindow)
	for _, me := range []string{offerBoss, lapsePerson} {
		if got := lapses(s, me, task.ID); len(got) != 0 {
			t.Errorf("%s is still told past the window: %+v", me, got)
		}
	}
}

func TestNoLapseLineForATaskThatGotSomewhere(t *testing.T) {
	for name, settle := range map[string]func(t *testing.T, s *Store, task msg.Message){
		"claimed": func(t *testing.T, s *Store, task msg.Message) {
			mustSend(t, s, msg.Message{From: lapseAgent, To: task.From, Re: task.ID, Thread: task.Thread, Kind: msg.KindClaim, Body: "taking this"})
		},
		"answered": func(t *testing.T, s *Store, task msg.Message) {
			mustSend(t, s, msg.Message{From: lapseAgent, To: task.From, Re: task.ID, Thread: task.Thread, Kind: msg.KindAnswer, Body: "done already"})
		},
		"withdrawn": func(t *testing.T, s *Store, task msg.Message) {
			if _, err := s.Retract(task.ID, task.From, false); err != nil {
				t.Fatal(err)
			}
		},
		"settled by the person": func(t *testing.T, s *Store, task msg.Message) {
			if err := s.Ack(msg.SettlePrefix+task.ID, lapsePerson); err != nil {
				t.Fatal(err)
			}
		},
	} {
		s, clock := retractStore(t)
		task := offerTask(t, s, "lap")
		settle(t, s, task)
		*clock = clock.Add(100 * time.Hour) // long past untaken and past expiry, within the window
		for _, me := range []string{offerBoss, lapsePerson} {
			if got := lapses(s, me, task.ID); len(got) != 0 {
				t.Errorf("%s: %s is told: %+v", name, me, got)
			}
		}
	}
}

func mustSend(t *testing.T, s *Store, m msg.Message) msg.Message {
	t.Helper()
	out, err := s.Send(m)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestALapseLineSaysWhoPassedTheTaskOnAndLeavesAWrittenEscalationAlone(t *testing.T) {
	s, clock := retractStore(t)
	s.InboxFor(lapseAgent, false, nil)
	task := offerTask(t, s, "lap")
	if offered(s, lapseAgent, task.ID) == nil {
		t.Fatal("the only session is not offered the task")
	}
	decline(t, s, lapseAgent, task, "busy")
	// What a session writes when nobody is left: the node has nothing to add to it.
	mustSend(t, s, msg.Message{ID: msg.EscalationID(task.ID), From: lapseAgent, To: msg.EscalationTo(task), Re: task.ID, Thread: task.Thread, Body: msg.PersonTag + " Nobody took task " + task.ID})
	*clock = clock.Add(msg.EscalateAfter)
	if got := oneLapse(t, s, lapsePerson, task.ID); got.From != lapseAgent {
		t.Errorf("the person is handed the node's line beside the session's: %+v", got)
	}
	if got := oneLapse(t, s, offerBoss, task.ID); !strings.Contains(got.Body, "1 session(s) were shown it and none took it (1 passed it on)") {
		t.Errorf("why = %q", got.Body)
	}
}
