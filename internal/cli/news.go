package cli

import (
	"time"

	"github.com/baditaflorin/aivoicebus/internal/hook"
	"github.com/baditaflorin/aivoicebus/internal/identity"
	"github.com/baditaflorin/aivoicebus/internal/outbox"
	"github.com/baditaflorin/aivoicebus/internal/view"
)

// newsCmd prints what still stands of the announcements this session can read, read or not, a
// line a subject (view.News), after the person's standing rules; --repo gives the repository's page
// (hook.RepoPage). It marks nothing as read.
func newsCmd(args []string, s Streams) error {
	fs := newFlagSet("news")
	repo := fs.Bool("repo", false, "the page for the repository this session works in: the person's standing rules, what is held or was left there, what is open for you and the notices")
	if err := parseFlags(fs, args, s); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return outbox.Usagef("usage: news [--repo]   (what still stands, a line a subject; `aivoicebus inbox --all` lists every message)")
	}
	c, err := sessionClient()
	if err != nil {
		return err
	}
	if *repo {
		return hook.RepoPage(s.Out, c, identity.Me(), c.Labels)
	}
	ms, err := c.Inbox(identity.Me(), true)
	if err != nil {
		return err
	}
	hook.Rules(s.Out, c, identity.Me(), c.Labels, ms)
	view.News(s.Out, ms, time.Now())
	return nil
}
