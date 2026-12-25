package mcp

import (
	"errors"
	"strings"
	"time"

	"github.com/baditaflorin/aivoicebus/internal/client"
	"github.com/baditaflorin/aivoicebus/internal/identity"
	"github.com/baditaflorin/aivoicebus/internal/outbox"
	"github.com/baditaflorin/aivoicebus/internal/tasks"
)

// askAbout is aivoicebus_send's about: a question to a group about something the bus records is answered from
// the record (tasks.About) and not sent. text says what was looked at and did not answer it.
func askAbout(c *client.Client, about, to, kind, prio string) (text string, err error) {
	r, err := tasks.About(c, identity.Me(), about, to, kind, prio, time.Now())
	if err != nil {
		return "", err
	}
	var b strings.Builder
	for _, n := range r.Notes {
		b.WriteString("about: " + n + "\n")
	}
	if len(r.Answers) == 0 {
		return b.String(), nil
	}
	return "", outbox.Tag("answered-by-record", errors.New(b.String()+r.Refusal("call aivoicebus_send again with to %s, kind question and no about", "call it again without about"))) // nextstep: tasks.Recorded.Refusal says it
}
