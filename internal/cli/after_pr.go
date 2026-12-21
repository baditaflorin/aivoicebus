package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"regexp"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/baditaflorin/aivoicebus/internal/secrets"
	"github.com/baditaflorin/aivoicebus/internal/sound"
	"github.com/baditaflorin/aivoicebus/internal/term"
	"github.com/baditaflorin/aivoicebus/internal/view"
)

// `after --pr` waits for a pull request's checks with the person's own `gh`, already logged in: this program
// reads no token, stores none and prints none (what gh says is passed through scrubGH first), and costs nothing
// but the GitHub API calls the person's account is allowed. It looks every 25 seconds, slower after an error and
// slower still after a rate limit, and never more often than every 10.

const (
	afterNoChecksFor = 3 * time.Minute  // checks are reported a little after a push: none for this long means none are coming
	afterStuckAfter  = 30 * time.Minute // unfinished checks, none reported as running and nothing changed for this long: say so
	afterMaxBackoff  = 5 * time.Minute
	afterGHTimeout   = 60 * time.Second // one call to gh
	afterGHOutput    = 1 << 20          // what is kept of one call's output
)

// ghCheck is what `gh pr checks --json name,state,bucket` says of one check.
type ghCheck struct {
	Name   string `json:"name"`
	State  string `json:"state"`
	Bucket string `json:"bucket"` // pass, fail, pending, skipping or cancel
}

// prState is the checks of one look, counted.
type prState struct {
	total, passed, skipped, failed, cancelled, pending, running int
	bad                                                         []string // names of the failed and cancelled, in order
	print                                                       string   // what the look found, for noticing a change
}

func summarise(checks []ghCheck) prState {
	var st prState
	var prints []string
	for _, c := range checks {
		st.total++
		b := bucketOf(c)
		switch b {
		case "pass":
			st.passed++
		case "skipping":
			st.skipped++
		case "fail":
			st.failed++
			st.bad = append(st.bad, c.Name)
		case "cancel":
			st.cancelled++
			st.bad = append(st.bad, c.Name)
		default:
			st.pending++
			if strings.EqualFold(c.State, "IN_PROGRESS") {
				st.running++
			}
		}
		prints = append(prints, c.Name+"|"+strings.ToUpper(c.State)+"|"+b)
	}
	sort.Strings(prints)
	st.print = strings.Join(prints, "\n")
	return st
}

// bucketOf is the check's bucket as gh names it, or, from an older gh that does not say, as its state implies.
func bucketOf(c ghCheck) string {
	switch b := strings.ToLower(c.Bucket); b {
	case "pass", "fail", "pending", "skipping", "cancel":
		return b
	}
	switch strings.ToUpper(c.State) {
	case "SUCCESS", "NEUTRAL":
		return "pass"
	case "SKIPPED":
		return "skipping"
	case "FAILURE", "ERROR", "TIMED_OUT", "ACTION_REQUIRED", "STARTUP_FAILURE", "STALE":
		return "fail"
	case "CANCELLED":
		return "cancel"
	}
	return "pending" // a state this does not know has not ended
}

func (p prState) done() bool     { return p.total > 0 && p.pending == 0 }
func (p prState) finished() int  { return p.total - p.pending }
func (p prState) badCount() int  { return p.failed + p.cancelled }
func (p prState) plural() string { return plural(p.total, "check") }

func plural(n int, word string) string {
	if n == 1 {
		return fmt.Sprintf("1 %s", word)
	}
	return fmt.Sprintf("%d %ss", n, word)
}

// ghError is why a look at the checks failed, and what to do about it.
type ghError struct {
	msg      string
	fatal    bool // retrying will not help: no gh, not logged in, no such pull request
	notFound bool
	rate     bool // GitHub asked for fewer calls
}

func (e *ghError) Error() string { return e.msg }

var ghTokenShape = regexp.MustCompile(`gh[pousr]_[A-Za-z0-9]{16,}|github_pat_[A-Za-z0-9_]{16,}`)

// scrubGH makes what gh said fit to show: no value of a token variable of this environment, nothing shaped like a
// GitHub token, and nothing at all if the text still looks like a credential to the rest of the program.
func scrubGH(text string) string {
	for _, k := range []string{"GH_TOKEN", "GITHUB_TOKEN", "GH_ENTERPRISE_TOKEN", "GITHUB_ENTERPRISE_TOKEN"} {
		if v := os.Getenv(k); len(v) >= 8 {
			text = strings.ReplaceAll(text, v, "[redacted]")
		}
	}
	text = ghTokenShape.ReplaceAllString(text, "[redacted]")
	if _, ok := secrets.Strong(text); ok {
		return "(what gh said looks like it holds a credential, so it is not shown)"
	}
	return view.OneLine(text, 200)
}

// capWriter keeps the first n bytes written and drops the rest, so a gh that never stops cannot fill memory.
type capWriter struct {
	buf bytes.Buffer
	n   int
}

func (w *capWriter) Write(p []byte) (int, error) {
	if room := w.n - w.buf.Len(); room > 0 {
		w.buf.Write(p[:min(room, len(p))])
	}
	return len(p), nil
}

// ghChecks asks gh for the checks of the pull request, once.
func ghChecks(ref, repo string) ([]ghCheck, *ghError) {
	args := []string{"pr", "checks"}
	if ref != "" {
		args = append(args, ref)
	}
	if repo != "" {
		args = append(args, "--repo", repo)
	}
	args = append(args, "--json", "name,state,bucket")
	ctx, cancel := context.WithTimeout(context.Background(), afterGHTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "gh", args...)
	// gh never stops to ask a question, never draws a spinner or colour, and does not check for its own update
	cmd.Env = append(os.Environ(), "GH_PROMPT_DISABLED=1", "NO_COLOR=1", "GH_NO_UPDATE_NOTIFIER=1", "GH_SPINNER_DISABLED=1")
	out, errOut := &capWriter{n: afterGHOutput}, &capWriter{n: afterGHOutput}
	cmd.Stdout, cmd.Stderr = out, errOut
	err := cmd.Run()
	// gh exits 1 for a check that failed and 8 for one still pending, with the list printed all the same: the list
	// is the answer, the code is not
	if body := bytes.TrimSpace(out.buf.Bytes()); bytes.HasPrefix(body, []byte("[")) {
		var checks []ghCheck
		if jerr := json.Unmarshal(body, &checks); jerr != nil {
			return nil, &ghError{msg: "gh answered with something that is not the list of checks"}
		}
		return checks, nil
	}
	say := strings.ToLower(errOut.buf.String())
	switch {
	case strings.Contains(say, "no checks reported"):
		return nil, nil
	case ctx.Err() != nil:
		return nil, &ghError{msg: "gh did not answer within " + afterGHTimeout.String()}
	case strings.Contains(say, "gh auth login"), strings.Contains(say, "not logged in"), strings.Contains(say, "http 401"), strings.Contains(say, "bad credentials"):
		return nil, &ghError{msg: "gh is not logged in, or its token is no longer valid: run `gh auth login`", fatal: true}
	case strings.Contains(say, "no pull requests found"), strings.Contains(say, "no pull request found"), strings.Contains(say, "could not resolve to a pullrequest"), strings.Contains(say, "could not find pull request"):
		return nil, &ghError{msg: "there is no such pull request (for this branch, in this repository)", fatal: true, notFound: true}
	case strings.Contains(say, "unknown json field"):
		return nil, &ghError{msg: "this gh is too old to say which checks passed (`gh pr checks --json bucket`): update it with `brew upgrade gh`", fatal: true}
	}
	msg := scrubGH(errOut.buf.String())
	if msg == "" && err != nil {
		msg = scrubGH(err.Error())
	}
	return nil, &ghError{msg: msg, rate: strings.Contains(say, "rate limit") || strings.Contains(say, "http 429")}
}

// afterDelay is how long to wait before the next look: the interval, doubled for each error in a row up to five
// minutes, and no less than two after GitHub asked for fewer calls.
func afterDelay(interval time.Duration, errs int, rate bool) time.Duration {
	d := interval
	for i := 0; i < errs && d < afterMaxBackoff; i++ {
		d *= 2
	}
	d = min(d, afterMaxBackoff)
	if rate {
		d = max(d, 2*time.Minute)
	}
	return d
}

// afterLine draws the one line of progress, on a terminal only, and takes it away before anything else is printed.
type afterLine struct {
	w     io.Writer
	tty   bool
	quiet bool
	shown bool
}

func (l *afterLine) show(text string) {
	if !l.tty || l.quiet {
		return
	}
	if r := []rune(text); len(r) > 100 { // a line that wraps cannot be drawn over
		text = string(r[:99]) + "…"
	}
	fmt.Fprintf(l.w, "\r\x1b[2K%s", text)
	l.shown = true
}

func (l *afterLine) clear() {
	if l.shown {
		fmt.Fprint(l.w, "\r\x1b[2K")
		l.shown = false
	}
}

// say prints a line of its own, above the progress line.
func (l *afterLine) say(text string) {
	if l.quiet {
		return
	}
	l.clear()
	fmt.Fprintln(l.w, "aivoicebus after: "+text)
}

// afterChecks waits for the checks of one pull request, then taps.
func afterChecks(o afterOpts, ref, repo, label string, s Streams) error {
	if _, err := exec.LookPath("gh"); err != nil {
		return errors.New("after --pr: `gh`, the GitHub CLI, is not on PATH: install it and run `gh auth login` (it is all this uses to read the checks; no token is read or kept here)")
	}
	sigc := make(chan os.Signal, 4)
	signal.Notify(sigc, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer signal.Stop(sigc)
	line := &afterLine{w: s.Err, tty: term.IsTerminal(s.Err), quiet: o.quiet}
	defer line.clear()

	var (
		start     = afterNow()
		errs      int  // looks that failed in a row
		answered  bool // some look worked
		last      prState
		changedAt = start // when the checks last changed, or one was last running
		notedAt   time.Time
		errNoted  bool
	)
	finish := func(head string, ev sound.Event, code int) error {
		elapsed := afterNow().Sub(start)
		line.say(o.conclude(afterEnd{head: head + " after " + afterDur(elapsed), ev: ev}, elapsed))
		if code == 0 {
			return nil
		}
		return exitError{code}
	}
	for {
		checks, gerr := ghChecks(ref, repo)
		now := afterNow()
		elapsed := now.Sub(start)
		wait := o.interval
		switch {
		case gerr != nil && gerr.fatal:
			if answered { // the person has left, and it ended, and not well: tell them (the first look failing is told on the screen they are at)
				o.conclude(afterEnd{head: "gh failed", ev: sound.Failed}, elapsed)
			}
			fmt.Fprintf(s.Err, "aivoicebus after: %s: %s\n", label, gerr.msg)
			if gerr.notFound {
				return exitError{exitNotFound}
			}
			return exitError{exitFailure}
		case gerr != nil:
			errs++
			wait = afterDelay(o.interval, errs, gerr.rate)
			if !errNoted || line.tty { // once in a log, always on the line
				line.say(fmt.Sprintf("could not read the checks of %s (%s): trying again in %s", label, gerr.msg, afterDur(wait)))
				errNoted = true
			}
		default:
			if errs > 0 && errNoted && !line.tty {
				line.say("reading the checks works again")
			}
			errs, errNoted, answered = 0, false, true
			st := summarise(checks)
			if st.print != last.print || st.running > 0 {
				changedAt = now
			}
			last = st
			switch {
			case st.total == 0 && elapsed >= afterNoChecksFor:
				return finish(label+": no checks reported", sound.Failed, exitNotFound)
			case st.done() && st.badCount() == 0:
				return finish(fmt.Sprintf("%s: all %s passed", label, st.plural()), sound.Passed, 0)
			case st.done():
				return finish(fmt.Sprintf("%s: %d of %s failed (%s)", label, st.badCount(), st.plural(), names(st.bad)), sound.Failed, exitFailure)
			case st.total == 0:
				line.show(fmt.Sprintf("aivoicebus after: %s: no checks reported yet · %s", label, afterDur(elapsed)))
			default:
				line.show(fmt.Sprintf("aivoicebus after: %s: %d of %s finished%s, %d pending · %s", label, st.finished(), st.plural(), failedSoFar(st), st.pending, afterDur(elapsed)))
			}
			if now.Sub(changedAt) >= afterStuckAfter && now.Sub(notedAt) >= afterStuckAfter {
				notedAt = now
				line.say(fmt.Sprintf("%s have been pending for %s with none reported as running: a stuck CI queue leaves them pending forever (this repository's Woodpecker can); --timeout sets how long to wait (now %s)", plural(st.pending, "check"), afterDur(now.Sub(changedAt)), afterDur(o.timeout)))
			}
		}
		if remaining := o.timeout - elapsed; remaining <= 0 {
			return finish(timeoutHead(label, last, answered, errs), sound.Failed, exitTimeout)
		} else if wait > remaining {
			wait = remaining
		}
		if sig := afterWait(wait, sigc); sig != nil {
			line.clear()
			if !o.quiet {
				fmt.Fprintf(s.Err, "aivoicebus after: stopped while waiting for %s after %s: no tap, you stopped it\n", label, afterDur(afterNow().Sub(start)))
			}
			if sig == syscall.SIGINT {
				afterRaise(syscall.SIGINT)
			}
			return exitError{signalCode(sig)}
		}
	}
}

func timeoutHead(label string, st prState, answered bool, errs int) string {
	switch {
	case !answered:
		return label + ": timed out, the checks could not be read at all"
	case errs > 0:
		return fmt.Sprintf("%s: timed out, and the last look failed (%d of %s had finished)", label, st.finished(), st.plural())
	}
	return fmt.Sprintf("%s: timed out, %d of %s still pending", label, st.pending, st.plural())
}

func failedSoFar(st prState) string {
	if n := st.badCount(); n > 0 {
		return fmt.Sprintf(" (%d failed)", n)
	}
	return ""
}

// names lists up to three check names, as one line.
func names(ns []string) string {
	var out []string
	for i, n := range ns {
		if i == 3 {
			out = append(out, fmt.Sprintf("and %d more", len(ns)-3))
			break
		}
		out = append(out, view.OneLine(n, 40))
	}
	return strings.Join(out, ", ")
}
