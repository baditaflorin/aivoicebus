package cli

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

// What a command prints in an agent's session is context it pays for, and a few long ones were most of
// it: in one machine's record 7 reads of 405 were half of all characters, the longest 115,000. A reading
// command therefore shows an agent at most outputMax characters: the beginning and the end, with what was
// cut between them said, and how to get all of it. A person's terminal is never cut.

const (
	// outputMaxEnv changes the limit; 0 lifts it.
	outputMaxEnv = "AIVOICEBUS_OUTPUT_MAX"
	outputMax    = 10_000
)

// cappedCommands print what was already there to be read, and can be run again. Not `wait` or `ask`,
// which hand over what arrives, nor `share`, whose output is a file that may be piped on.
var cappedCommands = map[string]bool{"inbox": true, "news": true, "thread": true, "queue": true, "status": true, "needs": true, "who": true, "usage": true, "retro": true}

// outputLimit is the most characters command may print, run with args; 0 for no limit.
func outputLimit(command string, args []string) int {
	if !cappedCommands[command] || !agentReader(command) || wantsJSON(args) {
		return 0
	}
	// --ack marks what is printed as read, so all of it is printed; --watch streams.
	if slices.ContainsFunc(args, func(a string) bool {
		name, _, _ := strings.Cut(strings.TrimLeft(a, "-"), "=")
		return strings.HasPrefix(a, "-") && (name == "ack" || name == "watch")
	}) {
		return 0
	}
	if v := os.Getenv(outputMaxEnv); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 0 {
			return n
		}
	}
	return outputMax
}

// capped holds a command's output until it is over, then prints as much as the limit allows.
type capped struct {
	bytes.Buffer
	to    io.Writer
	limit int
}

// release prints what was held: all of it within the limit, else whole lines from the beginning (two
// fifths) and from the end (the rest), which is where the newest entries are.
func (c *capped) release(errw io.Writer, command string) {
	text := c.String()
	total := utf8.RuneCountInString(text)
	if total <= c.limit {
		_, _ = io.WriteString(c.to, text)
		return
	}
	head := take(text, c.limit*2/5, false)
	tail := take(text[len(head):], c.limit-utf8.RuneCountInString(head), true)
	cut := total - utf8.RuneCountInString(head) - utf8.RuneCountInString(tail) // before a newline is added to head
	if !strings.HasSuffix(head, "\n") {
		head += "\n"
	}
	_, _ = fmt.Fprintf(c.to, "%s[aivoicebus] ... %d characters cut here ...\n%s", head, cut, tail)
	hint := "narrow it"
	switch command {
	case "who":
		hint = "narrow it (`aivoicebus who @repo=NAME`)"
	case "usage":
		hint = "read one subject (`aivoicebus usage TOPIC`)"
	case "inbox":
		hint = "read one message (`aivoicebus thread ID`)"
	}
	_, _ = fmt.Fprintf(errw, "[aivoicebus] showing %d of %d characters: %s, or all of it with %s=0 in front of the command.\n", total-cut, total, hint, outputMaxEnv)
}

// take is the whole lines at one end of text that fit in n characters. A line longer than n on its own
// is cut, so that there is always something to show.
func take(text string, n int, fromEnd bool) string {
	lines := strings.SplitAfter(text, "\n")
	if fromEnd {
		slices.Reverse(lines)
	}
	var kept []string
	for _, l := range lines {
		if l == "" {
			continue
		}
		size := utf8.RuneCountInString(l)
		if size > n {
			if len(kept) == 0 && n > 0 {
				r := []rune(l)
				if fromEnd {
					kept = append(kept, string(r[len(r)-n:]))
				} else {
					kept = append(kept, string(r[:n]))
				}
			}
			break
		}
		n -= size
		kept = append(kept, l)
	}
	if fromEnd {
		slices.Reverse(kept)
	}
	return strings.Join(kept, "")
}
