package cli

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/baditaflorin/aivoicebus/internal/client"
	"github.com/baditaflorin/aivoicebus/internal/msg"
	"github.com/baditaflorin/aivoicebus/internal/person"
	"github.com/baditaflorin/aivoicebus/internal/person/persontest"
)

const (
	askedID  = "0123456789abcdef0123456789abcdef"
	askerBox = "air/question.0123456789ab"
)

type answerLab struct {
	c   *client.Client
	key *persontest.Signer
}

// newAnswerLab is a Mac with a fingerprint key, on which the person runs `person answer`.
func newAnswerLab(t *testing.T) answerLab {
	t.Helper()
	mesh(t)
	l := answerLab{key: withFinger(t, "laptop")}
	t.Setenv("AIVOICEBUS_ME", "laptop/shell")
	old, wait := agentCaller, TouchedWait
	agentCaller = func() (bool, string) { return false, "" }
	TouchedWait = 2 * time.Second
	t.Cleanup(func() { agentCaller, TouchedWait = old, wait })
	c, err := client.FromEnv()
	if err != nil {
		t.Fatal(err)
	}
	l.c = c
	return l
}

func (l answerLab) post(t *testing.T, from, to, re, kind string, v any) {
	t.Helper()
	body, err := person.Wire(kind, v)
	if err == nil {
		_, err = l.c.Send(msg.Message{ID: msg.NewID(), From: from, To: to, Re: re, Body: body})
	}
	if err != nil {
		t.Fatal(err)
	}
}

func (l answerLab) ask(t *testing.T, from string, asks ...person.Ask) {
	t.Helper()
	asked, _ := json.Marshal(asks)
	l.post(t, from, "laptop/person", "", person.WireAsk, person.Question{ID: askedID, Machine: "air", Session: "s1", Title: "a title\n\n\nwith lines",
		Asked: string(asked), At: time.Now(), Touch: "delete", By: []string{person.TouchKey}})
}

// touched waits for the signed answer at the asking machine and returns the message's id.
func (l answerLab) touched() string {
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(2 * time.Millisecond) {
		ms, _ := l.c.Peek(askerBox)
		for _, m := range ms {
			if person.WireKind(m.Body) == person.WireTouched {
				return m.ID
			}
		}
	}
	return ""
}

// typing answers every number prompt with 1 and goes on at every "more"; it returns the prompts.
func typing(t *testing.T) *[]string {
	t.Helper()
	old := askLine
	t.Cleanup(func() { askLine = old })
	var prompts []string
	askLine = func(s Streams, prompt string) (string, error) {
		prompts = append(prompts, prompt)
		if len(prompts) > 500 {
			t.Fatal("asked without end")
		}
		if strings.Contains(prompt, "more") {
			return "", nil
		}
		return "1", nil
	}
	return &prompts
}

func TestEveryPartOfWhatIsSignedCanBeReadBeforeTheTouch(t *testing.T) {
	l := newAnswerLab(t)
	prompts := typing(t)
	one := []person.Option{{Label: "Yes", Description: "line one\n\n\n\nline two"}}
	l.ask(t, askerBox,
		person.Ask{Question: "Delete the old table?" + strings.Repeat("\n", 300) + "Keep the logs?", Header: "Tables", Options: one},
		person.Ask{Question: "Drop the second index? " + strings.Repeat("and also read this part ", 300) + "the very end", Header: "Index", Options: one},
		person.Ask{Question: "Purge the third queue?", Header: "Queue", Options: one},
		person.Ask{Question: "Publish the fourth release?", Header: "Release", Multi: true, Options: one})
	done := make(chan struct{})
	go func() {
		defer close(done)
		if id := l.touched(); id != "" {
			l.post(t, askerBox, "laptop/person", id, person.WireOutcome, person.Outcome{State: person.Delivered})
		}
	}()
	code, out, e := run(t, "", "person", "answer", "0123")
	<-done
	if code != 0 || !strings.Contains(out, "took your answer") {
		t.Fatal(code, out, e)
	}
	words := strings.Join(strings.Fields(strings.ReplaceAll(out, "│", " ")), " ") // as read, over the cut lines
	for _, want := range []string{"Tables", "Index", "Queue", "Release", "Delete the old table?", "Keep the logs?", "the very end", "line two", "several"} {
		if !strings.Contains(words, want) {
			t.Errorf("not printed: %q", want)
		}
	}
	// nothing an agent wrote scrolls a screen away unread: no empty lines of its making, no line wider than a terminal,
	// and a pause before a screenful is over
	if strings.Contains(out, "\n\n\n") || strings.Contains(e, "\n\n\n") {
		t.Error("empty lines of the question's making")
	}
	for _, line := range strings.Split(out, "\n") {
		if n := len([]rune(line)); n > 80 {
			t.Errorf("a line of %d", n)
		}
	}
	if more := strings.Count(strings.Join(*prompts, "\n"), "more"); more < strings.Count(out, "\n")/40 || more == 0 {
		t.Errorf("%d pauses for %d lines", more, strings.Count(out, "\n"))
	}
	rs := l.key.Reasons()
	if len(rs) != 1 {
		t.Fatal(rs)
	}
	for _, want := range []string{"on air", "4 answers", "Delete the old", "Drop the second", "Purge the third", "Publish the fourth"} {
		if !strings.Contains(rs[0], want) {
			t.Errorf("the dialog does not say %q: %s", want, rs[0])
		}
	}
}

func TestOnlyTheAskingQuestionsOwnSenderIsBelieved(t *testing.T) {
	l := newAnswerLab(t)
	typing(t)
	ask := person.Ask{Question: "Delete it?", Options: []person.Option{{Label: "Yes"}}}
	for _, from := range []string{"evil/question.0123456789ab", "air/claude.a1", "air/question.ffffffffffff"} {
		l.ask(t, from, ask)
	}
	if _, out, _ := run(t, "", "person", "answer"); !strings.Contains(out, "no destructive question waits") {
		t.Fatal("a question from another sender is listed:", out)
	}
	l.ask(t, askerBox, ask)
	l.post(t, "evil/claude.a1", "laptop/person", "", person.WireOutcome, person.Outcome{ID: askedID, State: person.Closed})
	if _, out, _ := run(t, "", "person", "answer"); !strings.Contains(out, "Delete it?") {
		t.Fatal("another sender took the question off the list:", out)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		if id := l.touched(); id != "" {
			l.post(t, "evil/claude.a1", "laptop/person", id, person.WireOutcome, person.Outcome{State: person.Delivered})
		}
	}()
	code, out, e := run(t, "", "person", "answer", "0123")
	<-done
	if code == 0 || strings.Contains(out, "took your answer") || !strings.Contains(e, "has not confirmed") {
		t.Fatal("a stranger's \"delivered\" was believed:", code, out, e)
	}
}
