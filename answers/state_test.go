package answers

import (
	"strconv"
	"testing"
	"time"

	"github.com/baditaflorin/aivoicebus/internal/client"
	"github.com/baditaflorin/aivoicebus/internal/msg"
	"github.com/baditaflorin/aivoicebus/internal/person"
)

// says waits until the roster shows the relay saying what ok wants.
func (l *lab) says(t *testing.T, ok func(msg.Labels) bool) {
	t.Helper()
	c := &client.Client{URLs: l.o.Nodes, Token: l.o.Token, Silent: true}
	var got msg.Labels
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(2 * time.Millisecond) {
		rs, err := c.RosterSince(time.Now().Add(-time.Minute))
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range rs {
			if e.Me == person.PageReader(person.PageDefault) {
				if got = e.Labels; got[person.LabelPage] != "" && ok(got) {
					return
				}
			}
		}
	}
	t.Fatalf("the relay says %v", got)
}

func TestTheRelaySaysOnTheRosterWhatAHookWouldAsk(t *testing.T) {
	l := newLab(t)
	is := func(hold int64, here string) func(msg.Labels) bool {
		return func(s msg.Labels) bool {
			return s[person.LabelHold] == strconv.FormatInt(hold, 10) && s[person.LabelHere] == here
		}
	}
	l.says(t, is(0, "0"))
	l.do(t, "GET", "/?hidden=1", nil)
	time.Sleep(50 * time.Millisecond)
	l.says(t, is(0, "0"))
	l.do(t, "GET", "/", nil)
	l.says(t, is(0, "1"))
	b := l.key.SignInFor(t, 20*time.Minute, nil).SignIn
	l.do(t, "POST", "/signin", b)
	l.says(t, is(b.Hold, "1"))
	l.do(t, "POST", "/unhold", nil)
	l.says(t, is(0, "1")) // the sign-in ended with the hold; the look of a moment ago still counts
}
