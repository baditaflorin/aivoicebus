package store

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/baditaflorin/aivoicebus/internal/msg"
)

const (
	asker = "desk/claude.q1"
	quiet = "lap/claude.q2"
)

func askQuiet(t *testing.T, s *Store, m msg.Message) msg.Message {
	t.Helper()
	m.From = asker
	if m.To == "" {
		m.To = quiet
	}
	if m.Body == "" {
		m.Body = "does the parser keep comments?"
	}
	return mustSend(t, s, m)
}

// withoutUnread is ms without the unread notices, for the tests that compare a read with the records.
func withoutUnread(ms []msg.Message) []msg.Message {
	if ms = slices.DeleteFunc(ms, msg.IsUnreadNotice); len(ms) == 0 {
		return nil
	}
	return ms
}

func unreadNotices(s *Store, me string) []msg.Message {
	var out []msg.Message
	for _, m := range s.InboxFor(me, false, nil) {
		if msg.IsUnreadNotice(m) {
			out = append(out, m)
		}
	}
	return out
}

// A question to one session that nobody reads for half an hour is told to its sender in one line, once,
// however many questions wait there, and on whichever node the sender reads next.
func TestTheSenderIsToldOnceThatNobodyReadItsQuestion(t *testing.T) {
	s, clock := retractStore(t)
	s.InboxFor(quiet, false, nil)
	m := askQuiet(t, s, msg.Message{Kind: msg.KindQuestion})
	askQuiet(t, s, msg.Message{Body: "and does it keep blank lines?"})
	*clock = clock.Add(msg.UnreadAfter - time.Second)
	if got := unreadNotices(s, asker); len(got) != 0 {
		t.Fatalf("told a second early: %+v", got)
	}
	*clock = clock.Add(time.Second)
	got := unreadNotices(s, asker)
	if len(got) != 1 {
		t.Fatalf("%d lines, want one: %+v", len(got), got)
	}
	n := got[0]
	if n.Re != m.ID || n.Kind != msg.KindProgress || n.Priority() == msg.PrioUrgent || strings.Contains(n.Body, "\n") || strings.Contains(n.Body, "comments") ||
		!strings.Contains(n.Body, quiet+" has not read your message "+m.ID+" and 1 more") || !strings.Contains(n.Body, "last heard from 30m ago") {
		t.Errorf("the line = %+v", n)
	}
	if len(unreadNotices(s, quiet)) != 0 || len(unreadNotices(s, "desk/claude.other")) != 0 {
		t.Error("somebody else than the sender is told")
	}
	if err := s.Ack(n.ID, asker); err != nil {
		t.Fatal(err)
	}
	askQuiet(t, s, msg.Message{Body: "a third one"})
	*clock = clock.Add(2 * msg.UnreadAfter)
	if got := unreadNotices(s, asker); len(got) != 0 {
		t.Errorf("told again about a session that still reads nothing: %+v", got)
	}
}

func TestNoLineForAMessageThatWasHeardOrAsksForNothing(t *testing.T) {
	for name, c := range map[string]struct {
		m    msg.Message
		then func(s *Store, m msg.Message)
	}{
		"read":            {then: func(s *Store, m msg.Message) { _ = s.Ack(m.ID, quiet) }},
		"read by another": {then: func(s *Store, m msg.Message) { _ = s.Ack(m.ID, "lap/claude.heir") }},
		"answered": {then: func(s *Store, m msg.Message) {
			mustSend(t, s, msg.Message{From: quiet, To: asker, Re: m.ID, Thread: m.Thread, Body: "yes"})
		}},
		"withdrawn": {then: func(s *Store, m msg.Message) { _, _ = s.Retract(m.ID, asker, false) }},
		"ended": {then: func(s *Store, m msg.Message) {
			mustSend(t, s, msg.Message{From: asker, To: quiet, Thread: m.Thread, Kind: msg.KindEnd, Body: "never mind"})
		}},
		"fyi":               {m: msg.Message{Prio: msg.PrioFYI}},
		"to a machine":      {m: msg.Message{To: "lap"}},
		"to the person":     {m: msg.Message{To: "lap/human"}},
		"a task":            {m: msg.Message{Kind: msg.KindTask}},
		"progress":          {m: msg.Message{Kind: msg.KindProgress}},
		"over before it is": {m: msg.Message{TTL: 600}},
	} {
		s, clock := retractStore(t)
		m := askQuiet(t, s, c.m)
		*clock = clock.Add(time.Second)
		if c.then != nil {
			c.then(s, m)
		}
		*clock = clock.Add(msg.UnreadAfter)
		if got := unreadNotices(s, asker); len(got) != 0 {
			t.Errorf("%s: the sender is told %q", name, got[0].Body)
		}
	}
}

// The line says who works in the place of a session that is gone, and stops a day later.
func TestTheUnreadLineNamesWhoIsThereNow(t *testing.T) {
	s, clock := retractStore(t)
	work := msg.Labels{"tool": "claude", "repo": "parser", "machine": "lap"}
	s.InboxFor(quiet, false, work)
	askQuiet(t, s, msg.Message{})
	*clock = clock.Add(msg.GoneAfter + msg.UnreadAfter)
	const heir = "lap/claude.h9"
	s.InboxFor("lap/claude.x", false, msg.Labels{"tool": "claude", "repo": "other", "machine": "lap"})
	if got := unreadNotices(s, asker); len(got) != 1 || !strings.Contains(got[0].Body, "aivoicebus who") {
		t.Fatalf("with nobody in its place: %+v", got)
	}
	s.InboxFor(heir, false, work)
	if got := unreadNotices(s, asker); len(got) != 1 || !strings.Contains(got[0].Body, heir+" works there now") {
		t.Errorf("with a session in its place: %+v", got)
	}
	*clock = clock.Add(msg.UnreadWindow)
	if got := unreadNotices(s, asker); len(got) != 0 {
		t.Errorf("still told a day later: %+v", got)
	}
}
