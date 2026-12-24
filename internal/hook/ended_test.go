//go:build unix

package hook

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/baditaflorin/aivoicebus/internal/person"
)

const endedSession = "a1b2c3d4-0000-4000-8000-000000000001" // that of call and wrapUp

// endedLab is a questionLab with a listener, whose hooks wait in a shell of their own as the real ones do.
type endedLab struct {
	*questionLab
	woken      chan string // what a waiting hook woke its session with; "" when it was sent away
	transcript string
	listen     func() // starts the listener, as a hook would
}

func newEndedLab(t *testing.T) *endedLab {
	l := &endedLab{questionLab: newQuestionLab(t), woken: make(chan string, 9)}
	poll, fast, again, attach, wait, start := EndedPoll, EndedFastPoll, EndedAskAgain, endedAttach, waitForBell, startListener
	now := wakeNow
	wakeNow = func(text string) { l.woken <- text }
	EndedPoll, EndedFastPoll = 5*time.Millisecond, 5*time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	var ends []chan struct{}
	l.listen = func() {
		end := make(chan struct{})
		ends = append(ends, end)
		go func() { defer close(end); Listen(ctx) }()
	}
	startListener = func() {}
	waitForBell = func(path string) {
		c := exec.CommandContext(ctx, "/bin/sh", "-c", bellWait, "bell", path)
		var said strings.Builder
		c.Stderr = &said
		if err := c.Start(); err != nil {
			t.Error(err)
			return
		}
		end := make(chan struct{})
		ends = append(ends, end)
		go func() {
			defer close(end)
			if err := c.Wait(); ctx.Err() == nil {
				if x, ok := err.(*exec.ExitError); said.Len() > 0 != (ok && x.ExitCode() == 2) {
					t.Errorf("woken with %q but %v", said.String(), err)
				}
				l.woken <- said.String()
			}
		}()
		for end := time.Now().Add(10 * time.Second); !bellHeard(path) && time.Now().Before(end); {
			time.Sleep(time.Millisecond)
		}
	}
	dir := filepath.Join(os.Getenv("HOME"), ".claude")
	t.Setenv("CLAUDE_CONFIG_DIR", dir)
	l.transcript = filepath.Join(dir, "t.jsonl")
	if os.MkdirAll(dir, 0o700) != nil || os.WriteFile(l.transcript, []byte(`{"type":"assistant"}`+"\n"), 0o600) != nil {
		t.Fatal("no transcript")
	}
	t.Cleanup(func() {
		cancel()
		for _, end := range ends {
			<-end
		}
		EndedPoll, EndedFastPoll, EndedAskAgain, endedAttach, waitForBell, startListener = poll, fast, again, attach, wait, start
		wakeNow = now
	})
	return l
}

func (l *endedLab) stop(t *testing.T, last string) {
	t.Helper()
	b, _ := json.Marshal(map[string]any{"hook_event_name": "Stop", "session_id": endedSession, "transcript_path": l.transcript, "last_assistant_message": last})
	if out := hookOn(t, string(b)); out != "" {
		t.Fatal(out)
	}
}

// offered is the page getting the ended question.
func (l *endedLab) offered(t *testing.T) person.Ended {
	t.Helper()
	m := l.next(t, person.WireEnded)
	var e person.Ended
	if err := person.Unwire(m.Body, &e); err != nil {
		t.Fatal(err)
	}
	l.q, l.me = e.Question, m.From
	return e
}

// record adds lines to the session's transcript, and wrote is somebody writing to the session.
func (l *endedLab) record(t *testing.T, lines ...string) {
	t.Helper()
	f, err := os.OpenFile(l.transcript, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	at := time.Now().Add(5 * time.Second).UTC().Format(time.RFC3339)
	for _, s := range lines {
		_, _ = f.WriteString(strings.ReplaceAll(s, "AT", at) + "\n")
	}
}
func (l *endedLab) wrote(t *testing.T) { t.Helper(); l.record(t, `{"type":"user","timestamp":"AT"}`) }

func (l *endedLab) says(t *testing.T, state, why string) {
	t.Helper()
	if o := l.outcome(t); o.State != state || o.ID != l.q.ID || !strings.Contains(o.Why, why) {
		t.Fatalf("got %+v, want %s %s", o, state, why)
	}
}

func (l *endedLab) wokenWith(t *testing.T) string {
	t.Helper()
	select {
	case s := <-l.woken:
		return s
	case <-time.After(10 * time.Second):
		t.Fatal("no waiting hook ended")
		return ""
	}
}

func (l *endedLab) answers(t *testing.T, words string) {
	t.Helper()
	l.say(t, person.PageDefault, person.WireAnswer, l.key.SignInFor(t, 20*time.Minute, nil).Answer(t, l.q, nil, words))
}

func asking(question string, labels ...string) string {
	var o []person.Option
	for _, x := range labels {
		o = append(o, person.Option{Label: x, Description: "as said"})
	}
	b, _ := json.Marshal([]map[string]any{{"question": question, "header": "Q", "multiSelect": false, "options": o}})
	return call(string(b))
}

func TestATapReachesASessionThatEndedItsTurn(t *testing.T) {
	l := newEndedLab(t)
	hookOn(t, wrapUp("Cards or a list?", "")) // no hold is on: the turn may end with it
	l.stop(t, "All done. It is ready.")
	l.listen()
	e := l.offered(t)
	if e.Asleep || e.Session != endedSession || !strings.Contains(e.Asked, "Cards or a list?") || !strings.Contains(e.Asked, `"List"`) || l.me != "air"+endedInbox {
		t.Fatalf("%+v from %s", e, l.me)
	}
	l.answers(t, "List")
	text := l.wokenWith(t)
	for _, want := range []string{"not the person", "carries no answer", "AskUserQuestion", "Cards or a list?", `"Cards", "List"`} {
		if !strings.Contains(text, want) {
			t.Fatalf("no %q in %q", want, text)
		}
	}
	if strings.Contains(text, "List.") || strings.Contains(strings.ToLower(text), "chose") {
		t.Fatal("the wake must not carry the answer:", text)
	}
	l.says(t, person.Waking, "")
	out := hookOn(t, asking("Cards  or a list?", "List", "Cards"))
	if !strings.Contains(out, `"Cards  or a list?":"List"`) || !strings.Contains(out, "not given in this app") {
		t.Fatal(out)
	}
	l.says(t, person.Delivered, "")
	if as, ok := takeEnded(endedSession, []person.Ask{{Question: "Cards or a list?"}}, false); ok {
		t.Fatal("one answer was given twice:", as)
	}
}

func TestAQuestionInTheClosingMessageIsOffered(t *testing.T) {
	l := newEndedLab(t)
	l.stop(t, "I looked at both.\n\n**Shall I use blue or green?**\n")
	l.listen()
	if e := l.offered(t); !strings.Contains(e.Asked, `"Shall I use blue or green?"`) {
		t.Fatal(e.Asked)
	}
	l.answers(t, "teal, if you can")
	l.wokenWith(t)
	l.says(t, person.Waking, "")
	if out := hookOn(t, asking("Shall I use blue or green?", "Blue", "Green")); !strings.Contains(out, "teal, if you can") {
		t.Fatal(out)
	}
	l.says(t, person.Delivered, "")
}

func TestOtherWordsGetNoAnswer(t *testing.T) {
	for name, c := range map[string]struct{ again, why string }{
		"another question": {asking("Cards, or shall I start over?", "Cards", "List"), "something else"},
		"a choice is gone": {asking("Cards or a list?", "Cards", "Table"), "something else"},
		"one for the app":  {strings.ReplaceAll(asking("Cards or a list?", "Cards", "List"), "as said", "deletes the old ones"), "at the computer"},
		"it never asks":    {"", "did not ask"},
	} {
		t.Run(name, func(t *testing.T) {
			l := newEndedLab(t)
			l.questionLab.page(t, nil) // no hold: a fresh question goes to the app
			QuestionReply = 50 * time.Millisecond
			hookOn(t, wrapUp("Cards or a list?", ""))
			l.stop(t, "Done.")
			if c.again == "" {
				EndedAskAgain = 100 * time.Millisecond
			}
			l.listen()
			l.offered(t)
			l.answers(t, "List")
			l.wokenWith(t)
			l.says(t, person.Waking, "")
			if c.again != "" {
				if out := hookOn(t, c.again); out != "" {
					t.Fatal(out)
				}
			}
			for { // the fresh question's own outcomes come from another inbox and have no id
				if o := l.outcome(t); o.ID != "" {
					if o.State != person.Refused || !strings.Contains(o.Why, c.why) {
						t.Fatal(o)
					}
					break
				}
			}
			if out := hookOn(t, asking("Cards or a list?", "Cards", "List")); out != "" {
				t.Fatal("too late, and still answered:", out)
			}
		})
	}
}

func TestASessionThatWentOnIsNotOffered(t *testing.T) {
	l := newEndedLab(t)
	l.stop(t, "Blue or green?")
	l.listen()
	l.offered(t)
	l.record(t, `{"type":"assistant","timestamp":"AT"}`, `{"type":"user","isMeta":true,"timestamp":"AT"}`)
	time.Sleep(50 * time.Millisecond)
	if loadEnded(endedSession) == nil {
		t.Fatal("dropped although nobody wrote to the session")
	}
	l.wrote(t)
	l.says(t, person.Closed, "")
	if s := l.wokenWith(t); s != "" {
		t.Fatal(s)
	}
}

func TestTheNextTurnReplacesTheQuestion(t *testing.T) {
	l := newEndedLab(t)
	l.stop(t, "Blue or green?")
	l.stop(t, "Red or black?")
	if s := l.wokenWith(t); s != "" {
		t.Fatal("the hook of the turn before must leave in silence:", s)
	}
	l.stop(t, "Done.")
	if s := l.wokenWith(t); s != "" || loadEnded(endedSession) != nil {
		t.Fatal("a turn without a question leaves none open", s)
	}
	if left, _ := filepath.Glob(endedPath("*.bell")); len(left) != 0 {
		t.Fatal(left)
	}
}

func TestAnAnswerWaitsForAPausedSession(t *testing.T) {
	l := newEndedLab(t)
	endedAttach = 0
	l.stop(t, "Blue or green?")
	gone := exec.Command("true")
	if err := gone.Run(); err != nil {
		t.Fatal(err)
	}
	_ = editEnded(endedSession, func(e *ended) *ended { e.Agent = gone.Process.Pid; return e }) // the app stopped the agent
	l.listen()
	if e := l.offered(t); !e.Asleep {
		t.Fatal("the page must know that nobody can be woken now")
	}
	if s := l.wokenWith(t); s != "" { // a waiter left behind is sent away
		t.Fatal(s)
	}
	l.answers(t, "Green")
	l.says(t, person.Kept, "")
	if as, ok := takeEnded(endedSession, []person.Ask{{Question: "Blue or green?"}}, false); ok {
		t.Fatal("given to a session that was not woken for it:", as)
	}
	resume := `{"hook_event_name":"SessionStart","source":"SOURCE","session_id":"` + endedSession + `"}`
	hookOn(t, strings.Replace(resume, "SOURCE", "compact", 1))
	if loadEnded(endedSession).Agent != gone.Process.Pid {
		t.Fatal("only a resume brings a session back")
	}
	l.wrote(t) // the word that made the app run it again
	time.Sleep(50 * time.Millisecond)
	hookOn(t, strings.Replace(resume, "SOURCE", "resume", 1))
	if s := l.wokenWith(t); !strings.Contains(s, "Blue or green?") || !strings.Contains(s, "written since settles it") {
		t.Fatal(s)
	}
	l.says(t, person.Waking, "")
	l.stop(t, "Going on.") // that short turn ends before the session read it
	if out := hookOn(t, asking("Blue or green?", "Blue", "Green")); !strings.Contains(out, `"Blue or green?":"Green"`) {
		t.Fatal(out)
	}
	l.stop(t, "Green it is.") // sooner than the listener looks
	l.says(t, person.Delivered, "")
}

func TestForgedAnswersWakeNobody(t *testing.T) {
	l := newEndedLab(t)
	l.stop(t, "Blue or green?")
	l.listen()
	l.offered(t)
	b := l.key.SignInFor(t, 20*time.Minute, nil)
	a := b.Answer(t, l.q, nil, "Blue")
	a.Answers = []string{"Green"} // changed on the way
	l.say(t, person.PageDefault, person.WireAnswer, a)
	l.says(t, person.Refused, "signature")
	l.say(t, person.PageDefault, person.WireAnswer, b.Answer(t, l.q, nil, "yes, and delete the rest"))
	l.says(t, person.Refused, "at the computer")
	l.say(t, "evil/answers", person.WireAnswer, b.Answer(t, l.q, nil, "Blue"))
	other := l.q
	other.Session = "a1b2c3d4-0000-4000-8000-000000000002"
	l.say(t, person.PageDefault, person.WireAnswer, b.Answer(t, other, nil, "Blue"))
	l.says(t, person.Refused, "another session")
	select {
	case s := <-l.woken:
		t.Fatal(s)
	default:
	}
	if as, ok := takeEnded(endedSession, []person.Ask{{Question: "Blue or green?"}}, false); ok {
		t.Fatal(as)
	}
}

func TestEndingsThatAreNotOffered(t *testing.T) {
	l := newEndedLab(t)
	for name, do := range map[string]func(){
		"no question":           func() { l.stop(t, "Shall I? I did.") },
		"for the app":           func() { l.stop(t, "Shall I delete the old backups?") },
		"wrap_up, for the app":  func() { hookOn(t, wrapUp("Delete the old backups?", "")); l.stop(t, "Shall I go on?") },
		"a button only the app": func() { hookOn(t, wrapUp("Go on?", `,{"action":"archive"}`)); l.stop(t, "Go on?") },
		"too long":              func() { l.stop(t, strings.Repeat("long ", 200)+"?") },
	} {
		if do(); loadEnded(endedSession) != nil {
			t.Error(name)
		}
	}
	if ok, err := person.UntrustPasskey("test-key"); !ok || err != nil {
		t.Fatal(ok, err)
	}
	if l.stop(t, "Blue or green?"); loadEnded(endedSession) != nil {
		t.Error("no passkey is enrolled")
	}
}

func TestOneListenerThatEndsByItself(t *testing.T) {
	l := newEndedLab(t)
	l.stop(t, "Blue or green?")
	l.listen()
	l.offered(t)
	finishesWithin(t, 10*time.Second, func() { Listen(t.Context()) }) // one runs
	l.stop(t, "Done.")
	l.says(t, person.Closed, "")
	for end := time.Now().Add(10 * time.Second); ; time.Sleep(time.Millisecond) {
		if f, err := os.OpenFile(endedPath(".listen.lock"), os.O_RDWR, 0); err == nil {
			err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
			f.Close()
			if err == nil {
				return
			}
		}
		if time.Now().After(end) {
			t.Fatal("it still runs with nothing to listen for")
		}
	}
}

func TestTheListenerGoesByTheMachinesOwnFiles(t *testing.T) {
	newQuestionLab(t)
	_ = os.WriteFile(filepath.Join(filepath.Dir(endedDir()), "token"), []byte("t"), 0o600)
	got := strings.Join(listenerEnv([]string{"PATH=/bin", "AIVOICEBUS_ME=air/x", "AIVOICEBUS_TOKEN=one-session's", "AIVOICEBUS_URL=http://n", "AIVOICEBUS_ANSWERS=p/a"}), " ")
	if got != "PATH=/bin AIVOICEBUS_ME=air/question.ended AIVOICEBUS_URL=http://n AIVOICEBUS_ANSWERS=p/a" {
		t.Fatal(got)
	}
}
