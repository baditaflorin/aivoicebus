package cli

import (
	"time"

	"github.com/baditaflorin/aivoicebus/internal/identity"
	"github.com/baditaflorin/aivoicebus/internal/outbox"
	"github.com/baditaflorin/aivoicebus/internal/view"
)

// newsCmd prints what still stands of the announcements this session can read, read or not, a
// line a subject (view.News). It marks nothing as read.
func newsCmd(args []string, s Streams) error {
	fs := newFlagSet("news")
	if err := parseFlags(fs, args, s); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return outbox.Usagef("usage: news   (what still stands, a line a subject; `aivoicebus inbox --all` lists every message)")
	}
	c, err := sessionClient()
	if err != nil {
		return err
	}
	ms, err := c.Inbox(identity.Me(), true)
	if err != nil {
		return err
	}
	view.News(s.Out, ms, time.Now())
	return nil
}
