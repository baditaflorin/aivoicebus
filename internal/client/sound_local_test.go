package client_test

import (
	"fmt"
	"testing"

	"github.com/baditaflorin/aivoicebus/internal/client"
	"github.com/baditaflorin/aivoicebus/internal/msg"
)

// A session of machine "air" reads mail; each case is one message and the one tap it makes, as
// event@machine-whose-voice and "!" when it is urgent (the only thing quiet hours let through).
func TestMailFromAnotherSessionOfThisMachineIsTheFaintLocalTick(t *testing.T) {
	_, _, heard := soundRig(t, true)
	const reader = "air/codex.z9"
	n := 0
	mail := func(from string, mut func(*msg.Message)) msg.Message {
		n++
		m := msg.Message{ID: fmt.Sprintf("%010x", n), From: from, To: reader, Body: "x"}
		if mut != nil {
			mut(&m)
		}
		return m
	}
	task := func(m *msg.Message) { m.Kind = msg.KindTask }
	done := func(m *msg.Message) { m.Kind, m.Body = msg.KindProgress, msg.StateBody(msg.StateDone, "") }
	stuck := func(m *msg.Message) { m.Kind, m.Body = msg.KindProgress, msg.StateBody(msg.StateStuck, "no access") }
	ended := func(m *msg.Message) { m.Kind = msg.KindEnd }
	urgent := func(m *msg.Message) { m.Prio = msg.PrioUrgent }
	toPerson := func(m *msg.Message) { m.To = "air/human" }
	unverified := func(v string) func(*msg.Message) { return func(m *msg.Message) { m.Verified = v } }

	for name, tc := range map[string]struct {
		m    msg.Message
		want string
	}{
		// chatter: the sender is another session of this machine
		"plain mail":                      {mail("air/claude.a1", nil), "local@air"},
		"in any case":                     {mail("AIR/Claude.a1", nil), "local@air"},
		"signed":                          {mail("air/claude.a1", unverified(msg.VerifiedSigned)), "local@air"},
		"unsigned, from an older client":  {mail("air/claude.a1", unverified(msg.VerifiedUnsigned)), "local@air"},
		"to the whole machine":            {mail("air/claude.a1", func(m *msg.Message) { m.To = "air" }), "local@air"},
		"a delegated task":                {mail("air/claude.a1", task), "local@air"},
		"a task, urgent as tasks are":     {mail("air/claude.a1", func(m *msg.Message) { task(m); urgent(m) }), "local@air"}, // not "!": local never passes quiet hours
		"a done between two sessions":     {mail("air/claude.a1", done), "local@air"},
		"an end between two sessions":     {mail("air/claude.a1", ended), "local@air"},
		"a worker of this machine":        {mail("air/worker", nil), "local@air"},
		"an fyi":                          {mail("air/claude.a1", func(m *msg.Message) { m.Prio = msg.PrioFYI }), "local@air"},
		"a state that is only doing":      {mail("air/claude.a1", func(m *msg.Message) { m.Kind, m.Body = msg.KindProgress, msg.StateBody(msg.StateDoing, "") }), "local@air"},
		"a plain message, urgent":         {mail("air/claude.a1", urgent), "urgent@air!"},                                                      // what the sender called urgent matters
		"a stuck agent":                   {mail("air/claude.a1", stuck), "stuck@air"},                                                         // as does an agent that needs help
		"a stuck agent, by its words":     {mail("air/claude.a1", func(m *msg.Message) { m.Body = msg.StuckPrefix + "blocked" }), "stuck@air"}, //
		"a question for the person":       {mail("air/claude.a1", func(m *msg.Message) { toPerson(m); m.Body, m.Prio = msg.AskPrefix+"which?", msg.PrioUrgent }), "approval@air!"},
		"an approval for the person":      {mail("air/worker", func(m *msg.Message) { toPerson(m); m.Body = msg.ApprovalTag + " write" }), "approval@air"},
		"a task only the person can do":   {mail("air/claude.a1", func(m *msg.Message) { toPerson(m); task(m); m.Body = msg.PersonTag + " run it" }), "approval@air"},
		"an approval sent to the machine": {mail("air/claude.a1", func(m *msg.Message) { m.To = "all"; m.Body = msg.AskPrefix + "which?" }), "approval@air"},
		// the person is not a session: what an agent says to them is not chatter
		"plain mail to the person":     {mail("air/claude.a1", toPerson), "received@air"},
		"a done to the person":         {mail("air/claude.a1", func(m *msg.Message) { toPerson(m); done(m) }), "done@air"},
		"an end to the person":         {mail("air/claude.a1", func(m *msg.Message) { toPerson(m); ended(m) }), "ended@air"},
		"a task to the person's inbox": {mail("air/claude.a1", func(m *msg.Message) { toPerson(m); task(m) }), "approval@air"}, // as it always was: a task only the person takes
		"mail from the person":         {mail("air/human", nil), "received@air"},
		// not from this machine
		"another machine":               {mail("imac/claude.a1", nil), "received@imac"},
		"another machine's task":        {mail("imac/claude.a1", task), "task@imac"},
		"a machine named like this one": {mail("air2/claude.a1", nil), "received@air2"},
		"the mesh's own notice":         {mail(msg.SystemHost+"/node", nil), "received"},
		// a message that is not what its From says is nobody's chatter
		"a forged sender":         {mail("air/claude.a1", unverified(msg.VerifiedBad)), "received"},
		"a sender with a new key": {mail("air/claude.a1", unverified(msg.VerifiedChanged)), "received"},
		"forged and a task":       {mail("air/claude.a1", func(m *msg.Message) { task(m); unverified(msg.VerifiedBad)(m) }), "task"},
		"a task nobody took":      {escalation("air/claude.b2", "aaaaaaaaaa"), "escalated@air"},
		"the same, from the mesh": {escalation(msg.SystemHost+"/node", "bbbbbbbbbb"), "escalated"},
	} {
		client.SoundReceived(reader, []msg.Message{tc.m})
		if got := *heard; len(got) != 1 || got[0] != tc.want {
			t.Errorf("%s: %v, want %s", name, got, tc.want)
		}
		*heard = nil
	}
}

func escalation(from, task string) msg.Message {
	return msg.Message{ID: msg.EscalationID(task), From: from, To: "air/human", Re: task, Body: msg.PersonTag + " Nobody took task " + task}
}

// The reader's own words are not arrivals (NoteHeard), so a session never hears itself as local chatter; and what
// one session of the machine has made a tap for is not tapped for again by another.
func TestASessionNeverHearsItselfAsLocalChatterAndOneMessageIsOneTap(t *testing.T) {
	_, _, heard := soundRig(t, true)
	own := msg.Message{ID: "1111111111", From: "air/codex.z9", To: "air", Body: "to everyone here"}
	client.SoundReceived("air/codex.z9", []msg.Message{own})
	wantHeard(t, heard)

	m := msg.Message{ID: "2222222222", From: "air/claude.a1", To: "air", Body: "to everyone here"}
	client.SoundReceived("air/codex.z9", []msg.Message{m})
	client.SoundReceived("air/claude.q7", []msg.Message{m}) // another session of the machine reads the same broadcast
	client.SoundReceived("air/human", []msg.Message{m})     // and so does the person's look
	wantHeard(t, heard, "local@air")
}

// A read that finds chatter and something from elsewhere taps the something from elsewhere, in its machine's
// voice: local is the least pressing event there is.
func TestLocalChatterIsTheLeastPressingThingAReadCanFind(t *testing.T) {
	_, _, heard := soundRig(t, true)
	const reader = "air/codex.z9"
	n := 0
	mail := func(from string, mut func(*msg.Message)) msg.Message {
		n++
		m := msg.Message{ID: fmt.Sprintf("%010x", n), From: from, To: reader, Body: "x"}
		if mut != nil {
			mut(&m)
		}
		return m
	}
	task := func(m *msg.Message) { m.Kind = msg.KindTask }
	stuck := func(m *msg.Message) { m.Kind, m.Body = msg.KindProgress, msg.StateBody(msg.StateStuck, "no access") }

	client.SoundReceived(reader, []msg.Message{mail("air/claude.a1", task), mail("imac/claude.c3", nil), mail("air/claude.a1", nil)})
	wantHeard(t, heard, "received@imac") // a plain message from another machine outranks a task between two sessions here
	client.SoundReceived(reader, []msg.Message{mail("imac/claude.c3", nil), mail("air/claude.a1", stuck)})
	wantHeard(t, heard, "stuck@air") // and a stuck agent of this machine outranks all of it
	// a busy conversation found in one look is one soft tick, not one per message
	client.SoundReceived(reader, []msg.Message{mail("air/claude.a1", nil), mail("air/claude.b2", task), mail("air/claude.a1", nil)})
	wantHeard(t, heard, "local@air")
}

// Every send that stays on this machine and none that can leave it.
func TestASendToThisMachineAloneIsLocalAndAnyOtherIsNot(t *testing.T) {
	const from = "air/claude.a1"
	for to, want := range map[string]bool{
		"air":             true, // the whole machine
		"AIR":             true,
		"air/codex":       true, // a tool: every session of it here
		"air/codex.z9":    true, // one session
		"air/build1":      true, // a long-lived name
		"air/*":           true, // every agent here
		"air/claude.a1":   true, // even itself: nothing leaves
		"all":             false,
		"ALL":             false,
		"*/claude":        false, // every claude on every machine
		"*/*":             false,
		"@repo=x":         false, // a selector reaches any machine whose sessions have the label
		"@tool=codex,a=b": false,
		"imac":            false,
		"imac/claude.a1":  false,
		"air2":            false, // a machine whose name starts like this one's
		"air2/claude":     false,
		"ai":              false,
		"air/human":       false, // the person is not a session
		"AIR/Human":       false,
		"":                false,
	} {
		if got := client.ToThisMachineOnly(msg.Message{From: from, To: to, Body: "hi"}); got != want {
			t.Errorf("to %q: local %t, want %t", to, got, want)
		}
	}
	// what is tagged for the person is theirs, wherever it is addressed except at one session by name
	for _, tc := range []struct {
		to, body string
		want     bool
	}{
		{"air", msg.AskPrefix + "which?", false},
		{"air/codex", msg.PersonTag + " run this", false},
		{"air/codex.z9", msg.PersonTag + " run this", true}, // the sender chose one session to carry it
		{"air", msg.ApprovalTag + " write", false},
	} {
		if got := client.ToThisMachineOnly(msg.Message{From: from, To: tc.to, Body: tc.body}); got != tc.want {
			t.Errorf("to %q, %q: local %t, want %t", tc.to, tc.body, got, tc.want)
		}
	}
	// the sender's machine is the one that counts, not a fixed name
	if !client.ToThisMachineOnly(msg.Message{From: "imac/claude.a1", To: "imac/codex"}) || client.ToThisMachineOnly(msg.Message{From: "imac/claude.a1", To: "air/codex"}) {
		t.Error("local is relative to the sender")
	}
	if client.ToThisMachineOnly(msg.Message{From: "", To: "air"}) {
		t.Error("a sender with no machine has none to keep it on")
	}
}

func TestTheSendTapIsLocalOrSentThroughARealNode(t *testing.T) {
	c, _, heard := soundRig(t, true)
	for _, tc := range []struct{ to, want string }{
		{"air/codex", "local"},
		{"air", "local"},
		{"imac/codex", "sent"},
		{"all", "sent"},
		{"air/human", "sent"},
	} {
		if _, err := c.Send(msg.Message{ID: msg.NewID(), From: "air/claude.a1", To: tc.to, Body: "hi"}); err != nil {
			t.Fatalf("%s: %v", tc.to, err)
		}
		wantHeard(t, heard, tc.want)
	}
	// SendOnce and a retraction's own tap are as they were
	if _, err := c.SendOnce(msg.Message{ID: msg.NewID(), From: "air/claude.a1", To: "air/codex", Body: "once"}); err != nil {
		t.Fatal(err)
	}
	wantHeard(t, heard, "local")
	// the bus checking itself stays silent, local or not
	if _, err := c.Send(msg.Message{ID: msg.NewID(), From: "air/" + msg.ProbeSenderAgent, To: "air/" + msg.ProbeReaderAgent, Body: "probe", Prio: msg.PrioFYI, TTL: 60}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.WithLane().Send(msg.Message{ID: msg.NewTestID(), From: "air/claude.a1", To: "air/codex", Body: "lane", Prio: msg.PrioFYI, TTL: 60}); err != nil {
		t.Fatal(err)
	}
	wantHeard(t, heard)
}

// A message between two sessions of one machine, through a real node: it is the faint tick when the sender
// sends it, and the faint tick (in this machine's own voice) when the other session reads it; an approval from the same
// sender is not.
func TestTwoSessionsOfOneMachineTalkThroughARealNode(t *testing.T) {
	c, _, heard := soundRig(t, true)
	if _, err := c.Send(msg.Message{ID: msg.NewID(), From: "air/claude.a1", To: "air/codex.z9", Body: "can you look at this?"}); err != nil {
		t.Fatal(err)
	}
	wantHeard(t, heard, "local")
	if ms, err := c.Inbox("air/codex.z9", false); err != nil || len(ms) != 1 {
		t.Fatalf("%v %v", ms, err)
	}
	wantHeard(t, heard, "local@air")
	if _, err := c.Send(msg.Message{ID: msg.NewID(), From: "air/claude.a1", To: "air/human", Prio: msg.PrioUrgent, Body: msg.AskPrefix + "merge it?"}); err != nil {
		t.Fatal(err)
	}
	wantHeard(t, heard, "sent") // to the person: not chatter
	if _, err := c.Peek("air/human"); err != nil {
		t.Fatal(err)
	}
	wantHeard(t, heard, "approval@air!")
}
