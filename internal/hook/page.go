package hook

import (
	"encoding/json"
	"path/filepath"
	"strconv"
	"time"

	"github.com/baditaflorin/aivoicebus/internal/client"
	"github.com/baditaflorin/aivoicebus/internal/config"
	"github.com/baditaflorin/aivoicebus/internal/person"
)

// What the page says of itself on the roster (person.LabelPage and on), so that a hook writes a message only for what
// the roster cannot tell it: no message asks whether questions are kept, or offers one to a page nobody looks at.
// A page that says nothing is asked as before.

const (
	pageStale = 3 * time.Minute // the page says it again every minute (answers)
	holdFile  = "person-hold.json"
)

type pageSaid struct {
	id   string    // of the relay: another one has forgotten what the last one kept
	hold time.Time // until when it keeps questions; zero: it keeps none
	here bool      // the person is signed in there or looks at it
}

// readPage reads it; ok is false when the page does not say, or did not lately.
func readPage(c *client.Client, page string) (p pageSaid, ok bool) {
	rs, err := c.RosterSince(time.Now().Add(-pageStale))
	if err != nil {
		return p, false
	}
	for _, e := range rs {
		if e.Me != person.PageReader(page) || e.Labels[person.LabelPage] == "" {
			continue
		}
		until, err := strconv.ParseInt(e.Labels[person.LabelHold], 10, 64)
		if err != nil {
			return p, false
		}
		p = pageSaid{id: e.Labels[person.LabelPage], here: e.Labels[person.LabelHere] == "1"}
		if until > time.Now().Unix() {
			p.hold = time.Unix(until, 0)
		}
		return p, true
	}
	return p, false
}

// keptSignIn is the sign-in behind the hold the page says is on, when this machine was sent it before. Whoever uses it
// judges it anew: the file grants nothing the person did not sign.
func keptSignIn(hold time.Time) (s person.SignIn, ok bool) {
	text, err := config.ReadSmall(filepath.Join(config.Dir(), holdFile))
	if err != nil || json.Unmarshal([]byte(text), &s) != nil || s.Hold != hold.Unix() {
		return person.SignIn{}, false
	}
	return s, true
}

func keepSignIn(s person.SignIn) {
	if b, err := json.Marshal(s); err == nil {
		_ = config.UpdateSmall(holdFile, func(string) (string, error) { return string(b), nil })
	}
}
