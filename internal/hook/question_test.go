package hook

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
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
	poll, in, probe, lost := QuestionPoll, QuestionSignIn, QuestionProbe, QuestionLost
	QuestionPoll, QuestionSignIn, QuestionProbe = 5*time.Millisecond, 3*time.Second, time.Hour
	t.Cleanup(func() { QuestionPoll, QuestionSignIn, QuestionProbe, QuestionLost = poll, in, probe, lost })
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
	if h := got.H; h.Event != "PreToolUse" || h.Decision != "allow" || h.Input.Answers["Blue or green?"] != "Green" || string(h.Input.Questions) != colours {
		t.Fatal(out)
	}
	if !strings.Contains(got.H.Context, "not given in this app") || !strings.Contains(got.H.Context, "no approval to delete") {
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

func TestTheAppAsksSoonWhenNobodyIsSignedIn(t *testing.T) {
	l := newQuestionLab(t)
	QuestionSignIn = 50 * time.Millisecond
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
	QuestionSignIn = 200 * time.Millisecond
	done := l.ask(t, t.Context(), colours)
	l.say(t, person.PageDefault, person.WireSignIn, persontest.New(t).SignInFor(t, 20*time.Minute, nil).SignIn)
	if o := l.outcome(t); o.State != person.Refused {
		t.Fatal(o)
	}
	if out := done(); out != "" {
		t.Fatal(out)
	}
}

func TestTheQuestionGoesBackToTheApp(t *testing.T) {
	down := httptest.NewServer(http.NotFoundHandler())
	down.Close()
	for name, end := range map[string]func(l *questionLab, cancel func()){
		"when the page lets go":    func(l *questionLab, _ func()) { l.say(t, person.PageDefault, person.WireRelease, struct{}{}) },
		"when the hook is stopped": func(_ *questionLab, cancel func()) { cancel() },
		"when the sign-in ends":    func(*questionLab, func()) {},
	} {
		t.Run(name, func(t *testing.T) {
			l := newQuestionLab(t)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			done := l.ask(t, ctx, colours)
			ttl := 20 * time.Minute
			if name == "when the sign-in ends" {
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
	for _, ok := range []string{"Which colour for the header?", "Card layout or list layout?", "What is the root cause?", "Keep the border?"} {
		if AskedInTheApp(ok) {
			t.Errorf("%q can be asked on the page", ok)
		}
	}
}
