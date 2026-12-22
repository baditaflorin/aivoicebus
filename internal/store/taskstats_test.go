package store

import (
	"fmt"
	"testing"
	"time"

	"github.com/baditaflorin/aivoicebus/internal/msg"
)

// What the scorecard counts: who took a task and how fast, which were finished, and which of those
// had a person anywhere in the conversation.
func TestTaskStats(t *testing.T) {
	s, clock := retractStore(t)
	const boss, a, person = "desk/claude.z9", "lap/claude.a1", "lap/human"
	send := func(m msg.Message) msg.Message {
		t.Helper()
		out, err := s.Send(m)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	n := 0
	task := func(to string, ttl time.Duration) msg.Message {
		n++ // the same words twice are one message to the node
		return send(msg.Message{From: boss, To: to, Body: fmt.Sprintf("roll out part %d", n), Kind: msg.KindTask, TTL: int64(ttl / time.Second)})
	}
	say := func(from string, about msg.Message, kind, body string) {
		send(msg.Message{From: from, To: about.From, Re: about.ID, Thread: about.Thread, Kind: kind, Body: body})
	}
	start := *clock
	alone := task("lap", 0)
	helped := task("lap", 0)
	going := task("lap", 0)
	quiet := task("lap", 0)
	short := task("lap", 10*time.Minute)
	gone := task("lap", 0)
	task("lap/human", 0)                                                   // for the person: not agents' work
	send(msg.Message{From: boss, To: "lap", Body: "not a task", Kind: ""}) // not a task

	*clock = start.Add(time.Minute)
	say(a, alone, msg.KindClaim, "taking this")
	*clock = start.Add(3 * time.Minute)
	say(a, helped, msg.KindClaim, "taking this")
	say(a, going, msg.KindClaim, "taking this")
	say(a, going, msg.KindProgress, "half way")
	say(a, alone, "", "done")
	send(msg.Message{From: a, To: person, Re: helped.ID, Thread: helped.Thread, Body: msg.StuckPrefix + "need the key's name"})
	say(a, helped, msg.KindProgress, msg.StateBody(msg.StateDone, ""))
	if _, err := s.Retract(gone.ID, boss, false); err != nil {
		t.Fatal(err)
	}
	*clock = start.Add(msg.EscalateAfter)

	got := s.TaskStats(start)
	want := msg.TaskStats{Since: start, Sent: 6, Withdrawn: 1, Taken: 3, Closed: 2, ClosedAlone: 1, Untaken: 2, ExpiredUntaken: 1, ClaimP50: 180, ClaimP90: 180}
	if got != want {
		t.Errorf("stats = %+v\nwant    %+v (quiet %s, expired %s)", got, want, quiet.ID, short.ID)
	}
	if later := s.TaskStats(clock.Add(time.Second)); later.Sent != 0 || later.ClaimP50 != 0 {
		t.Errorf("a period with no task counts %+v", later)
	}
}

func TestPercentile(t *testing.T) {
	d := []time.Duration{time.Second, 2 * time.Second, 3 * time.Second, 4 * time.Second, 100 * time.Second}
	if percentile(d, 50) != 3 || percentile(d, 90) != 100 || percentile(d[:1], 90) != 1 || percentile(nil, 50) != 0 {
		t.Errorf("p50=%d p90=%d", percentile(d, 50), percentile(d, 90))
	}
}
