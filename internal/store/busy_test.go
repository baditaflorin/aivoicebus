package store

import (
	"testing"
	"time"

	"github.com/baditaflorin/aivoicebus/internal/msg"
)

const (
	busyOne = "lap/claude.a1"
	idleOne = "lap/claude.b2"
)

// atWork is a board where busyOne holds a task it claimed, and both sessions are titled and about.
func atWork(t *testing.T) (*Store, *time.Time, msg.Message) {
	t.Helper()
	s, clock := retractStore(t)
	for _, me := range []string{busyOne, idleOne} {
		s.InboxFor(me, false, nil)
		s.NoteTitle(me, "work")
	}
	job := send(t, s, msg.Message{From: offerBoss, To: busyOne, Body: "migrate the store", Kind: msg.KindTask})
	send(t, s, msg.Message{From: busyOne, To: offerBoss, Re: job.ID, Thread: job.Thread, Kind: msg.KindClaim, Body: "on it"})
	*clock = clock.Add(time.Minute)
	return s, clock, job
}

func TestASessionAtATaskIsNotAskedWhileAnIdleOneIsAbout(t *testing.T) {
	s, _, _ := atWork(t)
	task := offerTask(t, s, "lap")
	if offered(s, busyOne, task.ID) != nil {
		t.Fatal("the session at a task is shown a new one while an idle one is about")
	}
	if got := offered(s, idleOne, task.ID); got == nil || got.Offer == nil {
		t.Fatalf("the idle session is not offered it: %+v", got)
	}
}

func TestASessionHoldingALeaseIsNotAskedWhileAnIdleOneIsAbout(t *testing.T) {
	s, _ := retractStore(t)
	for _, me := range []string{busyOne, idleOne} {
		s.InboxFor(me, false, nil)
		s.NoteTitle(me, "work")
	}
	lease(t, s, "repo:src/store", time.Hour)
	holder := s.Leases()[0].By
	s.InboxFor(holder, false, nil)
	s.NoteTitle(holder, "work")
	task := offerTask(t, s, "all")
	if offered(s, holder, task.ID) != nil {
		t.Errorf("%s holds a lease and is shown a task while others are about", holder)
	}
}

// A record kept as a lease (who owns a subject, a public SSH key the session-start hook publishes) is
// not work in hand: its session is idle.
func TestASessionThatOnlyHoldsARecordIsStillOffered(t *testing.T) {
	for _, key := range []string{msg.OwnerKey("service:gateway"), "sshpub:user:lap"} {
		t.Run(key, func(t *testing.T) {
			s, _ := retractStore(t)
			for _, me := range []string{busyOne, idleOne} {
				s.InboxFor(me, false, nil)
				s.NoteTitle(me, "work")
			}
			send(t, s, msg.Message{From: busyOne, To: busyOne, Kind: msg.KindLease, TTL: int64(msg.MaxTTL / time.Second), Body: msg.LeaseBody(key, "machine=lap")})
			task := offerTask(t, s, "lap")
			if got := offered(s, busyOne, task.ID); got == nil || got.Offer == nil {
				t.Fatalf("it holds only a record and is the first to read: %+v", got)
			}
		})
	}
}

func TestABusySessionIsStillOfferedWhenNobodyElseIsAboutToReadIt(t *testing.T) {
	s, clock, job := atWork(t)
	*clock = clock.Add(msg.OfferActiveWithin) // the idle one has been quiet: it may never read
	send(t, s, msg.Message{From: busyOne, To: offerBoss, Re: job.ID, Thread: job.Thread, Kind: msg.KindProgress, Body: "step 2"})
	s.InboxFor(busyOne, false, nil)
	task := offerTask(t, s, "lap")
	if got := offered(s, busyOne, task.ID); got == nil || got.Offer == nil {
		t.Fatalf("a task is shown to a busy session before it is shown to nobody: %+v", got)
	}
}

func TestASessionThatAsksForOffersIsOfferedOneAtWork(t *testing.T) {
	s, _, _ := atWork(t)
	task := offerTask(t, s, "lap")
	got := s.InboxFor(busyOne, false, msg.Labels{msg.OffersLabel: msg.OffersAll})
	for _, m := range got {
		if m.ID == task.ID && m.Offer != nil {
			return
		}
	}
	t.Fatalf("offers=all is not offered the task: %+v", got)
}

func TestWorkThatIsOverOrSilentDoesNotCountAsBusy(t *testing.T) {
	for name, after := range map[string]func(t *testing.T, s *Store, clock *time.Time, job msg.Message){
		"answered": func(t *testing.T, s *Store, _ *time.Time, job msg.Message) {
			send(t, s, msg.Message{From: busyOne, To: offerBoss, Re: job.ID, Thread: job.Thread, Kind: msg.KindAnswer, Body: "migrated"})
		},
		"ended by the sender": func(t *testing.T, s *Store, _ *time.Time, job msg.Message) {
			send(t, s, msg.Message{From: offerBoss, To: busyOne, Re: job.ID, Thread: job.Thread, Kind: msg.KindEnd, Body: "not needed"})
		},
		"silent": func(t *testing.T, s *Store, clock *time.Time, _ msg.Message) {
			*clock = clock.Add(msg.OfferBusyFor)
			for _, me := range []string{busyOne, idleOne} {
				s.InboxFor(me, false, nil)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			s, clock, job := atWork(t)
			after(t, s, clock, job)
			task := offerTask(t, s, "lap")
			if got := offered(s, busyOne, task.ID); got == nil || got.Offer == nil {
				t.Fatalf("it has nothing in hand and is the first to read: %+v", got)
			}
		})
	}
}
