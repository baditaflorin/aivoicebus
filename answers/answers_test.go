package answers

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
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
	r := New(Options{Nodes: []string{srv.URL}, Token: "tok", Every: 5 * time.Millisecond})
	ctx, cancel := context.WithCancel(context.Background())
	end := make(chan struct{})
	go func() { defer close(end); r.Run(ctx) }()
	l := &lab{r: r, h: r.Handler(), key: persontest.New(t), stop: func() { cancel(); <-end }}
	t.Cleanup(l.stop)
	l.key.EnrolPasskey(t, "test-key")
	return l
}

type page struct {
	Questions []Item `json:"questions"`
	Until     int64  `json:"signed_until"`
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
	if p, code := l.do(t, "POST", "/signin", b.SignIn); code != 200 || p.Until != b.SignIn.Exp {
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
		clear(l.r.items)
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
		"one at a time": func(t *testing.T, l *lab, id string) { l.do(t, "POST", "/release", map[string]string{"id": id}) },
		"on sign-out":   func(t *testing.T, l *lab, _ string) { l.do(t, "POST", "/signout", nil) },
		"when the page is closed": func(_ *testing.T, l *lab, _ string) {
			l.r.mu.Lock()
			l.r.seen = time.Now().Add(-time.Hour)
			l.r.mu.Unlock()
		},
		"when the dashboard stops": func(_ *testing.T, l *lab, _ string) { l.stop() },
	} {
		t.Run(name, func(t *testing.T) {
			l := newLab(t)
			l.do(t, "POST", "/signin", l.key.SignInFor(t, 20*time.Minute, nil).SignIn)
			done := ask(t)
			end(t, l, l.until(t, Waiting).ID)
			if out := done(); out != "" {
				t.Fatal(out)
			}
		})
	}
}

func TestAPasskeyThatIsNotEnrolledIsExplained(t *testing.T) {
	l := newLab(t)
	old := hook.QuestionSignIn
	hook.QuestionSignIn = 500 * time.Millisecond
	defer func() { hook.QuestionSignIn = old }()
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
		if ps := l.r.take(msg.Message{From: from, Body: body}, time.Now()); len(ps) != 0 || len(l.r.items) != 0 {
			t.Errorf("%s: %+v", from, ps)
		}
	}
}
