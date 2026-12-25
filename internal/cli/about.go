package cli

import (
	"errors"
	"fmt"
	"time"

	"github.com/baditaflorin/aivoicebus/internal/client"
	"github.com/baditaflorin/aivoicebus/internal/identity"
	"github.com/baditaflorin/aivoicebus/internal/outbox"
	"github.com/baditaflorin/aivoicebus/internal/tasks"
	"github.com/baditaflorin/aivoicebus/internal/view"
)

// askAbout is send --about: a question to a group about something the bus records is answered from the record
// (tasks.About) and not sent. What was looked at and did not answer it is said on stderr, and the send goes on.
func askAbout(c *client.Client, about, to, kind, prio string, s Streams) error {
	r, err := tasks.About(c, identity.Me(), about, to, kind, prio, time.Now())
	if err != nil {
		return err
	}
	for _, n := range r.Notes {
		fmt.Fprintln(s.Err, "  --about: "+view.Sanitise(n))
	}
	if len(r.Answers) == 0 {
		return nil
	}
	return outbox.Tag("answered-by-record", errors.New(r.Refusal("aivoicebus send --to %s --kind question \"...\"", "run it again without --about"))) // nextstep: tasks.Recorded.Refusal says it
}
