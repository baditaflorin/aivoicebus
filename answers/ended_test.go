package answers

import (
	"net/http"
	"testing"
	"time"

	"github.com/baditaflorin/aivoicebus/internal/client"
	"github.com/baditaflorin/aivoicebus/internal/hook"
	"github.com/baditaflorin/aivoicebus/internal/msg"
	"github.com/baditaflorin/aivoicebus/internal/person"
)

const listener = "air/question.ended"

// machine is what a computer's listener sends (hook.Listen).
func (l *lab) machine(t *testing.T, kind string, v any) {
	t.Helper()
	body, err := person.Wire(kind, v)
	if err == nil {
		_, err = (&client.Client{URLs: l.o.Nodes, Token: l.o.Token, NoSign: true, Silent: true}).Send(msg.Message{ID: msg.NewID(), From: listener, To: person.PageDefault, Body: body})
	}
	if err != nil {
		t.Fatal(err)
	}
}

// gets is the listener receiving the next message of kind.
func (l *lab) gets(t *testing.T, kind string) msg.Message {
	t.Helper()
	c := &client.Client{URLs: l.o.Nodes, Token: l.o.Token, NoSign: true, Silent: true}
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(2 * time.Millisecond) {
		ms, _ := c.Peek(listener)
		for _, m := range ms {
			_ = c.Ack(m.ID, listener)
			if person.WireKind(m.Body) == kind {
				return m
			}
			t.Fatalf("got %s, want %s", person.WireKind(m.Body), kind)
		}
	}
	t.Fatalf("the machine got no %s", kind)
	return msg.Message{}
}

func (l *lab) ended(t *testing.T, ok func(p page) bool) page {
	t.Helper()
	var p page
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(2 * time.Millisecond) {
		if p, _ = l.do(t, "GET", "/", nil); ok(p) {
			return p
		}
	}
	t.Fatalf("still %+v", p)
	return p
}

func endedQuestion(t *testing.T, session string) person.Question {
	t.Helper()
	q, err := hook.NewQuestion(session, "claude", "Palette", []person.Ask{{Question: "Blue or green?"}})
	if err != nil {
		t.Fatal(err)
	}
	return q
}

func TestAnEndedQuestionIsKeptApartAndNeedsNoHold(t *testing.T) {
	l := newLab(t)
	q := endedQuestion(t, "s1")
	l.machine(t, person.WireEnded, person.Ended{Question: q, Asleep: true})
	is := func(state string) func(page) bool {
		return func(p page) bool { return len(p.Ended) == 1 && p.Ended[0].State == state }
	}
	if p := l.ended(t, is(Waiting)); len(p.Questions) != 0 || p.Until != 0 || !p.Ended[0].Asleep {
		t.Fatalf("%+v", p) // nobody waits: never among the questions of agents that stopped
	}
	l.machine(t, person.WireEnded, person.Ended{Question: q})
	l.ended(t, func(p page) bool { return is(Waiting)(p) && !p.Ended[0].Asleep })

	second := endedQuestion(t, "s2")
	second.At = second.At.Add(time.Second)
	l.machine(t, person.WireEnded, person.Ended{Question: second})
	l.ended(t, func(p page) bool { return len(p.Ended) == 2 })
	b := l.key.SignInFor(t, 20*time.Minute, nil)
	if _, code := l.do(t, "POST", "/signin", b.SignIn); code != http.StatusOK {
		t.Fatal(code)
	}
	l.gets(t, person.WireSignIn) // once for the machine, so it looks more often now
	a := b.Answer(t, q, nil, "Green")
	if p, code := l.do(t, "POST", "/answer", a); code != http.StatusOK || p.Ended[0].State != Sent {
		t.Fatal(code, p)
	}
	l.gets(t, person.WireAnswer)
	for _, state := range []string{person.Kept, person.Waking} {
		l.machine(t, person.WireOutcome, person.Outcome{ID: q.ID, State: state})
		l.ended(t, func(p page) bool { return p.Ended[0].State == state && p.Ended[1].State == Waiting })
		if _, code := l.do(t, "POST", "/answer", a); code != http.StatusConflict {
			t.Fatal("a second answer while the first is on its way:", code)
		}
	}
	l.stop() // and a restart forgets none of it
	l.start(t)
	l.machine(t, person.WireOutcome, person.Outcome{ID: q.ID, State: person.Delivered})
	l.ended(t, func(p page) bool { return p.Ended[0].State == person.Delivered && p.Ended[1].State == Waiting })

	if p, code := l.do(t, "POST", "/unhold", nil); code != http.StatusOK || p.Ended[1].State != Waiting {
		t.Fatal("ending the hold is about agents that wait:", code, p)
	}
	l.machine(t, person.WireOutcome, person.Outcome{ID: second.ID, State: person.Closed}) // that session went on
	l.ended(t, func(p page) bool { return p.Ended[1].State == person.Closed })
}

func TestAWokenSessionThatIsNeverHeardOfAgain(t *testing.T) {
	l := newLab(t)
	l.stop()
	q := endedQuestion(t, "s1")
	now := time.Now()
	take := func(from, kind string, v any) {
		body, _ := person.Wire(kind, v)
		l.r.take(msg.Message{From: from, Body: body}, now)
	}
	take(listener, person.WireEnded, person.Ended{Question: q})
	take("mini/question.ended", person.WireOutcome, person.Outcome{ID: q.ID, State: person.Delivered})
	take(listener, person.WireOutcome, person.Outcome{State: person.Closed}) // of a question that waits, not of this one
	if it := l.r.s.Items[q.ID]; it.State != Waiting {
		t.Fatal(it.State)
	}
	take(listener, person.WireOutcome, person.Outcome{ID: q.ID, State: person.Waking})
	l.r.turn(now.Add(waking - time.Minute))
	if it := l.r.s.Items[q.ID]; it.State != person.Waking {
		t.Fatal(it.State)
	}
	l.r.turn(now.Add(waking + time.Minute))
	if it := l.r.s.Items[q.ID]; it.State != person.Refused || it.Why == "" {
		t.Fatal(it.State)
	}
	take(listener, person.WireOutcome, person.Outcome{ID: q.ID, State: person.Closed})
	if it := l.r.s.Items[q.ID]; it.State != person.Refused || it.Done.IsZero() {
		t.Fatal("over, and the page still says why:", it.State, it.Done)
	}
	other := endedQuestion(t, "s2")
	other.Machine = "mini"
	take(listener, person.WireEnded, person.Ended{Question: other})
	other.Machine, other.At = "air", now.Add(-person.HoldTTL-time.Minute)
	take(listener, person.WireEnded, person.Ended{Question: other})
	if len(l.r.s.Items) != 1 {
		t.Fatal("another machine's, or a stale one, was taken")
	}
}
