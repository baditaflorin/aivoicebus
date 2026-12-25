package tasks

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/baditaflorin/aivoicebus/internal/msg"
)

// PassingNote reports whether m is a note to everyone that asks nothing of its reader: not a task,
// a question or a reply, not urgent (so never a pause or a resume), not a correction, not the
// person's or the node's, and naming none of names (the reader's machine and repository). Most of
// a busy day's messages are these: a standby that takes only what is addressed (OnlyAddressed)
// leaves them in the inbox. Anything in doubt is not one.
func PassingNote(m msg.Message, names []string) bool {
	if m.To != "all" && m.To != "*/*" || m.Kind != "" || m.Re != "" || m.Priority() == msg.PrioUrgent ||
		m.Offer != nil || m.Amends != nil || msg.PersonTagged(m) || msg.IsSystemSender(m.From) {
		return false
	}
	for _, n := range names {
		if mentions(m.Body, n) {
			return false
		}
	}
	return true
}

// Notice reports whether m is a notice: an fyi to a group that answers nothing. It expects no reply, so it does
// not end a standing-by wait and interrupt what its session is on (the hooks only count it); it waits in the
// inbox. Anything in doubt is not one.
func Notice(m msg.Message) bool {
	if m.Priority() != msg.PrioFYI || !msg.IsBroadcast(m.To) || m.Kind != "" || m.Re != "" ||
		m.Offer != nil || m.Amends != nil || m.Person != "" || msg.PersonTagged(m) || msg.IsSystemSender(m.From) {
		return false
	}
	_, _, pause := msg.ParsePause(m.Body)
	return !pause && !msg.IsResume(m.Body)
}

// mentions reports whether name stands in text as a word of its own, whatever its case.
func mentions(text, name string) bool {
	if name == "" {
		return false
	}
	text, name = strings.ToLower(text), strings.ToLower(name)
	word := func(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }
	for from := 0; ; {
		i := strings.Index(text[from:], name)
		if i < 0 {
			return false
		}
		i += from
		before, _ := utf8.DecodeLastRuneInString(text[:i])
		after, _ := utf8.DecodeRuneInString(text[i+len(name):])
		if !word(before) && !word(after) {
			return true
		}
		from = i + 1
	}
}
