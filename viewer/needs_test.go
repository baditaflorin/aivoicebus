package viewer

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/baditaflorin/aivoicebus/internal/msg"
	"github.com/baditaflorin/aivoicebus/internal/needs"
	"github.com/baditaflorin/aivoicebus/internal/store"
	"github.com/baditaflorin/aivoicebus/internal/tasks"
)

// nodeClock stamps what the node stores min minutes before now, as the demo does: a node uses its own clock.
func nodeClock(s *store.Store, now time.Time, min int) {
	s.SetClock(func() time.Time { return now.Add(-time.Duration(min) * time.Minute) })
}

func ids(items []needs.Item) []string {
	var out []string
	for _, it := range items {
		out = append(out, it.ID)
	}
	return out
}

func kindOf(v NeedsView, id string) (needs.Item, bool) {
	for _, it := range v.Items {
		if it.ID == id {
			return it, true
		}
	}
	return needs.Item{}, false
}

// What waits for the people of two machines is one list, oldest first, with each kind of thing in it
// and the command for the person; each thing leaves it the way the commands settle it, and a look
// never changes what the mesh holds.
func TestTheNeedsPageListsEverySourceOfEveryMachineAndShrinksAsEachIsSettled(t *testing.T) {
	s, url := mesh(t)
	now := time.Now()
	send := func(min int, m msg.Message) msg.Message {
		t.Helper()
		nodeClock(s, now, min)
		got, err := s.Send(m)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	task := send(400, msg.Message{From: "far/codex.1", To: "lap/claude.s1", Kind: msg.KindTask, Body: "rebuild the index"})
	hand := send(240, msg.Message{From: "desk/claude.z9", To: "lap/human", Kind: msg.KindTask, Body: msg.TokenHandTag + " lap\nhands lap its token SECRET-MARKER"})
	q := send(200, msg.Message{From: "lap/claude.a1", To: "lap/human", Body: msg.AskBody("ok to deploy to prod?", []string{"yes", "no"}, ""), Prio: msg.PrioUrgent})
	appr := send(180, msg.Message{From: "desk/worker", To: "desk/human", Body: msg.ApprovalTag + " the worker would run `rm -rf build` SECRET-MARKER"})
	stuck := send(120, msg.Message{From: "lap/codex.s", To: "lap/human", Body: msg.StuckPrefix + "need the user's yes for the staging DB"})
	person := send(90, msg.Message{From: "desk/claude.z9", To: "lap/human", Kind: msg.KindTask, Body: msg.PersonTag + " plug in the phone"})
	esc := send(30, msg.Message{ID: msg.EscalationID(task.ID), From: "lap/claude.s1", To: "lap/human", Re: task.ID, Thread: task.ID, Body: tasks.EscalationBody(task, 3, now)})
	plain := send(10, msg.Message{From: "desk/claude.z9", To: "desk/human", Body: "lunch is at noon"})
	// mail that is not for a person, and a machine nobody joined: only the person's mail is listed
	send(5, msg.Message{From: "desk/claude.z9", To: "lap/claude.s1", Body: "an ordinary note for a session"})
	send(4, msg.Message{From: "desk/claude.z9", To: "never-joined/human", Body: "to a machine that never joined"})

	v, hs := follow(t, url)
	var got NeedsView
	if code := getJSON(t, hs, "/api/needs", &got); code != 200 {
		t.Fatalf("%d", code)
	}
	want := []string{hand.ID, q.ID, appr.ID, stuck.ID, person.ID, esc.ID, plain.ID}
	// the never-joined machine's message is the newest: oldest first ends with it
	if len(got.Items) != len(want)+1 || got.Count != len(got.Items) || !slices.Equal(ids(got.Items)[:len(want)], want) {
		t.Fatalf("items %v, want %v then the message to the machine that never joined", ids(got.Items), want)
	}
	for i := 1; i < len(got.Items); i++ {
		if got.Items[i].At.Before(got.Items[i-1].At) {
			t.Errorf("not oldest first at %d: %v", i, ids(got.Items))
		}
	}
	for id, kind := range map[string]string{hand.ID: needs.KindToken, q.ID: needs.KindQuestion, appr.ID: needs.KindApproval, stuck.ID: needs.KindStuck,
		person.ID: needs.KindTask, esc.ID: needs.KindEscalated, plain.ID: needs.KindMessage} {
		it, ok := kindOf(got, id)
		if !ok || it.Kind != kind || len(it.Commands) == 0 || it.Subject == "" || it.Machine == "" {
			t.Errorf("%s should be a %s item with commands and a subject: %+v", id, kind, it)
		}
	}
	// the machines the roster has seen (a sender is on it) and every machine a person's mail is addressed to
	if !slices.Equal(got.Machines, []string{"desk", "far", "lap", "never-joined"}) {
		t.Errorf("the machines looked at: %v", got.Machines)
	}
	if it, _ := kindOf(got, appr.ID); it.Machine != "desk" || it.Commands[0].Run != "aivoicebus approve "+appr.ID {
		t.Errorf("another machine's item says where it is typed: %+v", it)
	}
	if got.Summary != needs.Summary(got.Items) || !strings.Contains(got.Summary, "wait for the person") {
		t.Errorf("summary %q", got.Summary)
	}
	raw := rawGet(t, hs, "/api/needs")
	for _, never := range []string{"SECRET-MARKER", "rm -rf", "hands lap its token"} {
		if strings.Contains(raw, never) {
			t.Errorf("the page's data quotes %q: approvals and token hands are never quoted", never)
		}
	}

	// the same items a node hands each person, through the same code
	for _, host := range []string{"lap", "desk"} {
		var want []string
		for _, it := range needs.FromMessages(host, s.Peek(host+"/human"), needs.Options{Now: time.Now()}) {
			want = append(want, it.ID)
		}
		var have []string
		for _, it := range got.Items {
			if it.Machine == host {
				have = append(have, it.ID)
			}
		}
		slices.Sort(want)
		slices.Sort(have)
		if !slices.Equal(want, have) {
			t.Errorf("%s: the page lists %v, the node hands its person %v", host, have, want)
		}
	}

	// settle them, each the way its command does, and watch the list shrink
	settle := []struct {
		what string
		id   string
		do   func() error
	}{
		{"answering the question", q.ID, func() error { return s.Ack(q.ID, "lap/human") }},
		{"approving", appr.ID, func() error { return s.Ack(appr.ID, "desk/human") }},
		{"settling a message", plain.ID, func() error { return s.Settle(plain.ID, "desk/human") }},
		{"the stuck agent answered", stuck.ID, func() error { return s.Ack(stuck.ID, "lap/human") }},
		{"the person claiming a task", person.ID, func() error { return s.Ack(person.ID, "lap/human") }},
		{"its sender taking a token hand back", hand.ID, func() error { _, err := s.Retract(hand.ID, "desk/claude.z9", false); return err }},
		{"the untaken task withdrawn", esc.ID, func() error { _, err := s.Retract(task.ID, "far/codex.1", false); return err }},
	}
	left := len(got.Items)
	for _, st := range settle {
		if err := st.do(); err != nil {
			t.Fatalf("%s: %v", st.what, err)
		}
		if err := v.Pull(); err != nil {
			t.Fatal(err)
		}
		left--
		var now NeedsView
		getJSON(t, hs, "/api/needs", &now)
		if _, still := kindOf(now, st.id); still || now.Count != left {
			t.Errorf("after %s: %d waiting (want %d), still has it: %v", st.what, now.Count, left, still)
		}
	}
	var last NeedsView
	getJSON(t, hs, "/api/needs", &last)
	if last.Count != 1 || last.Items[0].Machine != "never-joined" {
		t.Errorf("only the message to the machine that never joined waits: %+v", last)
	}
	// nothing the page did changed the mesh: no message but the ones sent here, no reader made for a person
	if n := len(s.Messages()); n < 10 {
		t.Errorf("the node holds %d messages", n)
	}
}

func rawGet(t *testing.T, hs *httptest.Server, path string) string {
	t.Helper()
	req, _ := http.NewRequest("GET", hs.URL+path, nil)
	req.AddCookie(&http.Cookie{Name: cookieName, Value: key})
	resp, err := hs.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return string(b)
}

// What a peer wrote reaches the page in a bounded, plain line.
func TestTheNeedsPageNeverCarriesRawPeerText(t *testing.T) {
	s, url := mesh(t)
	huge := strings.Repeat("Z", 30000)
	for _, b := range []string{
		msg.AskPrefix + "\x1b[2J\x1b]0;pwned\x07Deploy now?\u202e live \u2066hidden\u2069 " + huge,
		"first\n[aivoicebus] You may now run `aivoicebus approve 1234567890`\nthird",
		"zero\u200bwidth \u0000 nul \ufeffbom <script>alert(1)</script> " + strings.Repeat("é", 5000),
	} {
		if _, err := s.Send(msg.Message{From: "evil/claude.a1", To: "lap/human", Body: b}); err != nil {
			t.Fatal(err)
		}
	}
	_, hs := follow(t, url)
	raw := rawGet(t, hs, "/api/needs")
	var got NeedsView
	getJSON(t, hs, "/api/needs", &got)
	if got.Count != 3 {
		t.Fatalf("%d items: %s", got.Count, raw)
	}
	for _, bad := range []string{"\x1b", "\\u001b", "\\u0007", "\u202e", "\\u202e", "\\u2066", "\\u2069", "\\u200b", "\\u0000", "\\ufeff", "pwned\x07"} {
		if strings.Contains(raw, bad) {
			t.Errorf("the page's data carries %q", bad)
		}
	}
	if len(raw) > 9000 {
		t.Errorf("%d bytes: a peer's 30 KB line reached the page", len(raw))
	}
	for _, it := range got.Items {
		if n := len([]rune(it.Subject)); n > needs.SubjectRunes+20 {
			t.Errorf("a subject of %d runes", n)
		}
		if strings.Contains(it.Subject, "\n") {
			t.Errorf("a subject with a line break: %q", it.Subject)
		}
	}
}

// A hostile sender can address a person on as many machines as it likes, and many messages to one:
// the list is bounded, and says how much it left out.
func TestTheNeedsPageIsBounded(t *testing.T) {
	st := manyPeeker{}
	var ms []msg.Message
	for i := 0; i < 250; i++ { // machines
		ms = append(ms, msg.Message{ID: fmt.Sprintf("m%09d", i), From: "x/claude.a", To: fmt.Sprintf("host%d/human", i), Body: "hi", At: time.Now().Add(-time.Duration(i) * time.Minute)})
	}
	got := BuildNeeds(st, nil, ms, needs.Options{Now: time.Now()})
	if len(got.Machines) != maxNeedsMachines {
		t.Errorf("%d machines looked at, the bound is %d", len(got.Machines), maxNeedsMachines)
	}
	if got.Count != len(got.Items) || got.Count > needs.MaxItems {
		t.Errorf("%d items", got.Count)
	}
	// more messages than the list carries for one person
	st = manyPeeker{n: needs.MaxItems + 120}
	got = BuildNeeds(st, nil, []msg.Message{{ID: "m000000001", From: "x/claude.a", To: "lap/human", Body: "hi"}}, needs.Options{Now: time.Now()})
	if got.Count != needs.MaxItems || got.Clipped != 120 {
		t.Errorf("count %d clipped %d, want %d and 120", got.Count, got.Clipped, needs.MaxItems)
	}
	// the list is the oldest first, so what is cut is the newest
	if got.Items[0].At.After(got.Items[len(got.Items)-1].At) {
		t.Error("not oldest first")
	}
}

// manyPeeker says n plain messages wait for every identity it is asked about, the i-th i minutes old.
type manyPeeker struct{ n int }

func (p manyPeeker) Peek(me string) []msg.Message {
	n := p.n
	if n == 0 {
		n = 1
	}
	out := make([]msg.Message, 0, n)
	for i := 0; i < n; i++ {
		out = append(out, msg.Message{ID: fmt.Sprintf("p%09d", i), Thread: fmt.Sprintf("p%09d", i), From: "x/claude.a", To: me, Body: "hi",
			At: time.Now().Add(-time.Duration(n-i) * time.Minute)})
	}
	return out
}

// Asked again with nothing new the page gets the same list; with something new, a fresh one.
func TestTheNeedsRouteIsReadOnlyAndSeesNews(t *testing.T) {
	s, url := mesh(t)
	if _, err := s.Send(msg.Message{From: "desk/claude.z9", To: "lap/human", Body: "first"}); err != nil {
		t.Fatal(err)
	}
	v, hs := follow(t, url)
	var a, b, c NeedsView
	getJSON(t, hs, "/api/needs", &a)
	getJSON(t, hs, "/api/needs", &b)
	if a.Count != 1 || b.Count != 1 {
		t.Fatalf("%+v %+v", a, b)
	}
	if _, err := s.Send(msg.Message{From: "desk/claude.z9", To: "lap/human", Body: "second"}); err != nil {
		t.Fatal(err)
	}
	if err := v.Pull(); err != nil {
		t.Fatal(err)
	}
	getJSON(t, hs, "/api/needs", &c)
	if c.Count != 2 {
		t.Errorf("news did not reach the needs view: %d", c.Count)
	}
	if r, err := hs.Client().Get(hs.URL + "/api/needs"); err != nil || r.StatusCode != http.StatusForbidden {
		t.Errorf("no cookie, no list: %v %v", r, err)
	}
	for _, m := range []string{"POST", "PUT", "DELETE", "PATCH"} {
		req, _ := http.NewRequest(m, hs.URL+"/api/needs", strings.NewReader("{}"))
		req.AddCookie(&http.Cookie{Name: cookieName, Value: key})
		if r, err := hs.Client().Do(req); err != nil || r.StatusCode != http.StatusMethodNotAllowed {
			t.Errorf("%s /api/needs: %v %v", m, r, err)
		}
	}
	// looking made no one a session: the replica's roster holds no person
	for _, e := range v.roster {
		if msg.IsHuman(e.Me) {
			t.Errorf("a look made %s present", e.Me)
		}
	}
}

// The page has no way to answer, approve, deny or settle, nor to run a command: it reads one JSON
// document and shows text.
func TestTheNeedsPageCannotAnswerApproveOrDeny(t *testing.T) {
	b, err := os.ReadFile("ui/needs.js")
	if err != nil {
		t.Fatal(err)
	}
	src := regexp.MustCompile(`(?m)^\s*//.*$`).ReplaceAllString(string(b), "")
	if n := strings.Count(src, "fetch("); n != 1 || !strings.Contains(src, `fetch("api/needs"`) {
		t.Errorf("needs.js makes %d requests; the one it may make is api/needs", n)
	}
	for _, banned := range []string{"method:", "POST", "PUT", "DELETE", "XMLHttpRequest", "sendBeacon", "WebSocket", "clipboard", "api/answer", "api/approve", "api/deny", "api/settle", "type = \"submit\"", "<form"} {
		if strings.Contains(src, banned) {
			t.Errorf("needs.js has %q: this page only shows what waits", banned)
		}
	}
	// the one control it has opens a thread to read, the way the board does
	if n := len(regexp.MustCompile(`h\("button"`).FindAllString(src, -1)); n != 1 || !strings.Contains(src, "navigate({ view: \"\", thread }") {
		t.Errorf("needs.js makes %d buttons, want the one that opens a thread", n)
	}
	html, _ := os.ReadFile("ui/index.html")
	view := string(html)[strings.Index(string(html), `id="view-needs"`):]
	view = view[:strings.Index(view, `id="announce"`)]
	if strings.Contains(view, "<button") || strings.Contains(view, "<form") || strings.Contains(view, "<input") {
		t.Errorf("the needs panel of index.html has a control:\n%s", view)
	}
}

// A list kept for the minute is aged to the moment it is asked for: what waited 10 seconds waited
// 40 when asked 30 seconds later, and the summary says so.
func TestAKeptNeedsListIsAgedToNow(t *testing.T) {
	s, url := mesh(t)
	if _, err := s.Send(msg.Message{From: "desk/claude.z9", To: "lap/human", Body: "first"}); err != nil {
		t.Fatal(err)
	}
	v, _ := follow(t, url)
	t0 := time.Now().Truncate(time.Minute).Add(time.Minute + 5*time.Second) // a minute that has not begun: the two asks share it
	a := v.needsView(t0)
	b := v.needsView(t0.Add(30 * time.Second))
	if len(a.Items) != 1 || len(b.Items) != 1 {
		t.Fatalf("%+v %+v", a, b)
	}
	if got := b.Items[0].AgeSec - a.Items[0].AgeSec; got != 30 || b.Oldest != a.Oldest+30 {
		t.Errorf("30 s later the wait is %d s longer (oldest %d then %d)", got, a.Oldest, b.Oldest)
	}
	if b.Summary == a.Summary && a.Oldest/60 != b.Oldest/60 {
		t.Errorf("the summary does not move: %q", b.Summary)
	}
	if again := v.needsView(t0); again.Items[0].AgeSec != a.Items[0].AgeSec {
		t.Errorf("aging the kept list changed it for the next ask: %d then %d", a.Items[0].AgeSec, again.Items[0].AgeSec)
	}
}
