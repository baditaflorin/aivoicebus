package listen

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/baditaflorin/aivoicebus/internal/client"
	"github.com/baditaflorin/aivoicebus/internal/config"
	"github.com/baditaflorin/aivoicebus/internal/msg"
)

// fakeSource is the nodes, as far as the listener asks of them. It has no way to acknowledge or send: the
// Source interface does not either, which is the guarantee that the listener never does.
type fakeSource struct {
	healths   []msg.Health
	health    msg.Health
	roster    []msg.RosterEntry
	inbox     map[string][]msg.Message
	err       error // every call fails with it while set
	peekErr   error // only the reading of an inbox fails
	rosterErr error // only the roster fails

	peeked []string
	calls  map[string]int
}

func (f *fakeSource) count(name string) { f.calls[name]++ }

func (f *fakeSource) Health() (msg.Health, error) {
	f.count("health")
	return f.health, f.err
}

func (f *fakeSource) Healths() ([]msg.Health, error) {
	f.count("healths")
	return f.healths, f.err
}

func (f *fakeSource) RosterSince(time.Time) ([]msg.RosterEntry, error) {
	f.count("roster")
	if f.err != nil {
		return nil, f.err
	}
	return f.roster, f.rosterErr
}

func (f *fakeSource) Peek(me string) ([]msg.Message, error) {
	f.count("peek")
	if f.err != nil {
		return nil, f.err
	}
	if f.peekErr != nil {
		return nil, f.peekErr
	}
	f.peeked = append(f.peeked, me)
	return f.inbox[me], nil
}

// rig is a listener on a Mac called imac, with a clock and a recorder of taps, and a HOME of its own (the
// record of messages already tapped for is kept there).
type rig struct {
	t       *testing.T
	l       *Listener
	src     *fakeSource
	now     time.Time
	enabled bool
	taps    []bool          // one entry per tap, true when it was asked for as urgent
	news    [][]msg.Message // what each tap was handed: the messages that were news
	hosts   []string        // the machine name each tap was handed with
	saves   []State
	logs    []string
	opens   int
}

func newRig(t *testing.T) *rig {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	node := msg.Health{Node: "n1", Messages: 10, Features: []string{msg.FeatureInboxPeek}}
	r := &rig{t: t, enabled: true, now: time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC),
		src: &fakeSource{health: node, healths: []msg.Health{node}, inbox: map[string][]msg.Message{}, calls: map[string]int{}}}
	r.l = New("imac", func() (Source, error) { r.opens++; return r.src, nil })
	r.l.Now = func() time.Time { return r.now }
	r.l.Rand = func() float64 { return 0.5 } // the middle of every jitter: exactly the nominal gap
	r.l.Enabled = func() bool { return r.enabled }
	r.l.Tap = func(host string, fresh []msg.Message) {
		r.hosts = append(r.hosts, host)
		r.news = append(r.news, fresh)
		r.taps = append(r.taps, slices.ContainsFunc(fresh, func(m msg.Message) bool { return m.Prio == msg.PrioUrgent }))
	}
	r.l.Save = func(s State) { r.saves = append(r.saves, s) }
	r.l.Logf = func(format string, a ...any) { r.logs = append(r.logs, fmt.Sprintf(format, a...)) }
	return r
}

// mail is an unread message that arrived age ago, for the person of imac.
func (r *rig) mail(id, from string, age time.Duration) msg.Message {
	return msg.Message{ID: id, From: from, To: "imac/human", Body: "BODY-" + id, At: r.now.Add(-age), Prio: msg.PrioAsk}
}

func (r *rig) deliver(to string, ms ...msg.Message) { r.src.inbox[to] = append(r.src.inbox[to], ms...) }

// step is one look, then 3 seconds pass.
func (r *rig) step() time.Duration {
	d := r.l.Step()
	r.now = r.now.Add(3 * time.Second)
	return d
}

// another message arrived on the node: its count moves, which is what makes the listener read the inboxes.
func (r *rig) bump() { r.src.health.Messages++ }

func (r *rig) wantTaps(want ...bool) {
	r.t.Helper()
	if !slices.Equal(r.taps, want) {
		r.t.Fatalf("taps = %v, want %v", r.taps, want)
	}
	r.taps = nil
}

// The tap is handed the news itself, not a flag, so it can tell what arrived (a task, a stuck agent, a question
// for the person) and whom it came from: the same tap, in the same voice, as when a session reads that mail.
func TestTheTapIsHandedWhatIsNewSoItCanTellItApartAndGiveItsSendersVoice(t *testing.T) {
	r := newRig(t)
	r.src.roster = []msg.RosterEntry{{Me: "imac/claude.a1", Seen: r.now}}
	task := msg.Message{ID: "t1", From: "mac14/claude.b2", To: "imac/claude.a1", Kind: msg.KindTask, Prio: msg.PrioUrgent, Body: "do it", At: r.now.Add(-time.Second)}
	r.deliver("imac/claude.a1", task)
	r.deliver("imac/human", r.mail("m1", "ipad/codex", time.Second))
	r.step()
	r.wantTaps(true) // one tap for both
	if len(r.news) != 1 || len(r.news[0]) != 2 {
		t.Fatalf("both are news, in one tap: %v", r.news)
	}
	got := map[string]msg.Message{}
	for _, m := range r.news[0] {
		got[m.ID] = m
	}
	if got["t1"].Kind != msg.KindTask || got["t1"].From != "mac14/claude.b2" || got["m1"].From != "ipad/codex" {
		t.Fatalf("what the tap needs to tell them apart, and whom they came from, is there: %v", got)
	}
	r.news = nil

	// what is not news is not handed over
	r.bump()
	r.step()
	if len(r.news) != 0 {
		t.Fatalf("a message already tapped for is not handed again: %v", r.news)
	}
}

// What comes back to a task this Mac sent is news to the listener too, with no session reading it: the claim of a task of
// this machine's (the one protocol message that is told), an answer, and nothing for a claim of someone else's task. The
// tap is given this machine's name, which is whose record of what it sent says what a reply is a reply to.
func TestWhatComesBackToATaskThisMacSentIsNewsToTheListenerToo(t *testing.T) {
	r := newRig(t)
	old := client.SentRecord
	client.SentRecord = func(host string) map[string]string {
		if host == "imac" {
			return map[string]string{"mine000001": "imac/claude.a1"}
		}
		return nil
	}
	t.Cleanup(func() { client.SentRecord = old })
	var hosts []string
	tap := r.l.Tap
	r.l.Tap = func(host string, fresh []msg.Message) { hosts = append(hosts, host); tap(host, fresh) }
	r.src.roster = []msg.RosterEntry{{Me: "imac/claude.a1", Seen: r.now}}

	back := func(id, from, re, kind string, age time.Duration) msg.Message {
		return msg.Message{ID: id, From: from, To: "imac/claude.a1", Re: re, Thread: re, Kind: kind, Body: "BODY-" + id, At: r.now.Add(-age), Prio: msg.PrioAsk}
	}
	// a claim of a task of someone else's, and one of mine that is a day old: nothing is news, nothing is noted
	r.deliver("imac/claude.a1", back("theirclaim", "mac14/claude.b2", "theirs0001", msg.KindClaim, time.Second), back("oldclaim", "mac14/claude.b2", "mine000001", msg.KindClaim, 24*time.Hour))
	r.step()
	r.wantTaps()
	for _, id := range []string{"theirclaim", "oldclaim"} {
		if config.Told("sound-received", id) {
			t.Errorf("%s was noted as heard", id)
		}
	}
	// the claim of mine is news, with this machine's name for the tap, and noted once
	claim := back("claim", "mac14/claude.b2", "mine000001", msg.KindClaim, time.Second)
	r.deliver("imac/claude.a1", claim)
	r.bump()
	r.step()
	r.wantTaps(false)
	if len(r.news) != 1 || len(r.news[0]) != 1 || r.news[0][0].ID != "claim" || !slices.Equal(hosts, []string{"imac"}) {
		t.Fatalf("the claim is handed to the tap, with this machine's name: %v %v", r.news, hosts)
	}
	if !config.Told("sound-received", "claim") {
		t.Fatal("the claim is noted in the record sessions share, so a session that reads it stays silent")
	}
	r.bump()
	r.step()
	r.wantTaps() // still unread, not tapped again
	// then the answer
	r.deliver("imac/claude.a1", back("answer", "mac14/claude.b2", "mine000001", msg.KindAnswer, time.Second))
	r.bump()
	r.step()
	r.wantTaps(false)
	if len(r.news) != 2 || r.news[1][0].ID != "answer" {
		t.Fatalf("%v", r.news)
	}
}

func TestANewMessageTapsOnceAndNotAgainWhileItStaysUnread(t *testing.T) {
	r := newRig(t)
	r.deliver("imac/human", r.mail("m1", "air/claude.a1", time.Minute))
	r.step()
	r.wantTaps(false)
	if !config.Told("sound-received", "m1") {
		t.Fatal("the message is noted in the record sessions share")
	}
	// it is still unread (the listener never acknowledges): a count that moved reads it again, and a
	// sweep after the quiet interval does too, and neither taps
	r.bump()
	r.step()
	r.now = r.now.Add(SweepEvery)
	r.step()
	r.wantTaps()
	if r.src.calls["peek"] < 3 {
		t.Fatalf("the inbox was read again each time: %v", r.src.calls)
	}
	// a second message is news again
	r.deliver("imac/human", r.mail("m2", "air/claude.a1", time.Second))
	r.bump()
	r.step()
	r.wantTaps(false)
}

func TestAMessageASessionAlreadyHeardIsNotTapped(t *testing.T) {
	r := newRig(t)
	config.NoteTold("sound-received", "m1") // what client.Inbox leaves when a session read it first
	r.deliver("imac/human", r.mail("m1", "air/claude.a1", time.Minute))
	r.step()
	r.wantTaps()
}

func TestSeveralNewMessagesAreOneTapAndAnUrgentOneSaysSo(t *testing.T) {
	r := newRig(t)
	urgent := r.mail("m2", "air/claude.a1", time.Minute)
	urgent.Prio = msg.PrioUrgent
	r.deliver("imac/human", r.mail("m1", "air/claude.a1", time.Minute), urgent, r.mail("m3", "ipad/codex", time.Minute))
	r.step()
	r.wantTaps(true) // one, and urgent: quiet hours let it through
	if st := r.l.State(); st.Fresh != 3 || st.Taps != 1 {
		t.Fatalf("three messages, one tap: %+v", st)
	}
}

func TestWhatIsNotNewsMakesNoTapAndIsNotNoted(t *testing.T) {
	r := newRig(t)
	retracted := r.mail("retracted", "air/claude.a1", time.Minute)
	at := r.now
	retracted.Retracted = &msg.Retraction{At: at}
	claim := r.mail("claim", "air/claude.a1", time.Minute)
	claim.Kind = msg.KindClaim
	lease := r.mail("lease", "air/claude.a1", time.Minute)
	lease.Kind = msg.KindLease
	r.deliver("imac/human",
		r.mail("own", "imac/human", time.Minute),                  // the person wrote it: no need to tell them
		r.mail("probe", "air/"+msg.ProbeSenderAgent, time.Minute), // the bus checking itself
		r.mail("old", "air/claude.a1", FreshFor+time.Minute),      // a Mac that slept, a backlog: not "just arrived"
		retracted, claim, lease)
	r.step()
	r.wantTaps()
	for _, id := range []string{"own", "probe", "old", "retracted", "claim", "lease"} {
		if config.Told("sound-received", id) {
			t.Errorf("%s was noted as heard: a session that reads it would then stay silent too", id)
		}
	}
	// a message from the future (clocks differ) is news, an hour old to the minute still is
	r.deliver("imac/human", r.mail("ahead", "air/claude.a1", -2*time.Minute), r.mail("hour", "air/claude.a1", FreshFor))
	r.bump()
	r.step()
	r.wantTaps(false)
	if st := r.l.State(); st.Fresh != 2 {
		t.Fatalf("both are news: %+v", st)
	}
}

func TestEveryLiveSessionOfThisMachineIsReadAndNobodyElse(t *testing.T) {
	r := newRig(t)
	seen := func(ago time.Duration, me string) msg.RosterEntry {
		return msg.RosterEntry{Me: me, Seen: r.now.Add(-ago)}
	}
	r.src.roster = []msg.RosterEntry{
		seen(time.Hour, "imac/claude.old"), // newest first: this one is last
		seen(time.Minute, "imac/claude.new"),
		seen(3*time.Hour, "imac/codex.gone"),            // not heard from within RoleLive
		seen(time.Minute, "air/claude.other"),           // another machine's session
		seen(time.Minute, "imac/"+msg.ProbeReaderAgent), // a join probe is no session
		seen(time.Minute, "imac/human"),                 // the person is read in any case, once
		seen(2*time.Minute, "imac/claude.new"),          // listed twice
		{Me: "imac", Seen: r.now},                       // not an identity of a session
	}
	r.step()
	want := []string{"imac/human", "imac/claude.new", "imac/claude.old"}
	if r.l.State().Watching == nil || !slices.Equal(r.l.State().Watching, want) {
		t.Fatalf("watching %v, want %v", r.l.State().Watching, want)
	}
	if !slices.Equal(r.src.peeked, want) {
		t.Fatalf("peeked %v, want %v", r.src.peeked, want)
	}
	// the person's identity always comes first, and a message that two identities both see is one message
	r.src.peeked = nil
	m := r.mail("shared", "air/claude.a1", time.Minute)
	r.deliver("imac/human", m)
	r.deliver("imac/claude.new", m)
	r.bump()
	r.step()
	if st := r.l.State(); st.Fresh != 1 || st.Taps != 1 {
		t.Fatalf("one message: %+v", st)
	}
}

func TestTheRosterIsCappedAndAnUnreadableOneLeavesTheLastList(t *testing.T) {
	r := newRig(t)
	for i := range 20 {
		r.src.roster = append(r.src.roster, msg.RosterEntry{Me: "imac/claude." + string(rune('a'+i)), Seen: r.now.Add(-time.Duration(i) * time.Second)})
	}
	r.step()
	if got := len(r.l.State().Watching); got != MaxSessions+1 {
		t.Fatalf("the person and at most %d sessions: %d", MaxSessions, got)
	}
	// a roster that cannot be read leaves the person's mail read, with the sessions it had
	r.src.rosterErr = errors.New("no roster")
	r.src.peeked = nil
	r.bump()
	r.step()
	if got := len(r.l.State().Watching); got != MaxSessions+1 || len(r.src.peeked) != MaxSessions+1 {
		t.Fatalf("watching %d, peeked %d", got, len(r.src.peeked))
	}
	if r.l.State().Mode != ModeListening {
		t.Fatalf("a roster that is missing is not a look that failed: %+v", r.l.State())
	}
}

func TestASessionThatJustStartedIsLookedAtForTheMailThatJustCame(t *testing.T) {
	r := newRig(t)
	r.step() // the first look: nobody on the roster yet but the person
	r.wantTaps()
	// a session starts, and a moment later (well inside a minute) mail for it arrives
	r.src.roster = []msg.RosterEntry{{Me: "imac/claude.new1", Seen: r.now}}
	r.deliver("imac/claude.new1", msg.Message{ID: "m1", From: "air/claude.a1", To: "imac/claude.new1", At: r.now, Prio: msg.PrioAsk})
	r.bump()
	r.step()
	r.wantTaps(false)
	if !slices.Contains(r.src.peeked, "imac/claude.new1") {
		t.Fatalf("the session's inbox was not looked at: %v", r.src.peeked)
	}
}

func TestTheInboxesAreReadWhenTheNodeSaysSomethingArrivedOrNowAndThen(t *testing.T) {
	r := newRig(t)
	r.step()
	if r.src.calls["peek"] != 1 {
		t.Fatalf("the first look reads: %v", r.src.calls)
	}
	for range 5 {
		r.step() // the same count: one small health read each, no inbox
	}
	if r.src.calls["peek"] != 1 || r.src.calls["health"] != 6 {
		t.Fatalf("nothing new on the node, so nothing is read: %v", r.src.calls)
	}
	r.bump()
	r.step()
	if r.src.calls["peek"] != 2 {
		t.Fatalf("a count that moved is read: %v", r.src.calls)
	}
	r.now = r.now.Add(SweepEvery)
	r.step()
	if r.src.calls["peek"] != 3 {
		t.Fatalf("and so is a node that said nothing for SweepEvery: %v", r.src.calls)
	}
	// a node that answers as another one is a different count: read
	r.src.health.Node = "n2"
	r.step()
	if r.src.calls["peek"] != 4 {
		t.Fatalf("%v", r.src.calls)
	}
}

func TestAReadThatFailedIsTriedAgainNotForgotten(t *testing.T) {
	r := newRig(t)
	r.step()
	r.bump()
	r.deliver("imac/human", r.mail("m1", "air/claude.a1", time.Second))
	r.src.peekErr = errors.New("connection refused")
	r.step()
	r.wantTaps()
	r.src.peekErr = nil
	r.step() // the count it saw when the read failed was not kept: it reads now, though the count did not move since
	r.wantTaps(false)
}

func TestTheMessagePeekIsNotUsedOnANodeThatCannotDoIt(t *testing.T) {
	r := newRig(t)
	r.src.healths = []msg.Health{
		{Node: "new", Version: "0.17.0", Features: []string{msg.FeatureInboxPeek}},
		{Node: "old\nnode", Version: "0.9.0"}, // a node from before inbox-peek: a peek would make the reader a session
	}
	r.deliver("imac/human", r.mail("m1", "air/claude.a1", time.Second))
	if d := r.step(); d != OldNodesEvery {
		t.Fatalf("it looks again later: %v", d)
	}
	if r.src.calls["peek"]+r.src.calls["roster"]+r.src.calls["health"] != 0 {
		t.Fatalf("nothing is read, and the roster is not asked either: %v", r.src.calls)
	}
	st := r.l.State()
	if st.Mode != ModeWaiting || st.Problem != ProblemOldNodes || !strings.Contains(st.Note, "marking the reader present") || !strings.Contains(st.Note, "old node") || strings.Contains(st.Note, "\n") {
		t.Fatalf("it says plainly what it does and which node: %+v", st)
	}
	if len(r.taps) != 0 || config.Told("sound-received", "m1") {
		t.Fatal("no tap, and nothing noted")
	}
	// the node is updated: the next look at the nodes finds it, and reads
	r.src.healths = []msg.Health{{Node: "new", Features: []string{msg.FeatureInboxPeek}}, {Node: "old", Features: []string{msg.FeatureInboxPeek}}}
	r.now = r.now.Add(OldNodesEvery)
	r.step()
	r.wantTaps(false)
	if st := r.l.State(); st.Mode != ModeListening || st.Problem != "" {
		t.Fatalf("%+v", st)
	}
	if got := strings.Join(r.logs, "|"); !strings.Contains(got, "cannot be looked at") || !strings.Contains(got, "can be looked at now") {
		t.Fatalf("said when it started and when it ended: %q", got)
	}
}

func TestNodesAreAskedWhetherTheyCanBeLookedAtOnlyNowAndThen(t *testing.T) {
	r := newRig(t)
	r.step()
	r.step()
	r.step()
	if r.src.calls["healths"] != 1 {
		t.Fatalf("%v", r.src.calls)
	}
	r.now = r.now.Add(FeatureEvery)
	r.step()
	if r.src.calls["healths"] != 2 {
		t.Fatalf("%v", r.src.calls)
	}
}

func TestOffMeansNothingIsAskedOfTheMesh(t *testing.T) {
	r := newRig(t)
	r.enabled = false
	r.deliver("imac/human", r.mail("m1", "air/claude.a1", time.Second))
	if d := r.step(); d != IdleEvery {
		t.Fatalf("it looks at the setting again later: %v", d)
	}
	if len(r.src.calls) != 0 || r.opens != 0 {
		t.Fatalf("not a request, not even a client: %v, %d opens", r.src.calls, r.opens)
	}
	if st := r.l.State(); st.Mode != ModeIdle || !strings.Contains(st.Note, "taps are off") {
		t.Fatalf("%+v", st)
	}
	if config.Told("sound-received", "m1") {
		t.Fatal("what arrived while taps were off is not noted: it taps when they are turned on")
	}
	r.enabled = true
	r.step()
	r.wantTaps(false)
}

func TestTheGapBetweenLooksIsTwoToThreeSecondsWhileTheMeshAnswers(t *testing.T) {
	r := newRig(t)
	for _, rnd := range []float64{0, 0.25, 0.999999} {
		r.l.Rand = func() float64 { return rnd }
		d := r.l.Step()
		if d < PollMin || d > PollMax {
			t.Errorf("rand %v: %v", rnd, d)
		}
	}
	r.l.Rand = func() float64 { return 0 }
	if d := r.l.Step(); d != PollMin {
		t.Errorf("%v", d)
	}
}

func TestAFailedLookBacksOffExponentiallyToAMinuteWithJitterAndStartsOverOnSuccess(t *testing.T) {
	r := newRig(t)
	r.src.err = errors.New("connection refused")
	var got []time.Duration
	for range 7 {
		got = append(got, r.step())
	}
	want := []time.Duration{5 * time.Second, 10 * time.Second, 20 * time.Second, 40 * time.Second, 60 * time.Second, 60 * time.Second, 60 * time.Second}
	if !slices.Equal(got, want) {
		t.Fatalf("gaps %v, want %v", got, want)
	}
	// jitter: up to 20% either way, and never past the cap
	r.l.Rand = func() float64 { return 0 }
	if d := r.l.Step(); d != 48*time.Second {
		t.Fatalf("%v", d)
	}
	r.l.Rand = func() float64 { return 0.999999 }
	if d := r.l.Step(); d != 60*time.Second {
		t.Fatalf("%v", d)
	}
	r.l.Rand = func() float64 { return 0.5 }
	r.l.fails = 0
	r.src.err = nil
	if d := r.step(); d < PollMin || d > PollMax {
		t.Fatalf("answered again: %v", d)
	}
	r.src.err = errors.New("timeout")
	if d := r.step(); d != BackoffFirst {
		t.Fatalf("a new failure starts from the first gap: %v", d)
	}
	st := r.l.State()
	if st.Mode != ModeBackoff || st.Failures != 10 || st.LastError == "" || st.Rounds != 1 {
		t.Fatalf("%+v", st)
	}
	// it says so once when it starts, and once when it ends
	n := len(r.logs)
	r.src.err = nil
	r.step()
	if len(r.logs) != n+1 || r.logs[len(r.logs)-1] != "the mesh answers again" {
		t.Fatalf("logs %q", r.logs)
	}
}

func TestALimitedNodeIsGivenTheTimeItAsksFor(t *testing.T) {
	r := newRig(t)
	r.src.err = &client.StatusError{Code: 429, Status: "429 Too Many Requests", RetryAfter: 3 * time.Minute}
	if d := r.step(); d != 3*time.Minute {
		t.Fatalf("%v", d)
	}
}

func TestARefusedTokenIsSaidOnceBacksOffAtOnceAndIsPickedUpWhenRepaired(t *testing.T) {
	r := newRig(t)
	r.src.err = &client.StatusError{Code: 401, Status: "401 Unauthorized", Text: "bad token"}
	for range 4 {
		if d := r.step(); d != BackoffMax {
			t.Fatalf("only a person can fix a token, so it does not hurry: %v", d)
		}
	}
	st := r.l.State()
	if st.Mode != ModeBackoff || st.Problem != ProblemToken || !strings.Contains(st.Note, "token") {
		t.Fatalf("%+v", st)
	}
	if len(r.logs) != 1 {
		t.Fatalf("said once, not at every look: %q", r.logs)
	}
	if r.opens != 4 {
		t.Fatalf("the client is built again each time, which reads the token file again: %d", r.opens)
	}
	if r.src.calls["peek"] != 0 {
		t.Fatalf("nothing was read: %v", r.src.calls)
	}
	r.src.err = nil // the token was put right
	r.step()
	if st := r.l.State(); st.Mode != ModeListening || st.Problem != "" {
		t.Fatalf("%+v", st)
	}
	if err := r.l.Err(); err != nil {
		t.Fatal(err)
	}
}

func TestNoTokenAndNoNodeAreProblemsOfTheirOwnAndNeverSpin(t *testing.T) {
	r := newRig(t)
	var open func() (Source, error)
	r.l.Open = func() (Source, error) { r.opens++; return open() }
	for _, c := range []struct {
		err     error
		problem string
	}{{ErrNoToken, ProblemToken}, {client.ErrNoURL, ProblemNoNodes}} {
		open = func() (Source, error) { return nil, c.err }
		if d := r.step(); d != BackoffMax {
			t.Errorf("%v: %v", c.err, d)
		}
		if st := r.l.State(); st.Problem != c.problem || st.Mode != ModeBackoff || !errors.Is(r.l.Err(), c.err) {
			t.Errorf("%+v", st)
		}
	}
	if len(r.src.calls) != 0 {
		t.Fatalf("no client, so no request: %v", r.src.calls)
	}
}

func TestAMacThatSleptStartsAgainAtOnceAndReadsWhatArrived(t *testing.T) {
	r := newRig(t)
	r.step()
	peeks := r.src.calls["peek"]
	// a process is frozen while the Mac sleeps, and its clock for timers stops: the wall clock is what says
	// it happened. A short pause is not a sleep ...
	r.now = r.now.Add(time.Minute)
	r.step()
	if r.src.calls["peek"] != peeks {
		t.Fatalf("a pause under WakeGap reads nothing new: %v", r.src.calls)
	}
	// ... but over WakeGap (and under the time the inboxes are read anyway) it forgets what it knew: the
	// nodes may have changed, and mail may have come in that the node's count says nothing of
	r.now = r.now.Add(WakeGap + time.Second)
	r.step()
	if r.src.calls["peek"] != peeks+1 {
		t.Fatalf("a sleep reads the inboxes again: %v", r.src.calls)
	}

	// asleep in the middle of a backoff: the network takes a few seconds to come back, so the first failed
	// look after the wake is retried soon, not after the minute the backoff had grown to
	r.src.err = errors.New("no route to host")
	var last time.Duration
	for range 5 {
		last = r.step()
	}
	if last != BackoffMax {
		t.Fatalf("grown to the cap: %v", last)
	}
	r.now = r.now.Add(8 * time.Hour)
	if d := r.step(); d != BackoffFirst {
		t.Fatalf("no backoff is carried over a sleep: %v", d)
	}
	r.src.err = nil
	r.deliver("imac/human", r.mail("m1", "air/claude.a1", 3*time.Minute))
	r.step()
	r.wantTaps(false) // mail that came in while it slept, and is recent, taps once

	// mail from two hours before the Mac woke is not news
	r.now = r.now.Add(8 * time.Hour)
	r.deliver("imac/human", r.mail("night", "air/claude.a1", 2*time.Hour))
	r.step()
	r.wantTaps()
}

func TestItKeepsNoTextAndNoIdInItsState(t *testing.T) {
	r := newRig(t)
	r.src.roster = []msg.RosterEntry{{Me: "imac/claude.a1", Seen: r.now}}
	r.deliver("imac/human", r.mail("secretid42", "air/claude.a1", time.Second))
	r.step()
	if len(r.saves) == 0 {
		t.Fatal("the state is handed on")
	}
	b, _ := json.Marshal(r.saves)
	for _, leak := range []string{"BODY-", "secretid42"} {
		if strings.Contains(string(b), leak) {
			t.Fatalf("%q reached the state: %s", leak, b)
		}
	}
	st := r.saves[len(r.saves)-1]
	if st.Taps != 1 || st.LastTap.IsZero() || st.LastPoll.IsZero() || !slices.Equal(st.Watching, []string{"imac/human", "imac/claude.a1"}) || st.Started.IsZero() {
		t.Fatalf("%+v", st)
	}
}

func TestTheStateIsWrittenWhenItChangesAndNowAndThenOtherwise(t *testing.T) {
	r := newRig(t)
	r.step()
	n := len(r.saves)
	if n == 0 {
		t.Fatal("the first look is written")
	}
	r.step()
	r.step()
	if len(r.saves) != n {
		t.Fatalf("a look that changed nothing writes nothing: %d writes", len(r.saves)-n)
	}
	r.now = r.now.Add(heartbeat)
	r.step()
	if len(r.saves) != n+1 {
		t.Fatalf("a heartbeat tells `listen status` it is alive: %d", len(r.saves))
	}
	r.l.Stop()
	if st := r.saves[len(r.saves)-1]; st.Mode != ModeStopped {
		t.Fatalf("%+v", st)
	}
}

func TestWhatWasSeenIsForgottenAfterAWhile(t *testing.T) {
	r := newRig(t)
	r.deliver("imac/human", r.mail("m1", "air/claude.a1", time.Second))
	r.step()
	if len(r.l.seen) != 1 {
		t.Fatalf("%v", r.l.seen)
	}
	r.now = r.now.Add(seenFor + time.Minute)
	r.src.inbox = map[string][]msg.Message{}
	r.step()
	r.now = r.now.Add(SweepEvery)
	r.step()
	if len(r.l.seen) != 0 {
		t.Fatalf("the memory stays small: %v", r.l.seen)
	}
}

func TestRunLooksUntilStoppedAndEndsWhenTheProgramWasReplaced(t *testing.T) {
	r := newRig(t)
	ctx, stop := context.WithCancel(context.Background())
	ticks := 0
	r.l.Tick = func() { ticks++ }
	looked := make(chan struct{}, 1)
	r.l.Save = func(s State) {
		r.saves = append(r.saves, s)
		select {
		case looked <- struct{}{}:
		default:
		}
	}
	done := make(chan error, 1)
	go func() { done <- r.l.Run(ctx) }()
	<-looked // the first look is at once
	stop()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if ticks == 0 {
		t.Fatal("the periodic auto-update check runs between looks")
	}
	if st := r.saves[len(r.saves)-1]; st.Mode != ModeStopped {
		t.Fatalf("it says it stopped: %+v", st)
	}

	r = newRig(t)
	r.l.Replaced = func() bool { return true }
	if err := r.l.Run(context.Background()); !errors.Is(err, ErrReplaced) {
		t.Fatalf("%v", err)
	}
	if len(r.src.calls) != 0 {
		t.Fatal("it stops between looks, before the next one")
	}
}

func TestOnlyOneListenerRunsAtATime(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	if Running() {
		t.Fatal("none yet, and asking creates nothing")
	}
	release, err := Acquire()
	if err != nil {
		t.Fatal(err)
	}
	if !Running() {
		t.Fatal("the lock is held")
	}
	// flock locks belong to an open file description, so a second open in this process finds it held too
	if _, err := Acquire(); !errors.Is(err, ErrRunning) {
		t.Fatalf("a second listener would tap twice: %v", err)
	}
	release()
	if Running() {
		t.Fatal("released")
	}
	if _, err := Acquire(); err != nil {
		t.Fatalf("and it can be taken again: %v", err)
	}
}

func TestTheStateRoundTripsAndAMissingOrBrokenOneIsNone(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	if _, ok := LoadState(); ok {
		t.Fatal("nothing saved")
	}
	want := State{Mode: ModeListening, Taps: 2, Fresh: 3, Watching: []string{"imac/human"}, Updated: time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)}
	if err := SaveState(want); err != nil {
		t.Fatal(err)
	}
	got, ok := LoadState()
	if !ok || got.Mode != want.Mode || got.Taps != 2 || !slices.Equal(got.Watching, want.Watching) || !got.Updated.Equal(want.Updated) {
		t.Fatalf("%+v %v", got, ok)
	}
	if age, alive := got.Age(want.Updated.Add(time.Minute)); age != time.Minute || !alive {
		t.Fatalf("%v %v", age, alive)
	}
	if _, alive := got.Age(want.Updated.Add(time.Hour)); alive {
		t.Fatal("an hour old is not alive")
	}
	ClearState()
	if _, ok := LoadState(); ok {
		t.Fatal("cleared")
	}
}

// Mail from another session of this same Mac used to be left alone (a Mac does not receive what it sent). It is
// news now: agents talking among themselves on a laptop tap `local`, the faint tick, with no session reading. The
// listener only counts it and hands it to the tap with this machine's name, which is what lets the tap tell
// it from mail of another machine (client.TapArrivals does that, and has the tests for it).
func TestMailFromAnotherSessionOfThisMacIsNewsAndIsHandedOverWithThisMachinesName(t *testing.T) {
	r := newRig(t)
	r.src.roster = []msg.RosterEntry{{Me: "imac/claude.a1", Seen: r.now}, {Me: "imac/claude.b2", Seen: r.now}}
	chat := msg.Message{ID: "c1", From: "imac/claude.b2", To: "imac/claude.a1", Body: "can you look at this?", At: r.now.Add(-time.Second)}
	r.deliver("imac/claude.a1", chat)
	r.step()
	r.wantTaps(false)
	if len(r.news) != 1 || len(r.news[0]) != 1 || r.news[0][0].ID != "c1" || r.hosts[0] != "imac" {
		t.Fatalf("handed over with this machine's name: %v %v", r.news, r.hosts)
	}
	if !config.Told("sound-received", "c1") {
		t.Fatal("it is counted in the record sessions share, so session a1 reading it later makes no second tap")
	}
	if st := r.l.State(); st.Fresh != 1 || st.Taps != 1 {
		t.Fatalf("%+v", st)
	}
	// still unread: not tapped again, however often it is looked at
	r.bump()
	r.step()
	r.now = r.now.Add(SweepEvery)
	r.step()
	r.wantTaps()

	// a broadcast to the machine is in every inbox the listener reads and is one message and one tap
	r.news, r.hosts = nil, nil
	all := msg.Message{ID: "c2", From: "imac/claude.b2", To: "imac", Body: "everyone here", At: r.now.Add(-time.Second)}
	r.deliver("imac/human", all)
	r.deliver("imac/claude.a1", all)
	r.bump()
	r.step()
	r.wantTaps(false)
	if len(r.news) != 1 || len(r.news[0]) != 1 {
		t.Fatalf("one message: %v", r.news)
	}
}

func TestTheReadersOwnSendAndThePersonsOwnWordsAreStillNotNews(t *testing.T) {
	r := newRig(t)
	r.src.roster = []msg.RosterEntry{{Me: "imac/claude.a1", Seen: r.now}}
	// a node does not deliver a message to its sender; one that did (an older node, a broadcast) is not news to that sender
	own := msg.Message{ID: "o1", From: "imac/claude.a1", To: "imac", Body: "to all of us", At: r.now.Add(-time.Second)}
	r.deliver("imac/claude.a1", own)
	r.deliver("imac/human", msg.Message{ID: "h1", From: "imac/human", To: "imac/claude.a1", Body: "from the person", At: r.now.Add(-time.Second)})
	r.deliver("imac/human", msg.Message{ID: "h2", From: "IMAC/Human", To: "imac", Body: "from the person", At: r.now.Add(-time.Second)})
	r.step()
	r.wantTaps()
	for _, id := range []string{"o1", "h1", "h2"} {
		if config.Told("sound-received", id) {
			t.Errorf("%s was noted as heard: a session that reads it would then stay silent", id)
		}
	}
	// but the same broadcast found in another session's inbox is news: it is that session's mail
	r.src.roster = append(r.src.roster, msg.RosterEntry{Me: "imac/claude.b2", Seen: r.now})
	r.deliver("imac/claude.b2", own)
	r.bump()
	r.step()
	r.wantTaps(false)
	if len(r.news[0]) != 1 || r.news[0][0].ID != "o1" {
		t.Fatalf("%v", r.news)
	}
}

// The listener reads the mesh while anything is on to announce mail: the taps or the keyboard light. With only
// the light on it must not sit idle, or a Mac with no session open would never flash.
func TestTheDefaultGateLooksAtEveryOutput(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("AIVOICEBUS_SOUND", "")
	t.Setenv("AIVOICEBUS_LIGHT", "")
	l := New("imac", func() (Source, error) { return nil, errors.New("not used") })
	if l.Enabled() {
		t.Fatal("nothing is on: the listener asks the mesh nothing")
	}
	t.Setenv("AIVOICEBUS_LIGHT", "1")
	if !l.Enabled() {
		t.Fatal("the keyboard light is on")
	}
	t.Setenv("AIVOICEBUS_LIGHT", "0")
	t.Setenv("AIVOICEBUS_SOUND", "1")
	if !l.Enabled() {
		t.Fatal("the taps are on")
	}
}
