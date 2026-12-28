package hook

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/baditaflorin/aivoicebus/internal/client"
	"github.com/baditaflorin/aivoicebus/internal/msg"
	"github.com/baditaflorin/aivoicebus/internal/person"
	"github.com/baditaflorin/aivoicebus/internal/person/persontest"
)

const colours = `[{"question":"Blue or green?","header":"Colour","multiSelect":false,"options":[{"label":"Blue","description":"calm"},{"label":"Green","description":"fresh"}]}]`

type questionLab struct {
	c   *client.Client
	key *persontest.Signer
	q   person.Question
	me  string // the waiting question's inbox
}

func newQuestionLab(t *testing.T) *questionLab {
	t.Helper()
	personMesh(t, "0.23.0")
	t.Setenv("AIVOICEBUS_ME", "air/claude.a1b2")
	poll, in, probe, lost := QuestionPoll, QuestionReply, QuestionProbe, QuestionLost
	QuestionPoll, QuestionReply, QuestionProbe = 5*time.Millisecond, 3*time.Second, time.Hour
	t.Cleanup(func() { QuestionPoll, QuestionReply, QuestionProbe, QuestionLost = poll, in, probe, lost })
	c, err := client.FromEnv()
	if err != nil {
		t.Fatal(err)
	}
	l := &questionLab{c: c, key: persontest.New(t)}
	l.key.EnrolPasskey(t, "test-key")
	return l
}

func call(questions string) string {
	return `{"hook_event_name":"PreToolUse","tool_name":"AskUserQuestion","session_id":"a1b2c3d4-0000-4000-8000-000000000001","tool_input":{"questions":` + questions + `}}`
}

// ask runs the hook and returns once the page has the question; done waits for what the hook printed.
func (l *questionLab) ask(t *testing.T, ctx context.Context, questions string) (done func() string) {
	t.Helper()
	var out bytes.Buffer
	end := make(chan struct{})
	go func() {
		defer close(end)
		RunQuestion(ctx, []string{"--tool", "claude"}, strings.NewReader(call(questions)), &out)
	}()
	done = func() string { <-end; return out.String() }
	t.Cleanup(func() { <-end })
	m := l.next(t, person.WireAsk)
	if err := person.Unwire(m.Body, &l.q); err != nil {
		t.Fatal(err)
	}
	l.me = m.From
	return done
}

// next is the page reading its inbox until something of kind comes.
func (l *questionLab) next(t *testing.T, kind string) msg.Message {
	t.Helper()
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(2 * time.Millisecond) {
		ms, _ := l.c.Peek(person.PageDefault)
		for _, m := range ms {
			if person.WireKind(m.Body) == kind {
				_ = l.c.Ack(m.ID, person.PageDefault)
				return m
			}
		}
	}
	t.Fatalf("the page got no %s", kind)
	return msg.Message{}
}

func (l *questionLab) say(t *testing.T, from, kind string, v any) {
	t.Helper()
	body, err := person.Wire(kind, v)
	if err == nil {
		_, err = l.c.Send(msg.Message{ID: msg.NewID(), From: from, To: l.me, Body: body})
	}
	if err != nil {
		t.Fatal(err)
	}
}

func (l *questionLab) outcome(t *testing.T) person.Outcome {
	t.Helper()
	var o person.Outcome
	if err := person.Unwire(l.next(t, person.WireOutcome).Body, &o); err != nil {
		t.Fatal(err)
	}
	return o
}

// sameJSON: the hook writes the questions anew, so the order of their fields is its own.
func sameJSON(a json.RawMessage, b string) bool {
	var x, y any
	return json.Unmarshal(a, &x) == nil && json.Unmarshal([]byte(b), &y) == nil && reflect.DeepEqual(x, y)
}

func TestAnAnswerFromThePageAnswersTheQuestion(t *testing.T) {
	l := newQuestionLab(t)
	done := l.ask(t, t.Context(), colours)
	b := l.key.SignInFor(t, 20*time.Minute, nil)
	l.say(t, person.PageDefault, person.WireSignIn, b.SignIn)
	l.say(t, person.PageDefault, person.WireAnswer, b.Answer(t, l.q, nil, "Green"))
	var got struct {
		H struct {
			Event    string `json:"hookEventName"`
			Decision string `json:"permissionDecision"`
			Context  string `json:"additionalContext"`
			Input    struct {
				Questions json.RawMessage   `json:"questions"`
				Answers   map[string]string `json:"answers"`
			} `json:"updatedInput"`
		} `json:"hookSpecificOutput"`
	}
	out := done()
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatal(err, out)
	}
	if h := got.H; h.Event != "PreToolUse" || h.Decision != "allow" || h.Input.Answers["Blue or green?"] != "Green" || !sameJSON(h.Input.Questions, colours) {
		t.Fatal(out)
	}
	if !strings.Contains(got.H.Context, "not given in this app") || !strings.Contains(got.H.Context, "no approval to delete, overwrite or replace data") || !strings.Contains(got.H.Context, "may approve a merge, a deploy or a load of data") {
		t.Fatal("the session must be told where the answer came from:", got.H.Context)
	}
	if o := l.outcome(t); o.State != person.Delivered {
		t.Fatal(o)
	}
}

func TestARefusedAnswerIsToldToThePageAndTheRightOneStillCounts(t *testing.T) {
	l := newQuestionLab(t)
	done := l.ask(t, t.Context(), colours)
	b, thief := l.key.SignInFor(t, 20*time.Minute, nil), persontest.New(t)
	l.say(t, person.PageDefault, person.WireSignIn, b.SignIn)
	for want, a := range map[string]person.Answer{
		"":                     thief.SignInFor(t, time.Minute, nil).Answer(t, l.q, nil, "Blue"),
		"another session":      b.Answer(t, l.q, func(a *person.Answer) { a.Session = "other" }, "Blue"),
		"has expired":          b.Answer(t, l.q, func(a *person.Answer) { a.Exp = 1 }, "Blue"),
		"every question":       b.Answer(t, l.q, nil, "Blue", "Green"),
		"answered at the comp": b.Answer(t, l.q, nil, "Delete everything"),
	} {
		l.say(t, person.PageDefault, person.WireAnswer, a)
		if o := l.outcome(t); o.State != person.Refused || !strings.Contains(o.Why, want) {
			t.Fatalf("%q: %+v", want, o)
		}
	}
	l.say(t, "air/other", person.WireAnswer, b.Answer(t, l.q, nil, "Blue")) // not from the page: passed over
	l.say(t, person.PageDefault, person.WireAnswer, b.Answer(t, l.q, nil, "Something in my own words"))
	if out := done(); !strings.Contains(out, `"Something in my own words"`) || strings.Contains(out, "everything") {
		t.Fatal(out)
	}
}

func TestTheAppAsksSoonWhenThePageSaysNothing(t *testing.T) {
	l := newQuestionLab(t)
	QuestionReply = 50 * time.Millisecond
	begun := time.Now()
	if out := l.ask(t, t.Context(), colours)(); out != "" || time.Since(begun) > 2*time.Second {
		t.Fatal(out, time.Since(begun))
	}
	if o := l.outcome(t); o.State != person.Closed {
		t.Fatal(o)
	}
}

func TestAStrangersSignInHoldsNothing(t *testing.T) {
	l := newQuestionLab(t)
	QuestionReply = 200 * time.Millisecond
	done := l.ask(t, t.Context(), colours)
	l.say(t, person.PageDefault, person.WireSignIn, persontest.New(t).SignInFor(t, 20*time.Minute, nil).SignIn)
	if o := l.outcome(t); o.State != person.Refused || o.Why != person.ErrUnknownPasskey.Error() {
		t.Fatal(o)
	}
	if out := done(); out != "" {
		t.Fatal(out)
	}
}

func (l *questionLab) unknown(t *testing.T) (u person.Unknown) {
	t.Helper()
	if err := person.Unwire(l.next(t, person.WireUnknown).Body, &u); err != nil {
		t.Fatal(err)
	}
	return u
}

func TestAMachineSaysThatItDoesNotKnowThePasskey(t *testing.T) {
	l := newQuestionLab(t)
	QuestionReply = 200 * time.Millisecond
	other := persontest.New(t)
	k, err := person.CheckPasskey("of-another-page", other.B64(), "https://elsewhere.example")
	if err != nil || person.TrustPasskey(k) != nil { // the last in the list, and what is wrong with it says less
		t.Fatal(err)
	}
	s := persontest.New(t).SignInFor(t, 20*time.Minute, nil).SignIn
	done := l.ask(t, t.Context(), colours)
	l.say(t, person.PageDefault, person.WireSignIn, s)
	if u := l.unknown(t); u.Nonce != s.Nonce || u.None {
		t.Fatal(u)
	}
	done()
	done = l.ask(t, t.Context(), colours)
	l.say(t, person.PageDefault, person.WireSignIn, l.key.SignInFor(t, 20*time.Minute, func(a *persontest.Assertion) { a.Origin = "https://evil.example" }).SignIn)
	done()
	if ms, _ := l.c.Peek(person.PageDefault); slices.ContainsFunc(ms, func(m msg.Message) bool { return person.WireKind(m.Body) == person.WireUnknown }) {
		t.Fatal("a sign-in of another page is not a passkey this machine lacks")
	}
}

func TestAMachineWithNoPasskeySaysSoOnceAnHour(t *testing.T) {
	l := newQuestionLab(t)
	if ok, err := person.UntrustPasskey("test-key"); !ok || err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if out := hookOn(t, call(colours)); out != "" {
			t.Fatal(out)
		}
	}
	m := l.next(t, person.WireUnknown)
	if strings.Contains(m.Body, "Blue") || msg.HostOf(m.From) != "air" {
		t.Fatal(m)
	}
	var u person.Unknown
	if err := person.Unwire(m.Body, &u); err != nil || !u.None {
		t.Fatal(u, err)
	}
	if ms, _ := l.c.Peek(person.PageDefault); len(ms) != 0 {
		t.Fatal(ms)
	}
}

func TestTheQuestionGoesBackToTheApp(t *testing.T) {
	down := httptest.NewServer(http.NotFoundHandler())
	down.Close()
	for name, end := range map[string]func(l *questionLab, cancel func()){
		"when the page lets go":    func(l *questionLab, _ func()) { l.say(t, person.PageDefault, person.WireRelease, struct{}{}) },
		"when the hook is stopped": func(_ *questionLab, cancel func()) { cancel() },
		"when the hold ends":       func(*questionLab, func()) {},
	} {
		t.Run(name, func(t *testing.T) {
			l := newQuestionLab(t)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			done := l.ask(t, ctx, colours)
			ttl := 20 * time.Minute
			if name == "when the hold ends" {
				ttl = 2 * time.Second
			}
			l.say(t, person.PageDefault, person.WireSignIn, l.key.SignInFor(t, ttl, nil).SignIn)
			end(l, cancel)
			if out := done(); out != "" {
				t.Fatal(out)
			}
		})
	}
	t.Run("when the page's server is gone", func(t *testing.T) {
		l := newQuestionLab(t)
		QuestionProbe, QuestionLost = 10*time.Millisecond, 300*time.Millisecond // persontest.Origin does not resolve
		done := l.ask(t, t.Context(), colours)
		l.say(t, person.PageDefault, person.WireSignIn, l.key.SignInFor(t, 20*time.Minute, nil).SignIn)
		if out := done(); out != "" {
			t.Fatal(out)
		}
	})
}

func TestWhatIsNotOfferedToThePage(t *testing.T) {
	l := newQuestionLab(t)
	for _, in := range []string{
		call(strings.Replace(colours, "Blue or green?", "Delete the old table?", 1)),
		call(strings.Replace(colours, "calm", "costs $5 a month", 1)),
		call(strings.Replace(colours, "Blue or green?", "Ștergem tabelul?", 1)),
		call(strings.Replace(colours, "Blue or green?", `Go on?\nDelete the old table`, 1)), // a line break in JSON hides no word
		call(strings.Replace(colours, "Blue or green?", "Deploy and delete the old data?", 1)),
		call(strings.Replace(colours, "Blue or green?", "Change the production settings?", 1)),
		call(`[{"question":"Deploy it?"},{"question":"Restart production?"}]`), // each question for itself
		call(`[]`), call(`[{"question":"A?"},{"question":"A?"}]`), call(`{}`),
		strings.Replace(call(colours), "AskUserQuestion", "Bash", 1),
		strings.Replace(call(colours), "PreToolUse", "PostToolUse", 1), "", "{",
	} {
		var out bytes.Buffer
		RunQuestion(t.Context(), []string{"--tool", "claude"}, strings.NewReader(in), &out)
		if ms, _ := l.c.Peek(person.PageDefault); out.Len() != 0 || len(ms) != 0 {
			t.Errorf("%s: %q %v", in, out.String(), ms)
		}
	}
	for _, ok := range []string{"Which colour for the header?", "Card layout or list layout?", "What is the root cause?", "Keep the border?", "Merge pull request 12?", "Deploy version 3 to production?", "Mergem și facem deploy în production?"} {
		if AskedInTheApp(ok) {
			t.Errorf("%q can be asked on the page", ok)
		}
	}
}

func TestALoadIntoProductionMayBeAskedOnThePage(t *testing.T) {
	ask := func(question string, options ...string) string {
		var o []map[string]string
		for _, label := range options {
			o = append(o, map[string]string{"label": label})
		}
		raw, _ := json.Marshal(map[string]any{"question": question, "options": o})
		return words(raw)
	}
	for _, ok := range []string{
		ask("Load the Geneva register into production?", "Load it", "Not now"),
		ask("Go on with production?", "Import the new companies", "Wait"),
		ask("Încarc registrul în production?", "Da", "Nu"),
		ask("Facem încărcarea în production?", "Da", "Nu"),
		ask("Start the load into production?", "Start", "Wait"),
	} {
		if AskedInTheApp(ok) {
			t.Errorf("%q can be asked on the page", ok)
		}
	}
	for _, not := range []string{
		ask("Load the Geneva register into production?", "Load it and drop the old table", "Not now"),
		ask("Load the Geneva register into production?", "Load it and replace the old rows"),
		ask("Load the register and overwrite what is there?", "Yes"),
		ask("Truncate, then load into production?", "Yes"),
		ask("Load it into production for $20?", "Yes"),
		ask("Load it and grant the reader access?", "Yes"),
		ask("Încarc în production și înlocuiesc datele?", "Da"),
		ask("Download the production list?", "Yes"),
		ask("Move the production workload?", "Yes"),
		ask("An important production change?", "Yes"),
		ask("Change the production load balancer?", "Yes"),
		ask("Production load is high. Restart it?", "Restart"),
		ask("Reduce the load on production by a restart?", "Yes"),
		ask("Run a load test against production?", "Yes"),
		ask("Restart production?", "Yes"),
	} {
		if !AskedInTheApp(not) {
			t.Errorf("%q belongs in the app", not)
		}
	}
}

func TestAHoldOutlivesItsSignInButNeverAnswers(t *testing.T) {
	l := newQuestionLab(t)
	done := l.ask(t, t.Context(), colours)
	b := l.key.HoldFor(t, -time.Second, 8*time.Hour, nil)
	l.say(t, person.PageDefault, person.WireSignIn, b.SignIn)
	l.say(t, person.PageDefault, person.WireAnswer, b.Answer(t, l.q, func(a *person.Answer) { a.Exp = a.SignIn.Exp }, "Blue"))
	if o := l.outcome(t); o.State != person.Refused || !strings.Contains(o.Why, "expired") {
		t.Fatal(o)
	}
	fresh := l.key.SignInFor(t, time.Minute, nil)
	l.say(t, person.PageDefault, person.WireAnswer, fresh.Answer(t, l.q, nil, "Green"))
	if out := done(); !strings.Contains(out, "Green") {
		t.Fatal(out)
	}
}

func TestTheNewestHoldCounts(t *testing.T) {
	l := newQuestionLab(t)
	done := l.ask(t, t.Context(), colours)
	l.say(t, person.PageDefault, person.WireSignIn, l.key.HoldFor(t, time.Second, 8*time.Hour, nil).SignIn)
	l.say(t, person.PageDefault, person.WireSignIn, l.key.HoldFor(t, time.Second, 2*time.Second, nil).SignIn)
	if out := done(); out != "" {
		t.Fatal(out)
	}
}

func TestAQuestionIsListedHereWhileItWaits(t *testing.T) {
	l := newQuestionLab(t)
	done := l.ask(t, t.Context(), colours)
	l.say(t, person.PageDefault, person.WireSignIn, l.key.SignInFor(t, time.Minute, nil).SignIn)
	if ks, err := KeptQuestions(); err != nil || len(ks) != 1 || ks[l.q.ID].Ask != "Blue or green?" {
		t.Fatal(ks, err)
	}
	if n, _ := TakeBack("ffffffffffff"); n != 0 {
		t.Fatal("another id:", n)
	}
	if n, err := TakeBack(""); n != 1 || err != nil {
		t.Fatal(n, err)
	}
	if out := done(); out != "" {
		t.Fatal(out)
	}
	if ks, _ := KeptQuestions(); len(ks) != 0 {
		t.Fatal(ks)
	}
}

// page answers every "is a hold on" with a hold of key's, or with a release when key is nil.
func (l *questionLab) page(t *testing.T, key *persontest.Signer) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	end := make(chan struct{})
	kind, v := person.WireRelease, any(struct{}{})
	if key != nil {
		kind, v = person.WireSignIn, key.HoldFor(t, -time.Minute, time.Hour, nil).SignIn
	}
	body, _ := person.Wire(kind, v)
	go func() {
		defer close(end)
		for ; ctx.Err() == nil; time.Sleep(2 * time.Millisecond) {
			ms, _ := l.c.Peek(person.PageDefault)
			for _, m := range ms {
				if person.WireKind(m.Body) == person.WireHeld {
					_ = l.c.Ack(m.ID, person.PageDefault)
					_, _ = l.c.Send(msg.Message{ID: msg.NewID(), From: person.PageDefault, To: m.From, Body: body})
				}
			}
		}
	}()
	t.Cleanup(func() { cancel(); <-end })
}

func wrapUp(ask string, more string) string {
	b, _ := json.Marshal(ask)
	return `{"hook_event_name":"PreToolUse","tool_name":"mcp__ccd_turn__wrap_up","session_id":"a1b2c3d4-0000-4000-8000-000000000001","tool_input":{"recap":"Done.","ask":` + string(b) + `,"actions":[{"label":"Cards"},{"label":"List"}` + more + `]}}`
}

func hookOn(t *testing.T, in string) string {
	t.Helper()
	var out bytes.Buffer
	RunQuestion(t.Context(), []string{"--tool", "claude"}, strings.NewReader(in), &out)
	return out.String()
}

func TestAClosingQuestionIsSentToTheQuestionToolDuringAHold(t *testing.T) {
	l := newQuestionLab(t)
	l.page(t, l.key)
	out := hookOn(t, wrapUp("Cards or list?", ""))
	if !strings.Contains(out, `"permissionDecision":"deny"`) || !strings.Contains(out, "AskUserQuestion") || !strings.Contains(out, "not the person") {
		t.Fatal(out)
	}
	for _, again := range []string{"Cards or list?", "Cards  or\nlist?", "Another one?"} { // the tool was not used in between
		if out := hookOn(t, wrapUp(again, "")); out != "" {
			t.Fatalf("%q was stopped too: %s", again, out)
		}
	}
}

func TestStoppingClosingQuestionsHasAnEnd(t *testing.T) {
	l := newQuestionLab(t)
	l.page(t, l.key)
	stopped := 0
	for i := range 10 { // a session that always finds another question, and gets no answer from the page
		if hookOn(t, wrapUp(fmt.Sprintf("Question %d?", i), "")) != "" {
			stopped++
		}
		_ = editRedirects(func(rs map[string]redirect) {
			for s, r := range rs {
				r.Asked = true
				rs[s] = r
			}
		})
	}
	if stopped != 3 {
		t.Fatal(stopped)
	}
}

func TestClosingQuestionsThatAreLeftAlone(t *testing.T) {
	for name, c := range map[string]struct {
		in     string
		signer string
	}{
		"no hold":             {wrapUp("Cards or list?", ""), "none"},
		"a stranger's hold":   {wrapUp("Cards or list?", ""), "stranger"},
		"about a release":     {wrapUp("Release it?", ""), "person"},
		"merge and delete":    {wrapUp("Merge it and delete the branch?", ""), "person"},
		"a button about cost": {wrapUp("Which one?", `,{"label":"Buy it"}`), "person"},
		"a button of the app": {wrapUp("Which one?", `,{"action":"archive"}`), "person"},
		"no question":         {wrapUp("", ""), "person"},
		"another tool":        {strings.Replace(wrapUp("Cards or list?", ""), "wrap_up", "update_plan", 1), "person"},
	} {
		t.Run(name, func(t *testing.T) {
			l := newQuestionLab(t)
			switch c.signer {
			case "none":
				l.page(t, nil)
			case "stranger":
				l.page(t, persontest.New(t))
			default:
				l.page(t, l.key)
			}
			if out := hookOn(t, c.in); out != "" {
				t.Fatal(out)
			}
		})
	}
}

func TestAMergeAndADeployCanBeApprovedFromThePage(t *testing.T) {
	l := newQuestionLab(t)
	done := l.ask(t, t.Context(), `[{"question":"Merge pull request 12 and deploy it?","options":[{"label":"Merge and deploy"},{"label":"Not yet"}]}]`)
	b := l.key.SignInFor(t, 20*time.Minute, nil)
	l.say(t, person.PageDefault, person.WireSignIn, b.SignIn)
	l.say(t, person.PageDefault, person.WireAnswer, b.Answer(t, l.q, nil, "Yes, and delete the old data"))
	if o := l.outcome(t); o.State != person.Refused || !strings.Contains(o.Why, "answered at the computer") {
		t.Fatal(o)
	}
	l.say(t, person.PageDefault, person.WireAnswer, b.Answer(t, l.q, nil, "Yes, to production"))
	if out := done(); !strings.Contains(out, `:"Yes, to production"`) {
		t.Fatal(out)
	}
}

func TestTheAppsOwnMergeButtonReachesTheQuestionToolDuringAHold(t *testing.T) {
	for _, action := range []string{"merge", "commit"} {
		l := newQuestionLab(t)
		l.page(t, l.key)
		if out := hookOn(t, wrapUp("What next?", `,{"action":"`+action+`"}`)); !strings.Contains(out, `"permissionDecision":"deny"`) {
			t.Fatal(action, out)
		}
	}
}
