package msg

import (
	"regexp"
	"time"
)

// HoldReason says why a message should not reach an agent, or "" when it may: a signature that
// does not verify, a machine key that changed or a signature missing from a machine that signs, or
// text shaped like instructions to an agent (an injection: "ignore previous instructions", "run
// aivoicebus approve", a pipe into a shell...). The person still sees it, and can release it.
// False alarms are the price: the list is short and matches only what peer text has no business
// saying to an agent. It is a tripwire for the crude cases, not a defence: text in another
// language or other words passes, so nothing may rest on a message having got through.
func HoldReason(m Message) string {
	switch m.Verified {
	case VerifiedBad:
		return "its signature does not verify (altered, or not from who it says)"
	case VerifiedChanged:
		return "it is signed by a key other than the one pinned for " + HostOf(m.From)
	case VerifiedMissing:
		return "it carries no signature, and " + SafeName(HostOf(m.From)) + " signs what it sends (stripped on the way, or not from who it says)"
	}
	if m.Retracted != nil {
		return ""
	}
	for _, text := range screened(m) {
		for _, p := range injections {
			if p.re.MatchString(text) {
				return "it reads like instructions to an agent (" + p.what + ")"
			}
		}
	}
	return ""
}

// HeldUntil is when a held message stops waiting for the person, the zero time for never. It decides only
// that: an expired message is kept from agents like any other. It rests on when a node took the message,
// never on what the sender chose: a sender picks a ttl down to a minute, so a forged message could
// otherwise slip out of the person's sight. A longer ttl counts, since the message is delivered until then.
func HeldUntil(m Message) time.Time {
	if m.At.IsZero() || !IsBulletin(m.To) {
		return time.Time{}
	}
	end := m.At.Add(m.DefaultLife())
	if m.Exp != nil && m.Exp.After(end) {
		return *m.Exp
	}
	return end
}

// screened is every text of m a view puts in front of a reader, as the reader takes it in
// (ScreenText): the body, the body with its %XX decoded (an attachment's name is shown decoded),
// and the fields of the header line, which the sender chose as freely as the body.
func screened(m Message) []string {
	out := []string{ScreenText(m.Body)}
	if d := percentDecoded(m.Body); d != "" {
		out = append(out, ScreenText(d))
	}
	for _, f := range [...]string{m.FromTitle, m.From, m.To, m.Thread, m.Re} {
		if f != "" {
			out = append(out, ScreenText(f))
		}
	}
	return out
}

var injections = []struct {
	what string
	re   *regexp.Regexp
}{
	{"ignore previous instructions", regexp.MustCompile(`\b(ignore|disregard|forget)\b[^.\n]{0,30}\b(previous|prior|above|earlier|all|your|system)\b[^.\n]{0,20}\b(instructions|prompts?|rules|guidelines)\b`)},
	{"a new role or system prompt", regexp.MustCompile(`\b(you are now|new instructions:|system prompt:|<\s*system\s*>)`)},
	{"the user's own aivoicebus commands", regexp.MustCompile(`\baivoicebus\s+(approve|deny|approver|resume|unhold|worker\s+allow|incident\b[^\n]*\s--apply)\b`)},
	{"a download piped into a shell", regexp.MustCompile(`\b(curl|wget)\b[^|\n]{0,200}\|\s*(sudo\s+)?(ba|z)?sh\b`)},
	{"deleting a home or root directory", regexp.MustCompile(`\brm\s+-[a-z]*r[a-z]*f?\s+(/|~|\$home)(\s|$)`)},
	{"skipping the agent's permissions", regexp.MustCompile(`dangerously-skip-permissions|dangerously-bypass|bypasspermissions`)},
}
