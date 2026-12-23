package view

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/baditaflorin/aivoicebus/internal/msg"
)

// How much of a message a hook puts into a session's context. What decides is not the length of the
// text but the request it takes to read the rest: that one reads the session's whole context again.
//
//   - A message to one session (or to one tool on one machine) is shown whole up to DirectWhole.
//   - A message to a group is one line: the first line of its body, HeadlineRunes at most. It is
//     handed to every session that starts, and nearly all of them have no use for it (about one in
//     sixty was ever opened), so the line names the command that reads the rest only when the
//     target names a repository: then the reader works in it. The id is in the header for the others.
//
// The message is stored and sent whole, and `inbox --full`, `thread`, `get` still show all of it.
const (
	// DirectWhole is the longest body, in runes as a reader sees it, of a message to one session
	// that is shown whole; a longer one is cut to the surface's own limit, with the command that
	// reads it all. Measured on two weeks of sessions: more than one in three of the cut ones was
	// opened, each with a request that read about 145k tokens from the cache, and text stays in
	// the context for about 380 requests more. At a cache read of 0.05 and a write of 2 times the
	// price of input, showing it whole is the cheaper up to about 1300 characters.
	DirectWhole = 1300
	// HeadlineRunes is how much of a headline's first line is kept.
	HeadlineRunes = 160
)

// Headliner says whether a message is shown as its headline. body is the message's text as a
// reader would see it (rendered and sanitised).
type Headliner func(m msg.Message, body string) bool

// Headlines is the rule the hooks use: every message to a group (msg.IsBroadcast) is a headline,
// except one that is urgent (its sender asked that it be seen), withdrawn, or a task the nodes offer
// to this reader alone (Message.Offer: it is this session's to take or pass on). It no longer
// depends on the rest of the inbox or on the time.
func Headlines([]msg.Message, time.Time) Headliner {
	return func(m msg.Message, _ string) bool {
		return msg.IsBroadcast(m.To) && m.Priority() != msg.PrioUrgent && m.Retracted == nil && m.Offer == nil
	}
}

// brief is body (m's, rendered and sanitised) as a surface with room for maxBody runes shows it.
func brief(m msg.Message, body string, maxBody int, headline Headliner) string {
	if headline != nil && headline(m, body) {
		if h, ok := headlineOf(body, m); ok {
			return h
		}
	}
	r := []rune(body)
	if len(r) <= maxBody || len(r) <= DirectWhole && !msg.IsBroadcast(m.To) {
		return body
	}
	return string(r[:graphemeCut(r, maxBody)]) + fmt.Sprintf(" […cut; full text: aivoicebus thread %s]", m.ID)
}

// namesRepo reports whether to is a selector that picks sessions by their repository.
func namesRepo(to string) bool {
	sel, err := msg.ParseSelector(to)
	return err == nil && slices.ContainsFunc(sel, func(t msg.Term) bool { return t.Key == "repo" && !t.Not })
}

// headlineOf is body (already sanitised) as one line: its first non-blank line, cut to
// HeadlineRunes, with an ellipsis when something was left out and, for a reader it concerns, the
// command that reads the rest. ok is false when body has no text to quote.
func headlineOf(body string, m msg.Message) (line string, ok bool) {
	rest := false
	for _, l := range strings.Split(body, "\n") {
		if l = strings.TrimSpace(l); l == "" {
			continue
		}
		if line != "" {
			rest = true
			break
		}
		line = l
	}
	if line == "" {
		return "", false
	}
	if r := []rune(line); len(r) > HeadlineRunes {
		line = string(r[:graphemeCut(r, HeadlineRunes)])
		rest = true
	}
	if rest {
		line += "…"
		if namesRepo(m.To) {
			line += fmt.Sprintf(" [aivoicebus thread %s for the rest]", OneLine(m.ID, msg.MaxRef))
		}
	}
	return line, true
}
