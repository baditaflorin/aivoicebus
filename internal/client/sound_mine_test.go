package client_test

import (
	"fmt"
	"testing"

	"github.com/baditaflorin/aivoicebus/internal/client"
	"github.com/baditaflorin/aivoicebus/internal/config"
	"github.com/baditaflorin/aivoicebus/internal/msg"
)

// What this machine remembers sending (the outbox's record), as a test's own: per host, id to the identity that
// sent it. Anything the record does not hold is not this machine's.
func sentRecordOf(t *testing.T, book map[string]map[string]string) {
	t.Helper()
	old := client.SentRecord
	client.SentRecord = func(host string) map[string]string { return book[host] }
	t.Cleanup(func() { client.SentRecord = old })
}

const (
	mineTask  = "0000000a01" // a task air's claude sent to imac
	mineAsk   = "0000000a02" // a question another session of air (codex) sent to imac
	mineWork  = "0000000a03" // an answer air's worker sent
	theirTask = "0000000b01" // a task of mini's, which air only sees a claim of
)

// air is the machine of the person, which sent mineTask, mineAsk and mineWork lately.
func airSent(t *testing.T) {
	sentRecordOf(t, map[string]map[string]string{
		"air":  {mineTask: "air/claude.af4c", mineAsk: "air/codex.z9", mineWork: "air/codex.worker"},
		"mini": {theirTask: "mini/claude.c3"},
	})
}

func TestWhatComesBackToTheSenderIsClaimedOrAnswered(t *testing.T) {
	_, _, heard := soundRig(t, true)
	airSent(t)
	n := 0
	arrive := func(from string, mut func(*msg.Message)) msg.Message {
		n++
		m := msg.Message{ID: fmt.Sprintf("%010x", n+0x100), From: from, To: "air/claude.af4c", Body: "x", Verified: msg.VerifiedSigned}
		if mut != nil {
			mut(&m)
		}
		return m
	}
	re := func(id string, kind string) func(*msg.Message) {
		return func(m *msg.Message) { m.Re, m.Thread, m.Kind = id, id, kind }
	}
	with := func(fs ...func(*msg.Message)) func(*msg.Message) {
		return func(m *msg.Message) {
			for _, f := range fs {
				f(m)
			}
		}
	}
	urgent := func(m *msg.Message) { m.Prio = msg.PrioUrgent }
	body := func(b string) func(*msg.Message) { return func(m *msg.Message) { m.Body = b } }
	to := func(who string) func(*msg.Message) { return func(m *msg.Message) { m.To = who } }

	for name, tc := range map[string]struct {
		m    msg.Message
		want string // "" is silence
	}{
		// what comes back to something this machine sent
		"a claim of my task":                   {arrive("imac/claude.a1", re(mineTask, msg.KindClaim)), "claimed@imac"},
		"an answer to my task":                 {arrive("imac/claude.a1", re(mineTask, msg.KindAnswer)), "answered@imac"},
		"a plain reply to my message":          {arrive("imac/claude.a1", re(mineTask, "")), "answered@imac"},
		"the voice is the one who answered":    {arrive("mini/codex.c3", re(mineTask, msg.KindAnswer)), "answered@mini"},
		"a reply to another session of mine":   {arrive("imac/claude.a1", re(mineAsk, "")), "answered@imac"}, // the machine is the sender, not one session
		"a claim of another session's task":    {arrive("imac/claude.a1", re(mineAsk, msg.KindClaim)), "claimed@imac"},
		"a worker elsewhere takes my task":     {arrive("imac/worker", re(mineTask, msg.KindClaim)), "claimed@imac"}, // the case this is for
		"a worker elsewhere answers it":        {arrive("imac/codex.worker", re(mineTask, msg.KindAnswer)), "answered@imac"},
		"an answer from the person elsewhere":  {arrive("imac/human", re(mineTask, msg.KindAnswer)), "answered@imac"},
		"an unsigned reply of an older client": {arrive("imac/claude.a1", with(re(mineTask, msg.KindAnswer), func(m *msg.Message) { m.Verified = msg.VerifiedUnsigned })), "answered@imac"},

		// not mine: never a tap for a claim, and a reply is only the mail it was
		"a claim of someone else's task":     {arrive("imac/claude.a1", re(theirTask, msg.KindClaim)), ""},
		"a claim of a task nobody here sent": {arrive("imac/claude.a1", re("0000000c01", msg.KindClaim)), ""},
		"an answer to someone else's":        {arrive("imac/claude.a1", re(theirTask, msg.KindAnswer)), "received@imac"},
		"a message that answers nothing":     {arrive("imac/claude.a1", nil), "received@imac"},
		"a claim that names no task":         {arrive("imac/claude.a1", func(m *msg.Message) { m.Kind = msg.KindClaim }), ""},
		"a lease":                            {arrive("imac/claude.a1", re(mineTask, msg.KindLease)), ""},

		// a decline passes the task on: it is no claim, and it is not an answer
		"a decline of my task":                     {arrive("imac/claude.a1", with(re(mineTask, msg.KindProgress), body(msg.DeclineBody("not my repo")))), "received@imac"},
		"a question back is the mail it was":       {arrive("imac/claude.a1", re(mineTask, msg.KindQuestion)), "received@imac"},
		"a progress note is the mail it was":       {arrive("imac/claude.a1", with(re(mineTask, msg.KindProgress), body("step 2 of 5"))), "received@imac"},
		"a claim is not an answer to a claim":      {arrive("imac/claude.a1", re("0000000c02", msg.KindClaim)), ""},
		"someone's reply to the worker's message":  {arrive("imac/claude.a1", re(mineWork, msg.KindAnswer)), "received@imac"},
		"someone's claim of the worker's message":  {arrive("imac/claude.a1", re(mineWork, msg.KindClaim)), ""},
		"a message that is not what it says":       {arrive("imac/claude.a1", with(re(mineTask, msg.KindAnswer), func(m *msg.Message) { m.Verified = msg.VerifiedBad })), "received"},
		"a key that changed":                       {arrive("imac/claude.a1", with(re(mineTask, msg.KindAnswer), func(m *msg.Message) { m.Verified = msg.VerifiedChanged })), "received"},
		"a forged claim does not feel like a take": {arrive("imac/claude.a1", with(re(mineTask, msg.KindClaim), func(m *msg.Message) { m.Verified = msg.VerifiedBad })), ""},
		"a notice of the mesh":                     {arrive(msg.SystemHost+"/node", re(mineTask, msg.KindAnswer)), "received"},

		// a message that is something stronger keeps that event
		"an urgent reply":                 {arrive("imac/claude.a1", with(re(mineTask, msg.KindAnswer), urgent)), "urgent@imac!"},
		"an urgent claim":                 {arrive("imac/claude.a1", with(re(mineTask, msg.KindClaim), urgent)), "urgent@imac!"},
		"an answer that asks the human":   {arrive("imac/claude.a1", with(re(mineTask, msg.KindAnswer), to("air/human"), body(msg.AskPrefix+"which one?"))), "approval@imac"},
		"an answer that says it is stuck": {arrive("imac/claude.a1", with(re(mineTask, msg.KindAnswer), body(msg.StuckPrefix+"blocked on a token"))), "stuck@imac"},
		"a thread of mine that is done":   {arrive("imac/claude.a1", with(re(mineTask, msg.KindProgress), body(msg.StateBody(msg.StateDone, "merged")))), "done@imac"},
		"a thread of mine that is stuck":  {arrive("imac/claude.a1", with(re(mineTask, msg.KindProgress), body(msg.StateBody(msg.StateStuck, "no access")))), "stuck@imac"},
		"a thread of mine that was ended": {arrive("imac/claude.a1", re(mineTask, msg.KindEnd)), "ended@imac"},
		"a task in reply to mine":         {arrive("imac/claude.a1", with(re(mineTask, msg.KindTask))), "task@imac"},

		// the existing events keep their meaning for a thread that is not mine
		"another's thread that is done":   {arrive("imac/claude.a1", with(re(theirTask, msg.KindProgress), body(msg.StateBody(msg.StateDone, "")))), "done@imac"},
		"another's thread that is stuck":  {arrive("imac/claude.a1", with(re(theirTask, msg.KindProgress), body(msg.StateBody(msg.StateStuck, "")))), "stuck@imac"},
		"another's thread that was ended": {arrive("imac/claude.a1", re(theirTask, msg.KindEnd)), "ended@imac"},
	} {
		client.SoundReceived("air/claude.af4c", []msg.Message{tc.m})
		if tc.want == "" {
			if len(*heard) != 0 {
				t.Errorf("%s: heard %v, want nothing", name, *heard)
			}
			*heard = nil
			continue
		}
		if len(*heard) != 1 || (*heard)[0] != tc.want {
			t.Errorf("%s: heard %v, want %s", name, *heard, tc.want)
		}
		*heard = nil
	}
}

// The record is of the machine that reads, not of every machine this one has heard of: another machine's
// session cannot make a reply feel like mine because its record holds the id.
func TestOnlyWhatThisMachineSentIsMine(t *testing.T) {
	_, _, heard := soundRig(t, true)
	airSent(t)
	reply := msg.Message{ID: "0000000d01", From: "imac/claude.a1", To: "mini/claude.c3", Re: mineTask, Thread: mineTask, Kind: msg.KindAnswer, Body: "x", Verified: msg.VerifiedSigned}
	claim := msg.Message{ID: "0000000d02", From: "imac/claude.a1", To: "mini/claude.c3", Re: mineTask, Thread: mineTask, Kind: msg.KindClaim, Body: "x", Verified: msg.VerifiedSigned}
	client.SoundReceived("mini/claude.c3", []msg.Message{reply, claim}) // mini never sent mineTask
	wantHeard(t, heard, "received@imac")
	// air did; the record of what was felt is per machine (one HOME here stands for both), so these are other messages
	reply.ID, claim.ID = "0000000d05", "0000000d06"
	client.SoundReceived("air/claude.af4c", []msg.Message{reply, claim}) // one tap: the answer is more than the claim
	wantHeard(t, heard, "answered@imac")
	// no record at all (a process that never set one): what classify says, and a claim is the bus's own
	client.SentRecord = nil
	reply.ID, claim.ID = "0000000d03", "0000000d04"
	client.SoundReceived("air/claude.af4c", []msg.Message{reply, claim})
	wantHeard(t, heard, "received@imac")
	client.SoundReceived("air/claude.af4c", []msg.Message{claim})
	wantHeard(t, heard)
}

// A read with several arrivals taps once, for the most pressing: what is over (done) before an answer, an answer
// before a task taken, and any of them before plain mail.
func TestOneTapForWhatComesBackToo(t *testing.T) {
	_, _, heard := soundRig(t, true)
	airSent(t)
	n := 0
	mk := func(from string, mut func(*msg.Message)) msg.Message {
		n++
		m := msg.Message{ID: fmt.Sprintf("%010x", n+0x200), From: from, To: "air/claude.af4c", Body: "x"}
		mut(&m)
		return m
	}
	claim := func(m *msg.Message) { m.Re, m.Kind = mineTask, msg.KindClaim }
	answer := func(m *msg.Message) { m.Re, m.Kind = mineTask, msg.KindAnswer }
	done := func(m *msg.Message) {
		m.Re, m.Kind, m.Body = mineTask, msg.KindProgress, msg.StateBody(msg.StateDone, "")
	}
	plain := func(m *msg.Message) {}
	ended := func(m *msg.Message) { m.Re, m.Kind = mineTask, msg.KindEnd }
	task := func(m *msg.Message) { m.Kind = msg.KindTask }

	client.SoundReceived("air/claude.af4c", []msg.Message{mk("mini/claude.c3", plain), mk("imac/claude.a1", claim)})
	wantHeard(t, heard, "claimed@imac")
	client.SoundReceived("air/claude.af4c", []msg.Message{mk("imac/claude.a1", claim), mk("mini/claude.c3", answer), mk("laptop/claude.d4", plain)})
	wantHeard(t, heard, "answered@mini")
	client.SoundReceived("air/claude.af4c", []msg.Message{mk("mini/claude.c3", answer), mk("imac/claude.a1", done), mk("laptop/claude.d4", claim)})
	wantHeard(t, heard, "done@imac")
	client.SoundReceived("air/claude.af4c", []msg.Message{mk("imac/claude.a1", claim), mk("mini/claude.c3", ended)})
	wantHeard(t, heard, "claimed@imac")
	client.SoundReceived("air/claude.af4c", []msg.Message{mk("imac/claude.a1", answer), mk("mini/claude.c3", task)})
	wantHeard(t, heard, "task@mini")
}

// Once per message per machine: the claim that was felt is not felt again by a session that reads it later, by the
// listener, or by another session of the machine; a claim of someone else's task is not marked at all, so it cannot
// take anything from a session that reads it.
func TestAClaimIsFeltOncePerMachineWhoeverReadsIt(t *testing.T) {
	c, s, heard := soundRig(t, true)
	sentRecordOf(t, map[string]map[string]string{"air": {mineTask: "air/claude.af4c"}})
	if _, err := s.Send(msg.Message{ID: mineTask, From: "air/claude.af4c", To: "imac", Kind: msg.KindTask, Body: "do it"}); err != nil {
		t.Fatal(err)
	}
	// imac's session takes it: the claim goes to the task's sender, one session of air
	if _, err := s.Send(msg.Message{From: "imac/claude.a1", To: "air/claude.af4c", Re: mineTask, Thread: mineTask, Kind: msg.KindClaim, Body: "taking this"}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Inbox("air/claude.af4c", false); err != nil {
		t.Fatal(err)
	}
	wantHeard(t, heard, "claimed@imac")
	if claims := s.Thread(mineTask); len(claims) != 2 || !config.Told("sound-received", claims[1].ID) {
		t.Fatalf("the claim of my task is noted as felt: %v", claims)
	}
	if _, err := c.Inbox("air/claude.af4c", false); err != nil { // it is still unread: every prompt lists it
		t.Fatal(err)
	}
	wantHeard(t, heard)

	// a task of mini's, claimed by imac, reaches a session of air that mini copied: no tap, and nothing marked
	other, err := s.Send(msg.Message{From: "mini/claude.c3", To: "air/claude.af4c", Kind: msg.KindTask, Body: "not mine"})
	if err != nil {
		t.Fatal(err)
	}
	foreign, err := s.Send(msg.Message{From: "imac/claude.a1", To: "air/claude.af4c", Re: other.ID, Thread: other.Thread, Kind: msg.KindClaim, Body: "taking this"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Inbox("air/claude.af4c", false); err != nil {
		t.Fatal(err)
	}
	wantHeard(t, heard, "task@mini") // the task itself is heard as always; its claim is not a tap
	if config.Told("sound-received", foreign.ID) {
		t.Fatal("a claim of a task that is not this machine's was noted as heard: it is nobody's news, and noting it would be a lie")
	}
	if got := client.NoteHeard("air/codex.z9", []msg.Message{foreign}); len(got) != 0 {
		t.Fatalf("a claim of a task that is not this machine's is nobody's news: %v", got)
	}
}

// `aivoicebus listen` reads the mail of a session with a Silent client and taps through NoteHeard and TapArrivals:
// the same claim, in the same voice, as when the session reads it itself.
func TestTheListenerFeelsAClaimAndAnAnswerToo(t *testing.T) {
	c, s, heard := soundRig(t, true)
	c.Silent = true
	sentRecordOf(t, map[string]map[string]string{"air": {mineTask: "air/claude.af4c"}})
	if _, err := s.Send(msg.Message{ID: mineTask, From: "air/claude.af4c", To: "imac", Kind: msg.KindTask, Body: "do it"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Send(msg.Message{From: "imac/claude.a1", To: "air/claude.af4c", Re: mineTask, Thread: mineTask, Kind: msg.KindClaim, Body: "taking this"}); err != nil {
		t.Fatal(err)
	}
	peeked, err := c.Peek("air/claude.af4c")
	if err != nil || len(peeked) != 1 {
		t.Fatalf("%v %v", peeked, err)
	}
	wantHeard(t, heard) // the look itself is silent
	fresh := client.NoteHeard("air", peeked)
	if len(fresh) != 1 {
		t.Fatalf("the claim of my task is news to the listener: %v", fresh)
	}
	client.TapArrivals("air", fresh)
	wantHeard(t, heard, "claimed@imac")

	// the answer comes, and later a session reads the same mail: nothing twice
	if _, err := s.Send(msg.Message{From: "imac/claude.a1", To: "air/claude.af4c", Re: mineTask, Thread: mineTask, Kind: msg.KindAnswer, Body: "done, it was the cache"}); err != nil {
		t.Fatal(err)
	}
	peeked, _ = c.Peek("air/claude.af4c")
	fresh = client.NoteHeard("air", peeked)
	if len(fresh) != 1 || fresh[0].Kind != msg.KindAnswer {
		t.Fatalf("only the answer is new now: %v", fresh)
	}
	client.TapArrivals("air", fresh)
	wantHeard(t, heard, "answered@imac")
	client.SoundReceived("air/claude.af4c", peeked)
	wantHeard(t, heard)
}

// Whatever hands TapArrivals its news (NoteHeard does not let these through, but the listener and a test may call it
// with anything), a claim of a task that is not this machine's and a lease are never a tap of their own.
func TestTapArrivalsNeverTapsForTheBusTalkingToItself(t *testing.T) {
	_, _, heard := soundRig(t, true)
	airSent(t)
	foreign := msg.Message{ID: "0000000e01", From: "imac/claude.a1", To: "air/claude.af4c", Re: theirTask, Thread: theirTask, Kind: msg.KindClaim, Prio: msg.PrioUrgent, Body: "taking this"}
	lease := msg.Message{ID: "0000000e02", From: "imac/claude.a1", To: "air/claude.af4c", Re: mineTask, Kind: msg.KindLease, Body: "x"}
	client.TapArrivals("air", []msg.Message{foreign, lease}) // an urgent foreign claim is no more of a tap than a plain one
	wantHeard(t, heard)
	mine := foreign
	mine.ID, mine.Re, mine.Prio = "0000000e03", mineTask, ""
	client.TapArrivals("air", []msg.Message{foreign, lease, mine})
	wantHeard(t, heard, "claimed@imac")
}
