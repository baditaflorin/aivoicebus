package viewer

import (
	"encoding/json"
	"flag"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/baditaflorin/aivoicebus/internal/msg"
)

var update = flag.Bool("update", false, "rewrite the golden files in testdata")

// reads is a stand-in for store.Receipts: who read each message, and when (earliest first).
type reads map[string][]msg.Receipt

func (r reads) of(id string) (msg.Receipts, bool) { return msg.Receipts{ID: id, Reads: r[id]}, true }

func rd(by string, after time.Duration, sent time.Time) msg.Receipt {
	return msg.Receipt{By: by, At: sent.Add(after)}
}

// cellOf finds the pair's cell in the window, or the zero cell.
func cellOf(tr Traffic, window, from, to string) TrafficCell {
	for _, w := range tr.Windows {
		if w.Key != window {
			continue
		}
		for _, c := range w.Cells {
			if c.From == from && c.To == to {
				return c
			}
		}
	}
	return TrafficCell{}
}

func senderOf(tr Traffic, window, host string) TrafficSent {
	for _, w := range tr.Windows {
		if w.Key == window {
			for _, s := range w.Senders {
				if s.Host == host {
					return s
				}
			}
		}
	}
	return TrafficSent{}
}

func windowOf(tr Traffic, key string) TrafficCount {
	for _, w := range tr.Windows {
		if w.Key == key {
			return w
		}
	}
	return TrafficCount{}
}

func at(min int) time.Time { return t0.Add(-time.Duration(min) * time.Minute) }

func build(ms []msg.Message, r reads, hidden bool) Traffic {
	return BuildTraffic(ms, nil, r.of, t0, hidden)
}

func TestAMessageCountsOnceForTheMachineItsAddressNames(t *testing.T) {
	var ms []msg.Message
	for i, to := range []string{"b/codex.q1w2", "b/codex", "b/*", "b", "B/Codex.Q1W2"} {
		ms = append(ms, msg.Message{ID: fmt.Sprintf("m%d", i), From: "a/claude.a1b2", To: to, Thread: "t", At: at(10 - i), Body: fmt.Sprint("body ", i)})
	}
	ms = append(ms, msg.Message{ID: "self", From: "a/claude.a1b2", To: "a/codex.zz", At: at(3), Body: "to my own machine"})
	tr := build(ms, nil, false)
	if c := cellOf(tr, "1h", "a", "b"); c.N != 5 {
		t.Errorf("a address that names machine b, however it is spelled, counts once for b: %+v", c)
	}
	if c := cellOf(tr, "1h", "a", "a"); c.N != 1 {
		t.Errorf("a message to a session on the sender's own machine is on the diagonal: %+v", c)
	}
	if s := senderOf(tr, "1h", "a"); s.Sent != 6 || s.Unread != 0 {
		t.Errorf("%+v", s)
	}
	if !slices.Equal(tr.Hosts, []string{"a", "b"}) {
		t.Errorf("hosts %v", tr.Hosts)
	}
}

func TestABroadcastCountsForEveryMachineThatReadItAndIsUnreadUntilThen(t *testing.T) {
	ms := []msg.Message{
		{ID: "all1", From: "a/claude.a1b2", To: "all", At: at(30), Body: "x"},
		{ID: "tool1", From: "a/claude.a1b2", To: "*/codex", At: at(20), Body: "y"},
		{ID: "sel1", From: "b/codex.q1w2", To: "@repo=dash", At: at(10), Body: "z"},
		{ID: "none1", From: "a/claude.a1b2", To: "all", At: at(5), Body: "nobody reads this"},
	}
	r := reads{
		"all1":  {rd("b/codex.q1w2", time.Minute, ms[0].At), rd("c/gemini.z7y6", 2*time.Minute, ms[0].At), rd("c/gemini.other", 3*time.Minute, ms[0].At), rd("a/claude.second", 4*time.Minute, ms[0].At)},
		"tool1": {rd("c/codex.q1w2", time.Minute, ms[1].At)},
		"sel1":  {rd("a/claude.a1b2", time.Minute, ms[2].At)},
	}
	tr := build(ms, r, false)
	if c := cellOf(tr, "1h", "a", "b"); c.N != 1 {
		t.Errorf("a read on b counts a for b: %+v", c)
	}
	if c := cellOf(tr, "1h", "a", "c"); c.N != 2 {
		t.Errorf("two sessions on c read the first broadcast and one read the second: it counts once per message, %+v", c)
	}
	if c := cellOf(tr, "1h", "a", "a"); c.N != 1 {
		t.Errorf("another session on the sender's machine read it: %+v", c)
	}
	if c := cellOf(tr, "1h", "b", "a"); c.N != 1 {
		t.Errorf("a selector broadcast read on a: %+v", c)
	}
	a := senderOf(tr, "1h", "a")
	if a.Sent != 3 || a.Unread != 1 {
		t.Errorf("a sent three messages and one nobody has read: %+v", a)
	}
	var row int
	for _, c := range windowOf(tr, "1h").Cells {
		if c.From == "a" {
			row += c.N
		}
	}
	if row <= a.Sent-a.Unread {
		t.Errorf("the row adds up to more than the messages sent (%d vs %d): that is the rule, and Sent says how many messages", row, a.Sent)
	}
	var unread, read int
	for _, e := range tr.Events {
		if e.ID == "none1" {
			unread++
			if !e.Audience || !e.Unread || len(e.Hops) != 0 {
				t.Errorf("%+v", e)
			}
		}
		if e.ID == "all1" {
			read++
			if !e.Audience || e.Unread || len(e.Hops) != 3 {
				t.Errorf("all1 reached b, c and a: %+v", e)
			}
		}
	}
	if unread != 1 || read != 1 {
		t.Error("events missing")
	}
}

func TestTheWindowsCountWhatFallsInsideThemAndNothingOlderThanAWeek(t *testing.T) {
	day := 24 * 60
	ms := []msg.Message{
		{ID: "now", From: "a/x.1", To: "b/y.1", At: at(30), Body: "1"},
		{ID: "hours", From: "a/x.1", To: "b/y.1", At: at(5 * 60), Body: "2"},
		{ID: "days", From: "a/x.1", To: "b/y.1", At: at(3 * day), Body: "3"},
		{ID: "old", From: "a/x.1", To: "b/y.1", At: at(8 * day), Body: "4"},
	}
	tr := build(ms, nil, false)
	for key, want := range map[string]int{"1h": 1, "24h": 2, "7d": 3} {
		if got := windowOf(tr, key); got.Messages != want || cellOf(tr, key, "a", "b").N != want {
			t.Errorf("%s counted %d messages, want %d: %+v", key, got.Messages, want, got)
		}
	}
	if len(tr.Events) != 3 || tr.Events[0].ID != "days" || tr.Events[2].ID != "now" {
		t.Errorf("events are the week's, oldest first: %+v", tr.Events)
	}
	if w := windowOf(tr, "1h"); !w.Since.Equal(t0.Add(-time.Hour)) {
		t.Errorf("since %v", w.Since)
	}
}

func TestLeasesSystemNoticesAndAutomationAreLeftOutUnlessAsked(t *testing.T) {
	ms := []msg.Message{
		{ID: "l", From: "a/claude.1", To: "all", Kind: msg.KindLease, At: at(5), Body: "lease"},
		{ID: "s", From: msg.SystemHost + "/retraction", To: "all", At: at(5), Body: "notice"},
		{ID: "p", From: "a/join-probe", To: "all", At: at(5), Body: "probe"},
		{ID: "p2", From: "a/join-probe", To: "b/codex.1", At: at(5), Body: "probe to a real session"},
		{ID: "t", From: "ci-test/runner.1", To: "a/codex.1", At: at(5), Body: "a test run"},
		{ID: "ok", From: "a/claude.1", To: "b/codex.1", At: at(5), Body: "real"},
	}
	r := reads{"ok": {rd("rollout/agent.1", time.Second, ms[5].At), rd("c/gemini.1", time.Second, ms[5].At)}}
	if tr := build(ms, r, false); windowOf(tr, "1h").Messages != 3 || len(tr.Events) != 3 {
		t.Errorf("the real message, and what a probe and a test run said to real sessions, but not a probe's broadcast: %+v", tr.Events)
	}
	if tr := build(ms, r, true); windowOf(tr, "1h").Messages != 4 {
		t.Errorf("with hidden shown the probe's broadcast counts too; leases and the system's own notices never do: %d", windowOf(tr, "1h").Messages)
	}
	// automation never counts as a machine that read a broadcast, unless hidden sessions are shown
	b := []msg.Message{{ID: "bc", From: "a/claude.1", To: "all", At: at(5), Body: "hello"}}
	br := reads{"bc": {rd("rollout/agent.1", time.Second, b[0].At), rd("c/gemini.1", time.Second, b[0].At)}}
	if c := cellOf(build(b, br, false), "1h", "a", "rollout"); c.N != 0 {
		t.Errorf("a script's read is no machine reached: %+v", c)
	}
	if c := cellOf(build(b, br, true), "1h", "a", "rollout"); c.N != 1 {
		t.Errorf("shown with hidden: %+v", c)
	}
}

func TestAWithdrawnMessageStillCountsAndIsMarkedWithWhenItWasWithdrawn(t *testing.T) {
	gone := msg.Message{ID: "gone", From: "a/claude.1", To: "b/codex.1", At: at(20), Body: "tombstone", Retracted: &msg.Retraction{By: "a/claude.1", At: at(18)}}
	ms := []msg.Message{gone, {ID: "kept", From: "a/claude.1", To: "b/codex.1", At: at(19), Body: "tombstone"}}
	tr := build(ms, nil, false)
	c := cellOf(tr, "1h", "a", "b")
	if c.N != 2 || c.Withdrawn != 1 {
		t.Errorf("it was sent, so it counts, and is counted as withdrawn too: %+v", c)
	}
	if s := senderOf(tr, "1h", "a"); s.Withdrawn != 1 {
		t.Errorf("%+v", s)
	}
	if len(tr.Events) != 2 || tr.Events[0].Withdrawn == nil || !tr.Events[0].Withdrawn.Equal(at(18)) || tr.Events[1].Withdrawn != nil {
		t.Errorf("a withdrawn message is never merged into another, and says when: %+v", tr.Events)
	}
}

func TestTimeToFirstReadIsTheEarliestReadOnTheReceivingMachineAndNeverNegative(t *testing.T) {
	sent := func(id string, min int) msg.Message {
		return msg.Message{ID: id, From: "a/claude.1", To: "b/codex.1", At: at(min), Body: id}
	}
	ms := []msg.Message{sent("m1", 50), sent("m2", 40), sent("m3", 30), sent("m4", 20), sent("m5", 10)}
	r := reads{
		"m1": {rd("b/codex.1", 10*time.Second, ms[0].At), rd("b/codex.2", 5*time.Minute, ms[0].At)}, // the first read counts
		"m2": {rd("b/codex.1", 30*time.Second, ms[1].At)},
		"m3": {rd("b/codex.1", 5*time.Minute, ms[2].At)},
		"m4": {rd("b/codex.1", -time.Minute, ms[3].At)}, // the nodes' clocks disagree: no sample
		// m5 unread
	}
	c := cellOf(build(ms, r, false), "1h", "a", "b")
	if c.N != 5 || c.Reads != 3 || c.MedianReadMs == nil || *c.MedianReadMs != 30_000 {
		t.Errorf("median of 10 s, 30 s and 5 min, five messages: %+v median %v", c, c.MedianReadMs)
	}
	// even number of samples: the mean of the two in the middle
	r["m3"] = append(r["m3"][:0], rd("b/codex.1", 90*time.Second, ms[2].At))
	r["m5"] = []msg.Receipt{rd("b/codex.1", 50*time.Second, ms[4].At)}
	if c := cellOf(build(ms, r, false), "1h", "a", "b"); c.Reads != 4 || *c.MedianReadMs != 40_000 {
		t.Errorf("%+v %v", c, *c.MedianReadMs)
	}
	// a read on another machine is no read on b
	other := reads{"m1": {rd("c/gemini.1", time.Second, ms[0].At)}}
	if c := cellOf(build(ms[:1], other, false), "1h", "a", "b"); c.Reads != 0 || c.MedianReadMs != nil {
		t.Errorf("%+v", c)
	}
	// a broadcast: each reading machine's own first read
	bc := msg.Message{ID: "bc", From: "a/claude.1", To: "all", At: at(5), Body: "hi"}
	br := reads{"bc": {rd("b/codex.1", 2*time.Second, bc.At), rd("c/gemini.1", 9*time.Second, bc.At), rd("c/gemini.2", 20*time.Second, bc.At)}}
	tr := build([]msg.Message{bc}, br, false)
	if b, c2 := cellOf(tr, "1h", "a", "b"), cellOf(tr, "1h", "a", "c"); *b.MedianReadMs != 2000 || *c2.MedianReadMs != 9000 {
		t.Errorf("%+v %+v", b, c2)
	}
}

func TestCopiesOfOneMessageToSeveralSessionsAreOneArrowAndSeveralCounts(t *testing.T) {
	copyTo := func(id, to string, sec int) msg.Message {
		return msg.Message{ID: id, From: "a/claude.1", To: to, At: at(10).Add(time.Duration(sec) * time.Second), Body: "same words", Kind: msg.KindTask}
	}
	ms := []msg.Message{
		copyTo("c1", "b/codex.1", 0), copyTo("c2", "b/codex.2", 1), copyTo("c3", "c/gemini.1", 2),
		{ID: "other", From: "a/claude.1", To: "b/codex.1", At: at(9), Body: "different words", Kind: msg.KindTask},
		{ID: "late", From: "a/claude.1", To: "b/codex.1", At: at(10).Add(3 * time.Minute), Body: "same words", Kind: msg.KindTask}, // outside fanoutWindow
		{ID: "reply1", From: "a/claude.1", To: "b/codex.1", Re: "c1", At: at(8), Body: "same reply", Kind: msg.KindAnswer},
		{ID: "reply2", From: "a/claude.1", To: "b/codex.2", Re: "c1", At: at(8), Body: "same reply", Kind: msg.KindAnswer},
		{ID: "note", From: "a/claude.1", To: "b/codex.1", At: at(10).Add(4 * time.Second), Body: "same words"}, // a plain note, not the task
	}
	tr := build(ms, nil, false)
	var fan *TrafficEvent
	for i, e := range tr.Events {
		if e.ID == "c1" {
			fan = &tr.Events[i]
		}
	}
	if fan == nil || fan.Copies != 3 || fan.To != "several sessions" || len(fan.Hops) != 2 || fan.Hops[0] != (Hop{Host: "b", N: 2}) || fan.Hops[1] != (Hop{Host: "c", N: 1}) {
		t.Fatalf("%+v", fan)
	}
	if len(tr.Events) != 6 {
		t.Errorf("c1..c3 are one, and the different words, the late copy, the two replies and the note stand alone: %d events", len(tr.Events))
	}
	if c := cellOf(tr, "1h", "a", "b"); c.N != 2+1+1+2+1 {
		t.Errorf("every copy still counts: %+v", c)
	}
	if windowOf(tr, "1h").Messages != 8 {
		t.Errorf("messages %d", windowOf(tr, "1h").Messages)
	}
}

func TestAnEventCarriesNoTextOfTheMessage(t *testing.T) {
	const marker = "the-words-of-the-message"
	m := msg.Message{ID: "x1", From: "a/claude.1", FromTitle: "A private title", To: "b/codex.1", At: at(5), Body: marker + " and more", Kind: msg.KindQuestion, Prio: msg.PrioUrgent}
	b, err := json.Marshal(build([]msg.Message{m}, reads{"x1": {rd("b/codex.1", time.Second, m.At)}}, false))
	if err != nil {
		t.Fatal(err)
	}
	for _, leak := range []string{marker, "A private title"} {
		if strings.Contains(string(b), leak) {
			t.Errorf("%q is in the traffic JSON: %s", leak, b)
		}
	}
	for _, want := range []string{`"kind":"question"`, `"prio":"urgent"`, `"to":"b/codex.1"`} {
		if !strings.Contains(string(b), want) {
			t.Errorf("%s missing from %s", want, b)
		}
	}
}

func TestTheEventListIsCappedButTheMatrixCountsEverything(t *testing.T) {
	var ms []msg.Message
	for i := 0; i < maxEvents+25; i++ {
		ms = append(ms, msg.Message{ID: fmt.Sprint("m", i), From: "a/claude.1", To: "b/codex.1", At: t0.Add(-time.Duration(maxEvents+25-i) * time.Second), Body: fmt.Sprint("n", i)})
	}
	tr := build(ms, nil, false)
	if len(tr.Events) != maxEvents || tr.Omitted != 25 || tr.Events[0].ID != "m25" {
		t.Errorf("%d events, %d omitted, first %s", len(tr.Events), tr.Omitted, tr.Events[0].ID)
	}
	if c := cellOf(tr, "7d", "a", "b"); c.N != maxEvents+25 {
		t.Errorf("%+v", c)
	}
}

func TestMachinesThatWereAroundButSilentAreInTheMatrixToo(t *testing.T) {
	roster := []msg.RosterEntry{
		{Me: "zeta/claude.1", Seen: at(60)},
		{Me: "old/claude.1", Seen: at(9 * 24 * 60)},
		{Me: "x/join-probe", Seen: at(1)},
	}
	ms := []msg.Message{{ID: "m", From: "a/claude.1", To: "b/codex.1", At: at(5), Body: "x"}}
	tr := BuildTraffic(ms, roster, reads{}.of, t0, false)
	if !slices.Equal(tr.Hosts, []string{"a", "b", "zeta"}) {
		t.Errorf("a silent machine of this week, not one gone for nine days and not a probe: %v", tr.Hosts)
	}
}

func TestTheMedianOfAList(t *testing.T) {
	for _, c := range []struct {
		in   []int64
		want int64
	}{{[]int64{5}, 5}, {[]int64{9, 1, 5}, 5}, {[]int64{4, 2}, 3}, {[]int64{1, 2, 3, 10}, 2}} {
		in := slices.Clone(c.in)
		if got := median(in); got != c.want || !slices.Equal(in, c.in) {
			t.Errorf("median(%v) = %d, want %d (and the input is not reordered)", c.in, got, c.want)
		}
	}
}

// fixture is a small invented board that touches every case the page draws: direct, tool and host
// addresses, a broadcast read by two machines, one nobody read, a selector, a fan-out, a withdrawn
// message, a task's whole life, an urgent note, a plain note, and traffic outside each window.
func fixture() (ms []msg.Message, r reads) {
	m := func(id, from, to string, min int, extra msg.Message) msg.Message {
		extra.ID, extra.From, extra.To, extra.Thread, extra.At = id, from, to, id, at(min)
		if extra.Body == "" {
			extra.Body = "body of " + id
		}
		return extra
	}
	ms = []msg.Message{
		m("0000000001", "lap-a/claude.a1", "all", 6*24*60, msg.Message{Prio: msg.PrioFYI}),
		m("0000000002", "imac/gemini.z7", "all", 3*24*60+10, msg.Message{Prio: msg.PrioUrgent}),
		m("0000000003", "build/codex.q1", "lap-b", 26*60, msg.Message{Kind: msg.KindQuestion}),
		m("0000000004", "lap-b/claude.k9", "build/codex.q1", 26*60-5, msg.Message{Kind: msg.KindAnswer, Re: "0000000003"}),
		m("0000000005", "lap-a/claude.a1", "build", 50, msg.Message{Kind: msg.KindTask}),
		m("0000000006", "build/codex.q1", "lap-a/claude.a1", 49, msg.Message{Kind: msg.KindClaim, Re: "0000000005"}),
		m("0000000007", "build/codex.q1", "lap-a/claude.a1", 40, msg.Message{Kind: msg.KindProgress, Re: "0000000005"}),
		m("0000000008", "build/codex.q1", "lap-a/claude.a1", 30, msg.Message{Kind: msg.KindAnswer, Re: "0000000005"}),
		m("0000000009", "lap-a/claude.a1", "build/codex.q1", 29, msg.Message{Kind: msg.KindEnd, Re: "0000000005"}),
		m("000000000a", "lap-b/claude.k9", "all", 25, msg.Message{}),
		m("000000000b", "imac/gemini.z7", "@repo=dash", 20, msg.Message{}),
		m("000000000c", "lap-a/claude.a1", "lap-b/claude.k9", 18, msg.Message{Retracted: &msg.Retraction{By: "lap-a/claude.a1", At: at(15)}}),
		m("000000000d", "lap-a/claude.a1", "imac/gemini.z7", 12, msg.Message{Body: "fan-out words"}),
		m("000000000e", "lap-a/claude.a1", "imac/gemini.z8", 12, msg.Message{Body: "fan-out words"}),
		m("000000000f", "lap-a/claude.a1", "build/codex.q1", 12, msg.Message{Body: "fan-out words"}),
		m("0000000010", "lap-b/claude.k9", "lap-b/claude.k8", 8, msg.Message{}),
		m("0000000011", "lap-b/claude.k9", "lap-a/claude.a1", 4, msg.Message{Kind: msg.KindLease}),
		m("0000000012", "lap-b/claude.k9", "*/gemini", 3, msg.Message{Prio: msg.PrioFYI}),
	}
	rcpt := func(id string, by string, after time.Duration) {
		var sent time.Time
		for _, x := range ms {
			if x.ID == id {
				sent = x.At
			}
		}
		r[id] = append(r[id], rd(by, after, sent))
	}
	r = reads{}
	rcpt("0000000001", "imac/gemini.z7", 25*time.Minute)
	rcpt("0000000001", "build/codex.q1", 3*time.Hour)
	rcpt("0000000002", "lap-a/claude.a1", 2*time.Minute)
	rcpt("0000000002", "lap-b/claude.k9", 45*time.Minute)
	rcpt("0000000003", "lap-b/claude.k9", 12*time.Second)
	rcpt("0000000005", "build/codex.q1", 3*time.Minute)
	rcpt("000000000a", "lap-a/claude.a1", 3*time.Minute)
	rcpt("000000000a", "build/codex.q1", 7*time.Minute)
	rcpt("000000000a", "build/codex.q2", 9*time.Minute)
	rcpt("000000000d", "imac/gemini.z7", 40*time.Second)
	rcpt("0000000010", "lap-b/claude.k8", 2*time.Minute)
	rcpt("0000000012", "imac/gemini.z7", 90*time.Second)
	return ms, r
}

func fixtureTraffic() Traffic {
	ms, r := fixture()
	return BuildTraffic(ms, []msg.RosterEntry{{Me: "quiet/claude.1", Seen: at(20)}}, r.of, t0, false)
}

// The golden file is what the page is given for the fixture. The page's own counting (tally in lib.js)
// is checked against it under Node (testdata/lib_check.js), so the two cannot drift apart.
func TestTrafficGolden(t *testing.T) {
	got, err := json.MarshalIndent(fixtureTraffic(), "", " ")
	if err != nil {
		t.Fatal(err)
	}
	got = append(got, '\n')
	const path = "testdata/traffic.golden.json"
	if *update {
		if err := os.WriteFile(path, got, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(want) {
		t.Errorf("%s differs: run `go test ./viewer -run TestTrafficGolden -update` and read the diff\n got: %s", path, firstDiff(string(got), string(want)))
	}
}

// firstDiff shows where two texts first part ways.
func firstDiff(got, want string) string {
	for i := 0; i < len(got) && i < len(want); i++ {
		if got[i] != want[i] {
			lo := max(0, i-60)
			return fmt.Sprintf("at byte %d: ...%q vs ...%q", i, got[lo:min(len(got), i+60)], want[lo:min(len(want), i+60)])
		}
	}
	return "one is a prefix of the other"
}

// dump is the matrix of a window as text, what the golden demo check compares: names, counts, and the
// times to first read, nothing that changes from run to run.
func dump(tr Traffic) string {
	var b strings.Builder
	for _, w := range tr.Windows {
		fmt.Fprintf(&b, "== %s: %d messages\n", w.Label, w.Messages)
		fmt.Fprintf(&b, "%-10s", "from \\ to")
		for _, h := range tr.Hosts {
			fmt.Fprintf(&b, " %9s", h)
		}
		fmt.Fprintf(&b, " | %5s %6s %9s\n", "sent", "unread", "withdrawn")
		for _, from := range tr.Hosts {
			s := senderOf(tr, w.Key, from)
			if s.Sent == 0 {
				continue
			}
			fmt.Fprintf(&b, "%-10s", from)
			for _, to := range tr.Hosts {
				c := cellOf(tr, w.Key, from, to)
				cell := "."
				if c.N > 0 {
					cell = fmt.Sprint(c.N)
					if c.MedianReadMs != nil {
						cell += "/" + (time.Duration(*c.MedianReadMs) * time.Millisecond).Round(time.Second).String()
					}
				}
				fmt.Fprintf(&b, " %9s", cell)
			}
			fmt.Fprintf(&b, " | %5d %6d %9d\n", s.Sent, s.Unread, s.Withdrawn)
		}
	}
	fmt.Fprintf(&b, "== timeline: %d events\n", len(tr.Events))
	for _, e := range tr.Events {
		var hops []string
		for _, h := range e.Hops {
			hops = append(hops, fmt.Sprintf("%s×%d", h.Host, h.N))
		}
		to := strings.Join(hops, ",")
		switch {
		case e.Unread:
			to = "(broadcast " + e.To + ", unread)"
		case e.Audience:
			to = "(broadcast " + e.To + ") " + to
		}
		flags := e.Prio
		if e.Kind != "" {
			flags += " " + e.Kind
		}
		if e.Reply {
			flags += " reply"
		}
		if e.Copies > 1 {
			flags += fmt.Sprint(" ×", e.Copies)
		}
		if e.Withdrawn != nil {
			flags += " withdrawn+" + e.Withdrawn.Sub(e.At).String()
		}
		fmt.Fprintf(&b, "%s  %-9s -> %-34s [%s]\n", e.At.Sub(tr.Now).Round(time.Minute), e.From, to, flags)
	}
	return b.String()
}

func TestTheDemoBoardsTrafficIsWhatTheGoldenFileSays(t *testing.T) {
	v, err := Open(Options{Dir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	if err := v.Demo(t0); err != nil {
		t.Fatal(err)
	}
	roster, _, _, _ := v.snapshot()
	got := dump(BuildTraffic(v.st.Messages(), roster, v.st.Receipts, t0, false))
	const path = "testdata/demo-traffic.golden.txt"
	if *update {
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if got != string(want) {
		t.Errorf("the demo's traffic changed; run `go test ./viewer -run TestTheDemoBoardsTraffic -update` and read the diff\n%s", got)
	}
}

func TestTheTrafficRouteServesTheViewAndHonoursTheHiddenSwitch(t *testing.T) {
	v, err := Open(Options{Dir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	if err := v.Demo(time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := v.st.Send(msg.Message{From: "lab/join-probe", To: "all", Body: "probe"}); err != nil {
		t.Fatal(err)
	}
	hs := httptest.NewServer(v.Handler(HTTPOptions{Key: key}))
	defer hs.Close()
	var tr, withHidden Traffic
	if code := getJSON(t, hs, "/api/traffic", &tr); code != 200 {
		t.Fatalf("%d", code)
	}
	getJSON(t, hs, "/api/traffic?hidden=1", &withHidden)
	if len(tr.Windows) != 3 || tr.Windows[0].Key != "1h" || len(tr.Hosts) != 4 || len(tr.Events) == 0 {
		t.Fatalf("%+v", tr)
	}
	if slices.Contains(tr.Hosts, "lab") || !slices.Contains(withHidden.Hosts, "lab") {
		t.Errorf("a probe's machine only with hidden: %v vs %v", tr.Hosts, withHidden.Hosts)
	}
	if r, err := hs.Client().Get(hs.URL + "/api/traffic"); err != nil || r.StatusCode != http.StatusForbidden {
		t.Errorf("no cookie, no traffic: %v %v", r, err)
	}
	// asked again with nothing new, the same answer; with something new, a fresh one
	var again Traffic
	getJSON(t, hs, "/api/traffic", &again)
	if windowOf(again, "7d").Messages != windowOf(tr, "7d").Messages {
		t.Error("the same board, the same count")
	}
	if _, err := v.st.Send(msg.Message{From: "laptop-a/claude.a1b2", To: "imac", Body: "one more note for the traffic page"}); err != nil {
		t.Fatal(err)
	}
	v.mu.Lock()
	v.rev++
	v.mu.Unlock()
	getJSON(t, hs, "/api/traffic", &again)
	if windowOf(again, "7d").Messages != windowOf(tr, "7d").Messages+1 {
		t.Errorf("news did not reach the traffic view: %d then %d", windowOf(tr, "7d").Messages, windowOf(again, "7d").Messages)
	}
}

func TestTheTrafficViewOfARealNodeUsesTheReceiptsItSynced(t *testing.T) {
	s, url := mesh(t)
	m, _ := s.Send(msg.Message{From: "h/claude.a1b2", To: "b/codex.q1w2", Body: "question", Kind: msg.KindQuestion})
	bc, _ := s.Send(msg.Message{From: "h/claude.a1b2", To: "all", Body: "to everyone"})
	s.Send(msg.Message{From: "h/claude.a1b2", To: "all", Body: "to everyone, still unread"})
	s.Ack(m.ID, "b/codex.q1w2")
	s.Ack(bc.ID, "c/gemini.z7y6")
	s.Ack(bc.ID, "c/gemini.other")
	_, hs := follow(t, url)
	var tr Traffic
	getJSON(t, hs, "/api/traffic", &tr)
	if c := cellOf(tr, "1h", "h", "b"); c.N != 1 || c.Reads != 1 || c.MedianReadMs == nil {
		t.Errorf("a direct message read by its machine: %+v", c)
	}
	if c := cellOf(tr, "1h", "h", "c"); c.N != 1 {
		t.Errorf("a broadcast read by two sessions on c counts once for c: %+v", c)
	}
	if h := senderOf(tr, "1h", "h"); h.Sent != 3 || h.Unread != 1 {
		t.Errorf("%+v", h)
	}
}
