//go:build unix

package hook

import (
	"context"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/baditaflorin/aivoicebus/internal/client"
	"github.com/baditaflorin/aivoicebus/internal/msg"
	"github.com/baditaflorin/aivoicebus/internal/person"
)

// pageSays declares what a page says of itself, as the answers relay does.
func pageSays(t *testing.T, c *client.Client, hold int64, here bool) {
	t.Helper()
	l := msg.Labels{person.LabelPage: "p1", person.LabelHold: strconv.FormatInt(hold, 10), person.LabelHere: "0"}
	if here {
		l[person.LabelHere] = "1"
	}
	if err := c.Declare(person.PageReader(person.PageDefault), l); err != nil {
		t.Fatal(err)
	}
}

func silent(t *testing.T, c *client.Client, when string) {
	t.Helper()
	if ms, err := c.Peek(person.PageDefault); err != nil || len(ms) != 0 {
		t.Fatal(when, "the page was written to:", ms, err)
	}
}

func TestAPageThatKeepsNoQuestionsIsNotAsked(t *testing.T) {
	l := newQuestionLab(t)
	pageSays(t, l.c, 0, false)
	for _, in := range []string{call(colours), wrapUp("Cards or list?", "")} {
		if out := hookOn(t, in); out != "" {
			t.Fatal(out)
		}
	}
	silent(t, l.c, "with no hold:")
}

func TestAQuestionKeptInTheAppIsShownWhereItWaits(t *testing.T) {
	l := newQuestionLab(t)
	pageSays(t, l.c, time.Now().Add(time.Hour).Unix(), false)
	in := call(`[{"question":"Delete the old table?","header":"Table","options":[{"label":"Delete"},{"label":"Keep"}]}]`)
	if out := hookOn(t, in); out != "" {
		t.Fatal("the app must ask:", out)
	}
	m := l.next(t, person.WireAsk)
	var q person.Question
	if err := person.Unwire(m.Body, &q); err != nil {
		t.Fatal(err)
	}
	if q.AppOnly != "delete" || q.Machine != "air" || q.Asked != `[{"question":"Delete the old table?","header":"Table"}]` {
		t.Fatalf("%+v", q)
	}
	silent(t, l.c, "after the one notice:")
}

func TestAHoldIsAskedForOnce(t *testing.T) {
	l := newQuestionLab(t)
	b := l.key.HoldFor(t, -time.Minute, time.Hour, nil).SignIn
	pageSays(t, l.c, b.Hold, false)
	done := make(chan bool)
	go func() { done <- HoldIsOn(t.Context(), l.c, person.PageDefault, "air") }()
	l.me = l.next(t, person.WireHeld).From
	l.say(t, person.PageDefault, person.WireSignIn, b)
	if !<-done {
		t.Fatal("the hold was not believed")
	}
	if !HoldIsOn(t.Context(), l.c, person.PageDefault, "air") {
		t.Fatal("the hold was forgotten")
	}
	silent(t, l.c, "for the hold it was shown:")
	pageSays(t, l.c, b.Hold+60, false) // another one: asked again
	ctx, cancel := context.WithCancel(t.Context())
	go func() { done <- HoldIsOn(ctx, l.c, person.PageDefault, "air") }()
	l.next(t, person.WireHeld)
	cancel()
	<-done
}

func TestAQuestionNamesTheSignInItHasAndWritesNothingAfterARelease(t *testing.T) {
	l := newQuestionLab(t)
	b := l.key.HoldFor(t, -time.Minute, time.Hour, nil).SignIn
	pageSays(t, l.c, b.Hold, false)
	keepSignIn(b)
	done := make(chan string)
	go func() {
		var out strings.Builder
		RunQuestion(t.Context(), []string{"--tool", "claude"}, strings.NewReader(call(colours)), &out)
		done <- out.String()
	}()
	m := l.next(t, person.WireAsk)
	if m.Re != person.HoldRef(b) {
		t.Fatal("the page was not told that the sign-in is here:", m.Re)
	}
	l.me = m.From
	l.say(t, person.PageDefault, person.WireRelease, struct{}{})
	if out := <-done; out != "" {
		t.Fatal(out)
	}
	silent(t, l.c, "after its own release:")
}

func TestNothingIsOfferedWhileNobodyLooks(t *testing.T) {
	l := newEndedLab(t)
	old := EndedPageRead
	EndedPageRead = 5 * time.Millisecond
	t.Cleanup(func() { EndedPageRead = old })
	pageSays(t, l.c, 0, false)
	l.stop(t, "Shall I use blue or green?")
	l.listen()
	time.Sleep(200 * time.Millisecond)
	silent(t, l.c, "with nobody looking:")
	pageSays(t, l.c, 0, true)
	if e := l.offered(t); !strings.Contains(e.Asked, "Shall I use blue or green?") {
		t.Fatal(e.Asked)
	}
}
