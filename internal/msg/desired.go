package msg

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"regexp"
	"strings"
)

// Desired state: what each machine should have, kept on the bus as one note per thing instead of a task
// per upgrade (docs/reference.md). A record is an ordinary note whose first line is
//
//	[desired] tool:gh>=2.50.0
//
// with the sender as who set it, the message's lifetime as when it lapses, and [key: desired:tool:gh] so
// a later one replaces it. No node knows anything about it, so every node carries it; a client that
// predates it shows an fyi note. A client that knows it shows it to no session as a message: each machine
// compares itself and says what is missing in one line. Nothing is ever installed, run or answered.

// DesiredTag starts a desired-state record.
const DesiredTag = "[desired]"

// desiredFileRe is what a file condition of a record may hold: the line each machine prints names the
// condition, so it is one word with nothing that reads as a sentence.
var desiredFileRe = regexp.MustCompile(`^~/[A-Za-z0-9._@+/-]{1,80}$`)

// ParseDesiredCond reads the condition of a record: ParseCond, and for a path a narrower shape.
func ParseDesiredCond(s string) (Cond, error) {
	c, err := ParseCond(s)
	if err == nil && c.Kind == CondFile && !desiredFileRe.MatchString(c.Arg) {
		return Cond{}, errors.New("a desired file is ~/PATH of letters, digits and . _ @ + - only, at most 80 characters")
	}
	return c, err
}

// DesiredBody is the text of a record: the condition, then why, on lines of their own.
func DesiredBody(c Cond, why string) string {
	body := DesiredTag + " " + c.String()
	if why = strings.TrimSpace(why); why != "" {
		body += "\n" + why
	}
	return body
}

// DesiredOf is the condition of m when it is a record: a plain note whose first line says so. A condition
// this release does not know makes it no record, so it is shown as the note it is.
func DesiredOf(m Message) (Cond, bool) {
	if m.Kind != "" || m.Retracted != nil {
		return Cond{}, false
	}
	line, _, _ := strings.Cut(m.Body, "\n")
	rest, ok := strings.CutPrefix(strings.TrimSpace(line), DesiredTag+" ")
	if !ok {
		return Cond{}, false
	}
	c, err := ParseDesiredCond(rest)
	return c, err == nil
}

// DropDesired is ms without the records, which are no mail for a session.
func DropDesired(ms []Message) []Message {
	out := ms[:0:0]
	for _, m := range ms {
		if _, ok := DesiredOf(m); !ok {
			out = append(out, m)
		}
	}
	return out
}

// DesiredSubject names the one thing a condition is about, so that a later record about it (another
// version, say) replaces an earlier one: the tool, the hook, the release, the fact, the unit or the path.
func DesiredSubject(c Cond) string {
	s := c.Kind + ":" + c.Arg
	switch c.Kind {
	case CondRelease:
		s = ToolAiVoiceBus
	case CondTool:
		name, _ := c.ToolArg()
		s = c.Kind + ":" + name
	case CondHas:
		if q, err := ParseFactQuery(c.Arg); err == nil && (q.Name == FactFleetGuard || q.Name == FactFleetCtx) {
			s = c.Kind + ":" + q.Name
		}
	}
	// a key holds no / or ~ and is at most 64 characters: anything else is named by its hash
	if key := "desired:" + s; ValidWantKey(key) {
		return s
	}
	sum := sha256.Sum256([]byte(s))
	return c.Kind + ":" + hex.EncodeToString(sum[:8])
}

// DesiredKey is the [key:] of a record about c.
func DesiredKey(c Cond) string { return "desired:" + DesiredSubject(c) }
