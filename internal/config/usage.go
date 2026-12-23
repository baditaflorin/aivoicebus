package config

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"time"
)

// What aivoicebus prints for agents on this machine: every hook output, MCP tool result and
// agent-facing CLI read is one line of usage.jsonl (mode 0600; at most usageKeep bytes, then
// usage.jsonl.1). A command's output may go through a pipe before the agent sees it, so this is a
// ceiling: `aivoicebus tokens` uses it only for a session that has no transcript to measure
// (internal/transcript). Counts only: never the text. The same file keeps friction lines (NoteFriction): what got in a session's way, as a
// cause word, for `aivoicebus retro`.

const (
	usageFile = "usage.jsonl"
	usageKeep = 2 << 20
)

// UsageLine is one record: for whom how many characters were printed, by what ("hook:start", "mcp:aivoicebus_wait", "cli:inbox").
// A line with a Friction word counts no context: it says that What failed for Me, and why.
type UsageLine struct {
	At       time.Time `json:"at"`
	Me       string    `json:"me"`
	What     string    `json:"what"`
	Chars    int       `json:"chars"`
	Friction string    `json:"friction,omitempty"` // the cause, one word such as "timeout" or "node:rate_sender"
	Ref      string    `json:"ref,omitempty"`      // the message it was about, when there is one
}

// What a friction line may hold. Nothing else is ever written, so an error's text, a message's body
// or a secret cannot get into the file by way of one.
var (
	causeWord = regexp.MustCompile(`^[a-z0-9_:-]{1,40}$`)
	whatWord  = regexp.MustCompile(`^(cli|mcp):[a-z0-9_-]{1,40}$`)
	refWord   = regexp.MustCompile(`^[0-9a-f]{10}$`)
)

// NoteUsage records that what printed chars characters for me. Best effort: a failure to
// write is not the caller's problem.
func NoteUsage(me, what string, chars int) {
	if chars > 0 {
		note(UsageLine{Me: me, What: what, Chars: chars})
	}
}

// NoteFriction records that what ("cli:send", "mcp:aivoicebus_task") failed for me because of cause;
// ref is the message it was about, or "". A cause or what that is not a plain word is dropped.
func NoteFriction(me, what, cause, ref string) {
	if !causeWord.MatchString(cause) || !whatWord.MatchString(what) {
		return
	}
	if _, err := os.Stat(Dir()); err != nil {
		return // a machine that is not set up: a refused `join` or `start` leaves nothing behind
	}
	if !refWord.MatchString(ref) {
		ref = ""
	}
	note(UsageLine{Me: me, What: what, Friction: cause, Ref: ref})
}

// note appends u, stamped now, unless the person turned the log off (AIVOICEBUS_USAGE=off).
func note(u UsageLine) {
	if os.Getenv("AIVOICEBUS_USAGE") == "off" {
		return
	}
	dir := Dir()
	if dir == "" || os.MkdirAll(dir, 0o700) != nil {
		return
	}
	p := filepath.Join(dir, usageFile)
	if fi, err := os.Stat(p); err == nil && fi.Size() > usageKeep {
		_ = os.Rename(p, p+".1")
	}
	f, err := os.OpenFile(p, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	u.At = time.Now().UTC()
	b, _ := json.Marshal(u)
	_, _ = f.Write(append(b, '\n'))
}

// ReadUsage returns the records since since, the rotated file's first.
func ReadUsage(since time.Time) []UsageLine {
	var out []UsageLine
	for _, name := range []string{usageFile + ".1", usageFile} {
		f, err := os.Open(filepath.Join(Dir(), name))
		if err != nil {
			continue
		}
		sc := bufio.NewScanner(f)
		for sc.Scan() {
			var u UsageLine
			if json.Unmarshal(sc.Bytes(), &u) == nil && !u.At.Before(since) {
				out = append(out, u)
			}
		}
		f.Close()
	}
	return out
}
