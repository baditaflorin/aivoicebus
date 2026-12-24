package store

import (
	"testing"
	"time"

	"github.com/baditaflorin/aivoicebus/internal/msg"
)

// say sends by's message about task in its thread.
func say(t *testing.T, s *Store, by, kind, body string, task msg.Message) {
	t.Helper()
	if _, err := s.Send(msg.Message{From: by, To: offerBoss, Re: task.ID, Thread: task.Thread, Kind: kind, Body: body}); err != nil {
		t.Fatal(err)
	}
}

func ownerOf(s *Store, id string) string {
	o, ok := s.TaskOwner(id)
	if !ok {
		return ""
	}
	return o.From
}

// Seen in the log of a node up to 2026-12-24: 13 of 45 claimed tasks had no end, their claimers silent for
// 12 hours to ten days, and no other session could take any of them.
func TestASilentClaimLapsesAndTheTaskGoesRoundAgain(t *testing.T) {
	s, clock := retractStore(t)
	const a, b = "lap/claude.a1", "lap/claude.b2"
	s.InboxFor(a, false, nil)
	s.InboxFor(b, false, nil)
	task := offerTask(t, s, "lap")
	if offered(s, a, task.ID) == nil {
		t.Fatal("not offered")
	}
	say(t, s, a, msg.KindClaim, "mine", task)

	*clock = clock.Add(msg.ClaimLapse - time.Minute)
	if got := ownerOf(s, task.ID); got != a {
		t.Fatalf("before the lapse the owner is %q", got)
	}
	*clock = clock.Add(2 * time.Minute)
	if got := ownerOf(s, task.ID); got != "" {
		t.Fatalf("after %s of silence the owner is still %q", msg.ClaimLapse, got)
	}
	if offered(s, b, task.ID) == nil {
		t.Error("the next session is not offered a task whose claim lapsed")
	}
	say(t, s, b, msg.KindClaim, "mine now", task)
	*clock = clock.Add(time.Minute)
	say(t, s, a, msg.KindProgress, "back again", task)
	if got := ownerOf(s, task.ID); got != b {
		t.Errorf("a late word took the task back: owner %q", got)
	}
}

func TestAClaimThatSpeaksWaitsOrHasAnsweredStays(t *testing.T) {
	for _, tc := range []struct {
		name string
		then func(t *testing.T, s *Store, me string, clock *time.Time, task msg.Message)
	}{
		{"progress", func(t *testing.T, s *Store, me string, clock *time.Time, task msg.Message) {
			*clock = clock.Add(msg.ClaimLapse - time.Hour)
			say(t, s, me, msg.KindProgress, "half way", task)
		}},
		{"stuck on the person", func(t *testing.T, s *Store, me string, clock *time.Time, task msg.Message) {
			say(t, s, me, msg.KindProgress, msg.StuckPrefix+"waiting for the yes", task)
		}},
		{"answered", func(t *testing.T, s *Store, me string, clock *time.Time, task msg.Message) {
			say(t, s, me, msg.KindAnswer, "it is 42", task)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, clock := retractStore(t)
			const a = "lap/claude.a1"
			s.InboxFor(a, false, nil)
			task := offerTask(t, s, "lap")
			say(t, s, a, msg.KindClaim, "mine", task)
			tc.then(t, s, a, clock, task)
			*clock = clock.Add(msg.ClaimLapse - time.Hour)
			if tc.name != "progress" {
				*clock = clock.Add(2 * time.Hour)
			}
			if got := ownerOf(s, task.ID); got != a {
				t.Errorf("owner %q, want %s", got, a)
			}
		})
	}
}
