package client_test

import (
	"fmt"
	"testing"

	"github.com/baditaflorin/aivoicebus/internal/client"
	"github.com/baditaflorin/aivoicebus/internal/msg"
)

func TestWhatArrivesIsToldApartByWhatItIs(t *testing.T) {
	task := msg.Message{ID: "aaaaaaaaaa", From: "imac/claude.a1", To: "air/codex", Kind: msg.KindTask, Body: "do it"}
	escalation := msg.Message{ID: msg.EscalationID(task.ID), From: "air/claude.b2", To: "air/human", Re: task.ID, Body: msg.PersonTag + " Nobody took task " + task.ID}
	urgentEscalation := escalation
	urgentEscalation.Prio = msg.PrioUrgent
	forgedEscalation := escalation
	forgedEscalation.ID = "bbbbbbbbbb" // not the id every client derives from the task's
	withOffer := task
	withOffer.Offer = &msg.Offer{}

	for name, tc := range map[string]struct {
		m    msg.Message
		want string
	}{
		"plain mail":                        {msg.Message{From: "imac/claude.a1", To: "air/codex.z9", Body: "hi"}, "received"},
		"a task sent to a session":          {task, "task"},
		"a task offered to this session":    {withOffer, "task"},
		"an urgent message":                 {msg.Message{From: "imac/claude.a1", To: "air/codex.z9", Body: "now", Prio: msg.PrioUrgent}, "urgent"},
		"a task is urgent by default":       {msg.Message{From: "imac/claude.a1", To: "air/codex", Kind: msg.KindTask, Prio: msg.PrioUrgent, Body: "now"}, "task"},
		"an fyi is no more than mail":       {msg.Message{From: "imac/claude.a1", To: "air/codex.z9", Prio: msg.PrioFYI, Body: "news"}, "received"},
		"an end":                            {msg.Message{From: "imac/claude.a1", To: "air/codex.z9", Kind: msg.KindEnd, Re: task.ID, Body: "closing"}, "ended"},
		"a thread that reached done":        {msg.Message{From: "imac/claude.a1", To: "air/codex.z9", Kind: msg.KindProgress, Re: task.ID, Body: msg.StateBody(msg.StateDone, "merged")}, "done"},
		"a thread that is stuck":            {msg.Message{From: "imac/claude.a1", To: "air/codex.z9", Kind: msg.KindProgress, Re: task.ID, Body: msg.StateBody(msg.StateStuck, "no access")}, "stuck"},
		"a thread that is only doing":       {msg.Message{From: "imac/claude.a1", To: "air/codex.z9", Kind: msg.KindProgress, Re: task.ID, Body: msg.StateBody(msg.StateDoing, "")}, "received"},
		"a state tag in a plain message":    {msg.Message{From: "imac/claude.a1", To: "air/codex.z9", Kind: msg.KindAnswer, Body: msg.StateBody(msg.StateDone, "")}, "received"},
		"the copy of a stuck agent":         {msg.Message{From: "imac/claude.a1", To: "air/human", Prio: msg.PrioUrgent, Body: msg.StuckPrefix + "blocked on a token"}, "stuck"},
		"a stuck agent asking a peer":       {msg.Message{From: "imac/claude.a1", To: "air/codex.z9", Kind: msg.KindTask, Body: msg.StuckPrefix + "imac/claude.a1 is blocked and asks for help: x"}, "stuck"},
		"an approval for the person":        {msg.Message{From: "imac/worker", To: "air/human", Prio: msg.PrioUrgent, Body: msg.ApprovalTag + " write mode"}, "approval"},
		"an approval that is not urgent":    {msg.Message{From: "imac/worker", To: "air/human", Body: msg.ApprovalTag + " write mode"}, "approval"},
		"a question for the person":         {msg.Message{From: "imac/claude.a1", To: "air/human", Prio: msg.PrioUrgent, Body: msg.AskPrefix + "which one?"}, "approval"},
		"a token hand":                      {msg.Message{From: "imac/claude.a1", To: "air/human", Kind: msg.KindTask, Body: msg.TokenHandTag + " install"}, "approval"},
		"a person-tagged ask sent to all":   {msg.Message{From: "imac/claude.a1", To: "all", Body: msg.AskPrefix + "which one?"}, "approval"},
		"a task only the person can do":     {msg.Message{From: "imac/claude.a1", To: "air/human", Kind: msg.KindTask, Body: msg.PersonTag + " run this"}, "approval"},
		"a plain message to the person":     {msg.Message{From: "imac/claude.a1", To: "air/human", Body: "fyi"}, "received"},
		"a task nobody took":                {escalation, "escalated"},
		"an urgent task nobody took":        {urgentEscalation, "escalated"},
		"the same words under another id":   {forgedEscalation, "received"},
		"text that only looks like a tag":   {msg.Message{From: "imac/claude.a1", To: "air/codex.z9", Body: "please do not say [stuck] or [state done] in the middle"}, "received"},
		"a tag that is not on the 1st line": {msg.Message{From: "imac/claude.a1", To: "air/codex.z9", Kind: msg.KindProgress, Body: "step 2\n" + msg.StateBody(msg.StateDone, "")}, "received"},
	} {
		if got := client.Classify(tc.m); got != tc.want {
			t.Errorf("%s: %s, want %s", name, got, tc.want)
		}
	}
}

func TestOneTapForARead_TheMostPressingArrival(t *testing.T) {
	c, _, heard := soundRig(t, true)
	_ = c
	n := 0
	mail := func(from string, mut func(*msg.Message)) msg.Message {
		n++
		m := msg.Message{ID: fmt.Sprintf("%010x", n), From: from, To: "air/codex.z9", Body: "x"}
		if mut != nil {
			mut(&m)
		}
		return m
	}
	task := func(m *msg.Message) { m.Kind = msg.KindTask }
	done := func(m *msg.Message) { m.Kind, m.Body = msg.KindProgress, msg.StateBody(msg.StateDone, "") }
	approval := func(m *msg.Message) { m.To, m.Body = "air/human", msg.ApprovalTag+" write" }
	urgent := func(m *msg.Message) { m.Prio = msg.PrioUrgent }
	ended := func(m *msg.Message) { m.Kind = msg.KindEnd }

	// the more pressing of several, whatever their order; the voice is its sender's
	client.SoundReceived("air/codex.z9", []msg.Message{mail("imac/claude.a1", nil), mail("mini/claude.c3", task), mail("imac/claude.a1", done)})
	wantHeard(t, heard, "task@mini")
	client.SoundReceived("air/codex.z9", []msg.Message{mail("imac/claude.a1", ended), mail("mini/claude.c3", nil), mail("laptop/claude.d4", done)})
	wantHeard(t, heard, "done@laptop")
	client.SoundReceived("air/codex.z9", []msg.Message{mail("mini/claude.c3", task), mail("imac/claude.a1", approval), mail("laptop/claude.d4", done)})
	wantHeard(t, heard, "approval@imac")
	// an urgent one is the one that gets through quiet hours, so it is the one felt (a task is urgent by default)
	client.SoundReceived("air/codex.z9", []msg.Message{mail("imac/claude.a1", approval), mail("mini/claude.c3", func(m *msg.Message) { urgent(m); task(m) })})
	wantHeard(t, heard, "task@mini!")
	client.SoundReceived("air/codex.z9", []msg.Message{mail("imac/claude.a1", approval), mail("mini/claude.c3", urgent)})
	wantHeard(t, heard, "urgent@mini!")
	client.SoundReceived("air/codex.z9", []msg.Message{mail("mini/claude.c3", urgent), mail("imac/claude.a1", func(m *msg.Message) { urgent(m); approval(m) })})
	wantHeard(t, heard, "approval@imac!")

	// what was felt once is not felt again, by this session or another of the machine
	again := []msg.Message{mail("imac/claude.a1", task)}
	client.SoundReceived("air/codex.z9", again)
	wantHeard(t, heard, "task@imac")
	client.SoundReceived("air/codex.z9", again)
	client.SoundReceived("air/claude.q7", again)
	wantHeard(t, heard)

	// one's own words, a withdrawn message and the protocol's claims are not arrivals
	own := mail("air/codex.z9", nil)
	gone := mail("imac/claude.a1", nil)
	gone.Retracted = &msg.Retraction{By: "imac/claude.a1"}
	claim := mail("imac/claude.a1", func(m *msg.Message) { m.Kind = msg.KindClaim })
	lease := mail("imac/claude.a1", func(m *msg.Message) { m.Kind = msg.KindLease })
	client.SoundReceived("air/codex.z9", []msg.Message{own, gone, claim, lease})
	wantHeard(t, heard)
	// nor is what a `fleet update` once told the person to do
	update := mail("imac/claude.a1", func(m *msg.Message) {
		m.Kind, m.To, m.Body = msg.KindTask, "air/human", msg.PersonTag+" Update aivoicebus on air: the nodes run 0.1.0. Run it."
	})
	client.SoundReceived("air/human", []msg.Message{update})
	wantHeard(t, heard)
}

func TestAnArrivalCarriesItsSendersMachineButNotAForgedOrTheMeshs(t *testing.T) {
	_, _, heard := soundRig(t, true)
	n := 0
	from := func(who, verified string) msg.Message {
		n++
		return msg.Message{ID: fmt.Sprintf("%010x", n), From: who, To: "air/codex.z9", Body: "x", Verified: verified}
	}
	for _, tc := range []struct{ who, verified, want string }{
		{"imac/claude.a1", msg.VerifiedSigned, "received@imac"},
		{"IMAC/Claude.a1", msg.VerifiedUnsigned, "received@imac"}, // an older client's: unsigned, still its machine's voice
		{"imac/claude.a1", "", "received@imac"},
		{"imac/claude.a1", msg.VerifiedBad, "received"}, // what it says it is, it is not
		{"imac/claude.a1", msg.VerifiedChanged, "received"},
		{msg.SystemHost + "/node", "", "received"}, // a notice of the mesh is no machine's
	} {
		client.SoundReceived("air/codex.z9", []msg.Message{from(tc.who, tc.verified)})
		wantHeard(t, heard, tc.want)
	}
}

func TestEachKindOfArrivalMakesItsOwnSoundThroughARealNode(t *testing.T) {
	c, s, heard := soundRig(t, true)
	task, err := s.Send(msg.Message{From: "imac/claude.a1", To: "air/codex.z9", Kind: msg.KindTask, Body: "do it"})
	if err != nil {
		t.Fatal(err)
	}
	read := func(want string) {
		t.Helper()
		if _, err := c.Inbox("air/codex.z9", false); err != nil {
			t.Fatal(err)
		}
		wantHeard(t, heard, want)
	}
	read("task@imac")
	for _, tc := range []struct {
		kind, body, want string
	}{
		{msg.KindProgress, msg.StateBody(msg.StateStuck, "no access"), "stuck@imac"},
		{msg.KindProgress, msg.StateBody(msg.StateDone, "merged"), "done@imac"},
		{msg.KindEnd, "closing", "ended@imac"},
	} {
		if _, err := s.Send(msg.Message{From: "imac/claude.a1", To: "air/codex.z9", Re: task.ID, Thread: task.Thread, Kind: tc.kind, Body: tc.body}); err != nil {
			t.Fatalf("%s: %v", tc.want, err)
		}
		read(tc.want)
	}
	if _, err := s.Send(msg.Message{From: "mini/claude.c3", To: "air/codex.z9", Body: "now", Prio: msg.PrioUrgent}); err != nil {
		t.Fatal(err)
	}
	read("urgent@mini!")
}

func TestWhatWaitsForThePersonIsFeltOnceWhicheverLookFindsIt(t *testing.T) {
	c, s, heard := soundRig(t, true)
	task, err := s.Send(msg.Message{From: "imac/claude.a1", To: "air/codex", Kind: msg.KindTask, Body: "nobody wants it"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Send(msg.Message{ID: msg.EscalationID(task.ID), From: "air/claude.b2", To: "air/human", Re: task.ID, Thread: task.Thread, Body: msg.PersonTag + " Nobody took task " + task.ID}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Peek("air/human"); err != nil {
		t.Fatal(err)
	}
	wantHeard(t, heard, "escalated@air")
	if _, err := c.Peek("air/human"); err != nil { // a hook looks at every prompt, and `status` and `wait` do too
		t.Fatal(err)
	}
	wantHeard(t, heard)
	if _, err := s.Send(msg.Message{From: "mini/claude.c3", To: "air/human", Prio: msg.PrioUrgent, Body: msg.AskPrefix + "which one?"}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Peek("air/human"); err != nil {
		t.Fatal(err)
	}
	wantHeard(t, heard, "approval@mini!")
	// a peek at anyone else's mail is no one's arrival, and a lane client hears nothing
	if _, err := c.Peek("air/codex.z9"); err != nil {
		t.Fatal(err)
	}
	if _, err := c.WithLane().Peek("air/human"); err != nil {
		t.Fatal(err)
	}
	wantHeard(t, heard)
}

// `aivoicebus listen` looks at the person's mail with a Silent client and taps for what it finds itself, with
// NoteHeard (which counts it) and TapArrivals (which taps): the same event, in the same voice, as when a
// session's read finds the same message. The look itself must not tap, or it would take the message first and
// leave the listener nothing to count.
func TestAListenerSeenArrivalIsTappedInItsEventAndItsSendersVoice(t *testing.T) {
	c, s, heard := soundRig(t, true)
	c.Silent = true
	task, err := s.Send(msg.Message{From: "imac/claude.a1", To: "air/codex", Kind: msg.KindTask, Body: "nobody wants it"})
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range []msg.Message{
		{From: "mini/claude.c3", To: "air/human", Body: "plain mail"},
		{From: "imac/claude.a1", To: "air/human", Prio: msg.PrioUrgent, Body: msg.AskPrefix + "which one?"},
		{ID: msg.EscalationID(task.ID), From: "air/claude.b2", To: "air/human", Re: task.ID, Thread: task.Thread, Body: msg.PersonTag + " Nobody took task " + task.ID},
	} {
		if _, err := s.Send(m); err != nil {
			t.Fatal(err)
		}
	}

	peeked, err := c.Peek("air/human")
	if err != nil || len(peeked) != 3 {
		t.Fatalf("%v %v", peeked, err)
	}
	wantHeard(t, heard) // the look is silent

	fresh := client.NoteHeard("air", peeked) // the listener counts what it will tap for...
	if len(fresh) != 3 {
		t.Fatalf("the person's mail is news to the listener, not taken by the look: %v", fresh)
	}
	client.TapArrivals("air", fresh) // ...and taps once, for the most pressing: the approval (urgent) in imac's voice
	wantHeard(t, heard, "approval@imac!")

	// a session that reads the same mail afterwards, or the person's next look, taps for none of it
	again, _ := c.Peek("air/human")
	if more := client.NoteHeard("air", again); len(more) != 0 {
		t.Fatalf("heard once: %v", more)
	}
	client.SoundReceived("air/human", again)
	wantHeard(t, heard)

	// what the listener hands over decides the event and the voice, nothing else: mail of one machine and a
	// task of another in one look is the task, in the task's machine's voice
	client.TapArrivals("air", []msg.Message{
		{ID: "cccccccccc", From: "mini/claude.c3", To: "air/codex", Body: "hi"},
		{ID: "dddddddddd", From: "imac/claude.a1", To: "air/codex", Kind: msg.KindTask, Prio: msg.PrioUrgent, Body: "do it"},
	})
	wantHeard(t, heard, "task@imac!")
	client.TapArrivals("air", nil)
	wantHeard(t, heard)
}
