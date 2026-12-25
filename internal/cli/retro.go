package cli

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/baditaflorin/aivoicebus/internal/config"
	"github.com/baditaflorin/aivoicebus/internal/identity"
	"github.com/baditaflorin/aivoicebus/internal/msg"
	"github.com/baditaflorin/aivoicebus/internal/outbox"
	"github.com/baditaflorin/aivoicebus/internal/view"
	"github.com/baditaflorin/aivoicebus/internal/worker"
)

// The friction log and `retro`: what got in the way of the sessions on this machine, ranked, so the
// tool is improved where it fails most. Each line is a command, a cause word, a session and a time
// (config.NoteFriction): no message text, no error text, nothing a peer wrote.

// setupCommands set a machine up or take it down. They say what went wrong themselves and leave
// nothing behind when they fail, so no friction line is written for them.
var setupCommands = map[string]bool{"join": true, "start": true, "setup": true, "uninstall": true}

// noteFriction records a command that failed. args are its arguments, looked at only to tell a
// session standing by (a bare `wait`) from one waiting for something.
func noteFriction(command string, args []string, err error, code int) {
	if cause := frictionCause(command, args, err, code); cause != "" && !setupCommands[command] {
		config.NoteFriction(identity.Me(), "cli:"+command, cause, "")
	}
}

// frictionCause is why command failed, as one word; "" when its exit code is not a failure.
func frictionCause(command string, args []string, err error, code int) string {
	if err == nil || code == exitOK {
		return ""
	}
	if why := outbox.Tagged(err); why != "" {
		return why
	}
	var ee exitError
	if !errors.As(err, &ee) {
		return outbox.CauseOf(err)
	}
	// The command said what happened itself. Most such codes are an answer, not a fault (`needs
	// --check` found something, `doctor` found a problem, `after` hands on its command's code).
	switch {
	case command == "lease" && code == exitLeaseHeld:
		return "lease-held"
	case command == "after" || command == "lease":
		return ""
	case code == exitUsage:
		return "usage" // a flag the command does not have
	case code == exitTimeout && command == "wait" && !waitsForSomething(args):
		return "" // standing by, and nothing came
	case code == exitTimeout:
		return "timeout"
	case code == exitUnseen:
		return "nobody-read"
	case code == exitNotFound && (command == "ask" || command == "task" || command == "send"):
		return "nobody-took-it"
	case code == exitFailure && command == "claim":
		return "claim-lost"
	}
	return ""
}

func waitsForSomething(args []string) bool {
	return slices.ContainsFunc(args, func(a string) bool {
		flag, _, _ := strings.Cut(strings.TrimLeft(a, "-"), "=")
		return strings.HasPrefix(a, "-") && (flag == "thread" || flag == "from")
	})
}

// retryWithin is how soon the same session failing the same way in the same command counts as a retry.
const retryWithin = 10 * time.Minute

// frictionRow is one cause, ranked.
type frictionRow struct {
	Cause    string    `json:"cause"`
	Where    string    `json:"where"`
	Count    int       `json:"count"`
	Retries  int       `json:"retries"`
	Sessions int       `json:"sessions"`
	Last     time.Time `json:"last"`
	Hint     string    `json:"hint,omitempty"`
}

type retroView struct {
	Since time.Time     `json:"since"`
	Total int           `json:"total"`
	Rows  []frictionRow `json:"causes"`
}

// frictionHints says what a person or an agent does about a cause, or where to look in the tool.
var frictionHints = map[string]string{
	"usage":                "wrong flags or arguments: the command's -h; if it recurs, the help misleads",
	"unknown-command":      "a command that does not exist was tried: `aivoicebus help`",
	"timeout":              "no answer in the time given: longer --wait-reply, or `aivoicebus ping` first",
	"nobody-took-it":       "no session took it: `aivoicebus who`, or --fallback to another machine",
	"nobody-read":          "nobody read it before the deadline: check the target with `aivoicebus ping`",
	"target-not-seen":      "the target was not seen lately: `aivoicebus who`, or --queue",
	"target-quiet":         "everyone addressed has been silent: `aivoicebus who`, or --queue",
	"task-expired":         "claimed after it expired: the sender gives it a longer --ttl",
	"task-expired-waiting": "it expired while its sender waited: nobody there takes tasks",
	"claim-lost":           "another session claimed it first: nothing to do",
	"task-closed":          "claimed or declined after it was closed: nothing to do",
	"secret":               "the message looked like it held a credential: say where it lives instead",
	"to-everyone":          "a message to all with no reason: @repo=NAME, or --why",
	"urgent-fanout":        "urgent to many sessions: --prio ask, or a narrower target",
	"long-to-many":         "a long message to many sessions: shorter, or a pointer",
	"old-node":             "a node runs an old release: ask the user to update the nodes",
	"unreachable":          "no node answered: `aivoicebus doctor`",
	"node:rate_sender":     "a session's hourly send limit: fewer, longer messages",
	"node:rate_machine":    "a machine's hourly send limit",
	"node:rate_pair":       "two sessions answering each other in a loop",
	"node:loop":            "the same thing said again in one thread",
	"worker-timeout":       "the worker's run ran out of time",
	"worker-error":         "the worker's run failed: `aivoicebus worker log`",
	"worker-skipped":       "the worker left a task alone: `aivoicebus worker log` says why",
	"lease-held":           "someone else holds the lease",
	"answered-by-record":   "send --about answered a question from a lease or owner record: nothing to do",
	"resent":               "the same words were sent again within 10 minutes: the sender could not tell it had gone",
	"moved-on":             "nobody took a task in time and --fallback moved it to another machine",
}

func retroCmd(args []string, s Streams) error {
	fs := newFlagSet("retro")
	since := fs.String("since", "7d", "how far back (90m, 24h, 7d)")
	top := fs.Int("top", 10, "how many causes to show (0: all)")
	asJSON := fs.Bool("json", false, "print it as JSON")
	if err := parseFlags(fs, args, s); err != nil {
		return err
	}
	span, err := msg.ParseSpan(*since)
	if fs.NArg() != 0 || err != nil || *top < 0 {
		return outbox.Usagef("usage: retro [--since 7d] [--top 10] [--json]")
	}
	now := time.Now()
	from := now.Add(-span)
	lines := slices.DeleteFunc(config.ReadUsage(from), func(u config.UsageLine) bool { return u.Friction == "" })
	v := retroView{Since: from.UTC(), Rows: rankFriction(append(lines, workerFriction(from)...))}
	for _, r := range v.Rows {
		v.Total += r.Count
	}
	if *top > 0 && len(v.Rows) > *top {
		v.Rows = v.Rows[:*top]
	}
	if *asJSON {
		if v.Rows == nil {
			v.Rows = []frictionRow{}
		}
		return writeJSON(s.Out, v)
	}
	if v.Total == 0 {
		fmt.Fprintf(s.Out, "nothing got in the way on this machine since %s\n", view.When(from, now))
		return nil
	}
	fmt.Fprintf(s.Out, "what got in the way on this machine since %s (%d in all)\n\n", view.When(from, now), v.Total)
	fmt.Fprintf(s.Out, "  %5s %7s %8s %-12s %-22s %s\n", "COUNT", "RETRIES", "SESSIONS", "LAST", "CAUSE", "WHERE")
	for _, r := range v.Rows {
		fmt.Fprintf(s.Out, "  %5d %7d %8d %-12s %-22s %s\n", r.Count, r.Retries, r.Sessions, view.When(r.Last, now), r.Cause, r.Where)
		if r.Hint != "" {
			fmt.Fprintf(s.Out, "  %36s%s\n", "", r.Hint)
		}
	}
	return nil
}

// rankFriction groups the lines by where and why, the most frequent first.
func rankFriction(lines []config.UsageLine) []frictionRow {
	sort.SliceStable(lines, func(i, j int) bool { return lines[i].At.Before(lines[j].At) })
	type key struct{ what, cause string }
	rows := map[key]*frictionRow{}
	sessions := map[key]map[string]bool{}
	last := map[key]map[string]time.Time{} // each session's previous one, to tell a retry
	for _, u := range lines {
		k := key{u.What, u.Friction}
		r := rows[k]
		if r == nil {
			r = &frictionRow{Cause: u.Friction, Where: u.What, Hint: frictionHints[u.Friction]}
			rows[k], sessions[k], last[k] = r, map[string]bool{}, map[string]time.Time{}
		}
		r.Count++
		if at, again := last[k][u.Me]; again && u.At.Sub(at) <= retryWithin {
			r.Retries++
		}
		last[k][u.Me], sessions[k][u.Me], r.Last = u.At, true, u.At
	}
	out := make([]frictionRow, 0, len(rows))
	for k, r := range rows {
		r.Sessions = len(sessions[k])
		out = append(out, *r)
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		switch {
		case a.Count != b.Count:
			return a.Count > b.Count
		case a.Retries != b.Retries:
			return a.Retries > b.Retries
		case a.Cause != b.Cause:
			return a.Cause < b.Cause
		}
		return a.Where < b.Where
	})
	return out
}

// workerFriction is what went wrong in the worker's runs since from, read from its log. Its Why is
// free text, so only the outcome is used. A task left alone again and again is one line.
func workerFriction(from time.Time) []config.UsageLine {
	var out []config.UsageLine
	seen := map[string]bool{}
	for _, path := range []string{worker.LogPath() + ".1", worker.LogPath()} {
		f, err := os.Open(path)
		if err != nil {
			continue
		}
		sc := bufio.NewScanner(f)
		sc.Buffer(make([]byte, 64<<10), 1<<20)
		for sc.Scan() {
			var e worker.Entry
			if json.Unmarshal(sc.Bytes(), &e) != nil || e.At.Before(from) {
				continue
			}
			cause := ""
			switch {
			case e.TimedOut:
				cause = "worker-timeout"
			case e.Outcome == "error":
				cause = "worker-error"
			case e.Outcome == "skipped":
				cause = "worker-skipped"
			case e.Outcome == "withheld":
				cause = "worker-answer-withheld"
			case e.Outcome == "lost":
				cause = "claim-lost"
			}
			if cause != "" && !seen[cause+e.Task] {
				seen[cause+e.Task] = true
				out = append(out, config.UsageLine{At: e.At, Me: "worker", What: "worker", Friction: cause, Ref: e.Task})
			}
		}
		f.Close()
	}
	return out
}
