package answers

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/baditaflorin/aivoicebus/internal/hook"
	"github.com/baditaflorin/aivoicebus/internal/msg"
	"github.com/baditaflorin/aivoicebus/internal/person"
	"github.com/baditaflorin/aivoicebus/internal/person/persontest"
	"github.com/baditaflorin/aivoicebus/internal/server"
	"github.com/baditaflorin/aivoicebus/internal/store"
)

type lab struct {
	o    Options
	r    *Relay
	h    http.Handler
	key  *persontest.Signer
	stop func()
}

// newLab is a node, the relay as a dashboard runs it with a machine token of its own, and this machine ("air").
func newLab(t *testing.T) *lab {
	t.Helper()
	s, err := store.Open(t.TempDir(), "n1")
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(server.NewHandler(s, "tok", server.WithVersion("0.23.0")))
	t.Cleanup(srv.Close)
	for k, v := range map[string]string{"HOME": t.TempDir(), "AIVOICEBUS_URL": srv.URL, "AIVOICEBUS_TOKEN": "tok", "AIVOICEBUS_OFF": "", "AIVOICEBUS_ME": "air/claude.a1b2", "AIVOICEBUS_ANSWERS": ""} {
		t.Setenv(k, v)
	}
	old := hook.QuestionPoll
	hook.QuestionPoll = 5 * time.Millisecond
	t.Cleanup(func() { hook.QuestionPoll = old })
	l := &lab{o: Options{Nodes: []string{srv.URL}, Token: "tok", Every: 5 * time.Millisecond, Keep: filepath.Join(t.TempDir(), "kept.json")}, key: persontest.New(t)}
	l.start(t)
	l.key.EnrolPasskey(t, "test-key")
	return l
}

func (l *lab) start(t *testing.T) {
	l.r = New(l.o)
	l.h = l.r.Handler()
	ctx, cancel := context.WithCancel(context.Background())
	end := make(chan struct{})
	r := l.r
	go func() { defer close(end); r.Run(ctx) }()
	l.stop = func() { cancel(); <-end }
	t.Cleanup(l.stop)
}

type page struct {
	Questions []Item `json:"questions"`
	AppOnly   []Item `json:"app_only"`
	Ended     []Item `json:"ended"`
	Until     int64  `json:"held_until"`
	Error     string `json:"error"`
}

func (l *lab) do(t *testing.T, method, path string, body any) (page, int) {
	t.Helper()
	b, _ := json.Marshal(body)
	w := httptest.NewRecorder()
	l.h.ServeHTTP(w, httptest.NewRequest(method, path, bytes.NewReader(b)))
	var p page
	if err := json.Unmarshal(w.Body.Bytes(), &p); err != nil {
		t.Fatal(w.Code, w.Body.String())
	}
	return p, w.Code
}

func (l *lab) until(t *testing.T, state string) Item {
	t.Helper()
	var p page
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(2 * time.Millisecond) {
		p, _ = l.do(t, "GET", "/", nil)
		for _, it := range p.Questions {
			if it.State == state {
				return it
			}
		}
	}
	t.Fatalf("nothing is %s: %+v", state, p.Questions)
	return Item{}
}

func ask(t *testing.T) (done func() string) {
	var out bytes.Buffer
	end := make(chan struct{})
	in := `{"hook_event_name":"PreToolUse","tool_name":"AskUserQuestion","session_id":"a1b2c3d4-0000-4000-8000-000000000001","tool_input":{"questions":[{"question":"Blue or green?","options":[{"label":"Blue"},{"label":"Green"}]}]}}`
	ctx := t.Context()
	go func() {
		defer close(end)
		hook.RunQuestion(ctx, []string{"--tool", "claude"}, strings.NewReader(in), &out)
	}()
	t.Cleanup(func() { <-end })
	return func() string { <-end; return out.String() }
}

func TestFromThePageToTheSessionAndBack(t *testing.T) {
	l := newLab(t)
	b := l.key.SignInFor(t, 20*time.Minute, nil)
	if p, code := l.do(t, "POST", "/signin", b.SignIn); code != 200 || p.Until != b.SignIn.Hold {
		t.Fatal(code, p)
	}
	for _, colour := range []string{"Green", "A colour of my own"} { // one sign-in, two questions
		done := ask(t)
		it := l.until(t, Waiting)
		if it.Machine != "air" || it.Agent != "claude" || !strings.Contains(it.Asked, "Blue or green?") {
			t.Fatalf("%+v", it)
		}
		a := b.Answer(t, it.Question, nil, colour)
		if _, code := l.do(t, "POST", "/answer", a); code != 200 {
			t.Fatal(code)
		}
		if out := done(); !strings.Contains(out, colour) {
			t.Fatal(out)
		}
		l.until(t, person.Delivered)
		if p, code := l.do(t, "POST", "/answer", a); code != http.StatusConflict || p.Error == "" {
			t.Fatal("a second answer:", code, p)
		}
		l.r.mu.Lock()
		clear(l.r.s.Items)
		l.r.mu.Unlock()
	}
}

func TestARefusalIsShownAndTheQuestionStaysOpen(t *testing.T) {
	l := newLab(t)
	b := l.key.SignInFor(t, 20*time.Minute, nil)
	l.do(t, "POST", "/signin", b.SignIn)
	done := ask(t)
	it := l.until(t, Waiting)
	l.do(t, "POST", "/answer", b.Answer(t, it.Question, func(a *person.Answer) { a.Session = "another" }, "Green"))
	if got := l.until(t, person.Refused); !strings.Contains(got.Why, "another session") {
		t.Fatalf("%+v", got)
	}
	l.do(t, "POST", "/answer", b.Answer(t, it.Question, nil, "Green"))
	if out := done(); !strings.Contains(out, "Green") {
		t.Fatal(out)
	}
}

func TestQuestionsGoBackToTheApp(t *testing.T) {
	for name, end := range map[string]func(t *testing.T, l *lab, id string){
		"one at a time":          func(t *testing.T, l *lab, id string) { l.do(t, "POST", "/release", map[string]string{"id": id}) },
		"when the hold is ended": func(t *testing.T, l *lab, _ string) { l.do(t, "POST", "/unhold", nil) },
		"at the computer": func(t *testing.T, _ *lab, id string) {
			if n, err := hook.TakeBack(id[:8]); n != 1 || err != nil {
				t.Fatal(n, err)
			}
		},
		"when the page forgot them": func(t *testing.T, l *lab, _ string) {
			l.stop()
			if err := os.Remove(l.o.Keep); err != nil {
				t.Fatal(err)
			}
			l.start(t)
		},
	} {
		t.Run(name, func(t *testing.T) {
			l := newLab(t)
			old := hook.QuestionStill
			hook.QuestionStill = 50 * time.Millisecond
			defer func() { hook.QuestionStill = old }()
			l.do(t, "POST", "/signin", l.key.HoldFor(t, time.Minute, 8*time.Hour, nil).SignIn)
			done := ask(t)
			end(t, l, l.until(t, Waiting).ID)
			if out := done(); out != "" {
				t.Fatal(out)
			}
		})
	}
}

// A break: the sign-in that started the hold is long over, no page is open, and the dashboard was restarted.
func TestAQuestionAskedDuringABreakWaitsForTheNextSignIn(t *testing.T) {
	l := newLab(t)
	old := l.key.HoldFor(t, -time.Minute, time.Hour, nil)
	l.do(t, "POST", "/signin", old.SignIn)
	done := ask(t)
	it := l.until(t, Waiting)
	l.stop()
	l.start(t)
	if again := l.until(t, Waiting); again.ID != it.ID {
		t.Fatal(again)
	}
	l.do(t, "POST", "/answer", old.Answer(t, it.Question, func(a *person.Answer) { a.Exp = a.SignIn.Exp }, "Blue"))
	if got := l.until(t, person.Refused); !strings.Contains(got.Why, "expired") {
		t.Fatalf("a hold alone must not answer: %+v", got)
	}
	b := l.key.SignInFor(t, 20*time.Minute, nil)
	l.do(t, "POST", "/signin", b.SignIn)
	l.do(t, "POST", "/answer", b.Answer(t, it.Question, nil, "Green"))
	if out := done(); !strings.Contains(out, `"Blue or green?":"Green"`) {
		t.Fatal(out)
	}
}

func TestAnEndedHoldStaysEnded(t *testing.T) {
	l := newLab(t)
	phone, desk := l.key.SignInFor(t, 20*time.Minute, nil), l.key.SignInFor(t, 20*time.Minute, nil)
	l.do(t, "POST", "/signin", phone.SignIn)
	l.do(t, "POST", "/signin", desk.SignIn)
	if p, _ := l.do(t, "POST", "/unhold", nil); p.Until != 0 {
		t.Fatal(p)
	}
	l.stop()
	l.start(t)
	for _, s := range []person.SignIn{phone.SignIn, desk.SignIn} {
		if _, code := l.do(t, "POST", "/signin", s); code != http.StatusConflict {
			t.Fatal("an old sign-in switched it on again:", code)
		}
	}
	begun := time.Now()
	if out := ask(t)(); out != "" || time.Since(begun) > 2*time.Second {
		t.Fatal("with no hold the app asks at once:", out, time.Since(begun))
	}
	if _, code := l.do(t, "POST", "/signin", l.key.SignInFor(t, time.Minute, nil).SignIn); code != 200 {
		t.Fatal(code)
	}
}

func TestAPasskeyThatIsNotEnrolledIsExplained(t *testing.T) {
	l := newLab(t)
	old := hook.QuestionReply
	hook.QuestionReply = 500 * time.Millisecond
	defer func() { hook.QuestionReply = old }()
	l.do(t, "POST", "/signin", persontest.New(t).SignInFor(t, 20*time.Minute, nil).SignIn)
	if out := ask(t)(); out != "" {
		t.Fatal(out)
	}
	if it := l.until(t, person.Refused); it.Why == "" {
		t.Fatalf("%+v", it)
	}
}

func TestWhatTheRelayRefuses(t *testing.T) {
	l := newLab(t)
	for name, c := range map[string]struct {
		path string
		body any
		code int
	}{
		"a long sign-in":      {"/signin", l.key.SignInFor(t, time.Hour, nil).SignIn, 400},
		"an old sign-in":      {"/signin", l.key.SignInFor(t, -time.Minute, nil).SignIn, 400},
		"a long hold":         {"/signin", l.key.HoldFor(t, time.Minute, 9*time.Hour, nil).SignIn, 400},
		"a hold too short":    {"/signin", l.key.HoldFor(t, time.Minute, time.Second, nil).SignIn, 400},
		"no sign-in":          {"/signin", map[string]string{"x": "y"}, 400},
		"an unknown question": {"/answer", person.Answer{Question: "none"}, 409},
		"an unknown release":  {"/release", map[string]string{"id": "none"}, 409},
	} {
		if p, code := l.do(t, "POST", c.path, c.body); code != c.code || p.Error == "" {
			t.Errorf("%s: %d %+v", name, code, p)
		}
	}
	// A machine cannot ask in another's name, and a stale question is in the app already.
	l.do(t, "POST", "/signin", l.key.SignInFor(t, time.Minute, nil).SignIn)
	for from, q := range map[string]person.Question{
		"pro/question.1": {ID: "1", Machine: "air", Asked: "[]", At: time.Now()},
		"air/question.2": {ID: "2", Machine: "air", Asked: "[]", At: time.Now().Add(-time.Hour)},
		"air/question.3": {ID: "3", Machine: "air", Asked: "no", At: time.Now()},
	} {
		body, _ := person.Wire(person.WireAsk, q)
		ps := l.r.take(msg.Message{From: from, Body: body}, time.Now()) // it is told to ask in its app
		if len(ps) != 1 || ps[0].kind != person.WireRelease || len(l.r.s.Items) != 0 {
			t.Errorf("%s: %+v", from, ps)
		}
	}
}

func TestAQuestionKeptInItsAppIsShownAndTakesNoAnswer(t *testing.T) {
	l := newLab(t)
	b := l.key.SignInFor(t, 20*time.Minute, nil)
	asked := func(id, word string) msg.Message {
		body, err := person.Wire(person.WireAsk, person.Question{ID: id, Machine: "air", Session: "s-1", Asked: `[{"question":"Delete it?"}]`, At: time.Now(), AppOnly: word})
		if err != nil {
			t.Fatal(err)
		}
		return msg.Message{From: "air/question." + id, Body: body}
	}
	if ps := l.r.take(asked("a1", "delete"), time.Now()); len(ps) != 0 || len(l.r.s.Items) != 0 {
		t.Fatal("with no hold it is neither kept nor answered:", ps)
	}
	l.do(t, "POST", "/signin", b.SignIn)
	l.r.mu.Lock()
	l.r.s.Strangers["air"] = stranger{At: time.Now()}
	l.r.mu.Unlock()
	if ps := l.r.take(asked("a1", "delete"), time.Now()); len(ps) != 0 {
		t.Fatal("no hook waits for a reply:", ps)
	}
	if len(l.r.s.Strangers) != 1 {
		t.Fatal("the notice says nothing about the passkey: the machine still does not know it")
	}
	p, _ := l.do(t, "GET", "/", nil)
	if len(p.Questions) != 0 || len(p.AppOnly) != 1 || p.AppOnly[0].AppOnly != "delete" || p.AppOnly[0].Machine != "air" {
		t.Fatalf("%+v", p)
	}
	if p, code := l.do(t, "POST", "/answer", b.Answer(t, p.AppOnly[0].Question, nil, "Yes")); code != http.StatusConflict || !strings.Contains(p.Error, "only be answered on air") {
		t.Fatal(code, p.Error)
	}
	l.r.take(asked("a2", ""), time.Now()) // the session went on to another question
	if p, _ = l.do(t, "GET", "/", nil); len(p.AppOnly) != 0 || len(p.Questions) != 1 {
		t.Fatalf("%+v", p)
	}
	// its app answered it: it is gone, and holds no place
	body, err := person.Wire(person.WireAsk, person.Question{ID: "b2", Machine: "air", Session: "s-2", Asked: `[{"question":"Delete it?"}]`, At: time.Now(), AppOnly: "delete"})
	if err != nil {
		t.Fatal(err)
	}
	l.r.take(msg.Message{From: "air/question.b2", Body: body}, time.Now())
	over, err := person.Wire(person.WireOutcome, person.Outcome{State: person.Closed})
	if err != nil {
		t.Fatal(err)
	}
	l.r.take(msg.Message{From: "air/question.b2", Body: over}, time.Now())
	l.r.mu.Lock()
	defer l.r.mu.Unlock()
	if l.r.s.Items["b2"] != nil {
		t.Fatalf("still held: %+v", l.r.s.Items["b2"])
	}
}

func TestTheRelaySaysWhichTextsAPageMayNotDecide(t *testing.T) {
	l := newLab(t)
	w := httptest.NewRecorder()
	l.h.ServeHTTP(w, httptest.NewRequest("POST", "/check", strings.NewReader(`{"texts":["Cards or list?","Delete it?"]}`)))
	if w.Code != 200 || strings.TrimSpace(w.Body.String()) != `{"kept":["","delete"]}` {
		t.Fatal(w.Code, w.Body.String())
	}
}

func TestADestructiveQuestionTakesOnlyATouchedAnswer(t *testing.T) {
	l := newLab(t)
	b := l.key.SignInFor(t, 20*time.Minute, nil)
	l.do(t, "POST", "/signin", b.SignIn)
	asked := func(id string, by ...string) person.Question {
		q := person.Question{ID: id, Machine: "air", Session: "s-" + id, Asked: `[{"question":"Delete it?"}]`, At: time.Now(), Touch: "delete", By: by}
		body, err := person.Wire(person.WireAsk, q)
		if err != nil {
			t.Fatal(err)
		}
		l.r.take(msg.Message{From: "air/question." + id, Body: body}, time.Now())
		return q
	}
	q := asked("t1", person.TouchPasskey)
	if p, code := l.do(t, "POST", "/answer", b.Answer(t, q, nil, "Yes")); code != http.StatusConflict || !strings.Contains(p.Error, "touch of its own") {
		t.Fatal(code, p.Error)
	}
	if p, code := l.do(t, "POST", "/touched", l.key.Touch(t, q, nil, nil, "Yes")); code != http.StatusOK || len(p.Questions) != 1 || p.Questions[0].State != Sent {
		t.Fatal(code, p.Error)
	}
	laptopOnly := asked("t2", person.TouchKey)
	if p, code := l.do(t, "POST", "/touched", l.key.Touch(t, laptopOnly, nil, nil, "Yes")); code != http.StatusConflict {
		t.Fatal(code, p.Error)
	}
}
