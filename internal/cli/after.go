package cli

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"os/signal"
	"regexp"
	"slices"
	"sync"
	"syscall"
	"time"

	"github.com/baditaflorin/aivoicebus/internal/outbox"
	"github.com/baditaflorin/aivoicebus/internal/sound"
	"github.com/baditaflorin/aivoicebus/internal/view"
)

// `aivoicebus after` is for a job the person starts and then looks away from (a build, a test run, a pull
// request's checks, 10 to 40 minutes of it): it runs the job, or waits for the checks, and when it ends taps
// the trackpad, one pattern for good news (`passed`) and another for bad (`failed`), so the person is told
// by feel, from across the desk, with the Mac muted. It is no scheduler and no shell: the command is run as
// typed, and the tap goes through the same path as every other one (sound.Play: the master switch, quiet
// hours, a Focus, the output, the level), so it is silent wherever the rest is, and just a wrapper where
// sounds are off.
//
// `passed` and `failed` are events of their own, not `done` and `stuck`: those mean what another session said,
// they are felt in the sender's voice and a person may have silenced them because agents finish all day, and a
// build that passed is not an agent that is stuck. `after` is also owed to the person alone: nothing here is
// sent to the mesh and no node is asked.

const (
	afterThreshold = 10 * time.Second // below this a person watching does not need a tap
	afterInterval  = 25 * time.Second // between two looks at a pull request's checks
	afterMinPoll   = 10 * time.Second // what --interval may be set to at the least: GitHub's rate limit is shared
	afterTimeout   = 4 * time.Hour    // the longest `--pr` waits
	afterUsage     = "usage: aivoicebus after [--threshold 10s] [--always] [--quiet] -- COMMAND [ARGS...]\n       aivoicebus after --pr [N|URL] [--repo OWNER/NAME] [--interval 25s] [--timeout 4h] [--threshold 10s] [--always] [--quiet]"
)

// Seams for tests: the clock, the wait between looks, the questions asked of the sound package, whether this
// process has a terminal that delivers ^C itself, and what ends a process that was interrupted.
var (
	afterNow  = time.Now
	afterWait = func(d time.Duration, sigc <-chan os.Signal) os.Signal {
		t := time.NewTimer(d)
		defer t.Stop()
		select {
		case <-t.C:
			return nil
		case sig := <-sigc:
			return sig
		}
	}
	afterWhy   = sound.Why
	afterPlay  = sound.Play
	afterTTY   = hasControllingTerminal
	afterRaise = raiseOnSelf
	// afterLate is how long a command that died of a stop signal is given to show that this process was sent it too.
	afterLate = 50 * time.Millisecond
	// afterWaitDelay bounds the copying of streams that are not files (a test): a terminal or a pipe handed on is a file, and there is none.
	afterWaitDelay = 2 * time.Second
)

// launchEnv is the environment this process started with, before ~/.config/aivoicebus/env filled anything in: a
// command run under `after` gets exactly what it would have got typed alone. Every Run takes it afresh, and Run
// may be called from several goroutines at once (a test that overlaps two commands, a program that embeds the
// CLI), so it is only read and written through launchEnvMu.
var (
	launchEnvMu sync.Mutex
	launchEnv   []string
)

func setLaunchEnv(env []string) {
	launchEnvMu.Lock()
	launchEnv = env
	launchEnvMu.Unlock()
}

func commandEnv() []string {
	launchEnvMu.Lock()
	env := launchEnv
	launchEnvMu.Unlock()
	if env != nil {
		return env
	}
	return os.Environ()
}

// prFlag is --pr: on its own it means the current branch's pull request, with a number (`--pr 12`, or `--pr=12`)
// that one. The flag package has no optional value, so it says it is a bool flag and takes the number from the
// next word (afterCmd).
type prFlag struct {
	on  bool
	ref string
}

func (p *prFlag) String() string {
	if p == nil {
		return ""
	}
	return p.ref
}
func (p *prFlag) IsBoolFlag() bool { return true }
func (p *prFlag) Set(v string) error {
	switch v {
	case "true", "":
		p.on = true
	case "false":
		p.on, p.ref = false, ""
	default:
		p.on, p.ref = true, v
	}
	return nil
}

// afterOpts is what both modes share.
type afterOpts struct {
	threshold time.Duration
	always    bool
	quiet     bool
	interval  time.Duration
	timeout   time.Duration
}

// afterCmd is `after -- COMMAND [ARGS...]` and `after --pr [N]`.
func afterCmd(args []string, s Streams) error {
	dash := slices.Index(args, "--")
	before := args // what is for `after`; the command and its own flags follow the `--`
	if dash >= 0 {
		before = args[:dash]
	}
	fs := newFlagSet("after")
	threshold := fs.Duration("threshold", afterThreshold, "a command that ends sooner makes no tap: someone watching it does not need one")
	always := fs.Bool("always", false, "tap whatever the time (and when the command was stopped by a signal sent to this process)")
	quiet := fs.Bool("quiet", false, "print nothing of its own: no line about the tap, no progress")
	var pr prFlag
	fs.Var(&pr, "pr", "wait for the checks of a pull request (a number or its URL; with none, this branch's) instead of running a command")
	repo := fs.String("repo", "", "with --pr: the repository, OWNER/NAME (default: the one the current directory is in)")
	interval := fs.Duration("interval", afterInterval, "with --pr: how often to look at the checks (at least 10s)")
	timeout := fs.Duration("timeout", afterTimeout, "with --pr: the longest to wait; then it taps failed and exits 6")
	fs.Usage = func() { fmt.Fprintf(fs.Output(), "%s\n\nflags:\n", afterUsage); fs.PrintDefaults() }
	if slices.ContainsFunc(before, func(a string) bool { return a == "-h" || a == "-help" || a == "--help" }) {
		return parseFlags(fs, []string{"-h"}, s) // the flags and exit 0, whatever else is given: nothing is run
	}
	var words []string // what is left after the flags: the pull request's number, which may come before more flags
	for rest := before; ; {
		if err := parseFlags(fs, rest, s); err != nil {
			return err
		}
		if fs.NArg() == 0 {
			break
		}
		words = append(words, fs.Arg(0))
		rest = fs.Args()[1:]
	}
	set := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { set[f.Name] = true })
	o := afterOpts{threshold: *threshold, always: *always, quiet: *quiet, interval: *interval, timeout: *timeout}
	if o.threshold < 0 {
		return outbox.Usagef("after --threshold: %s is below zero", o.threshold)
	}
	if !pr.on {
		for _, f := range []string{"repo", "interval", "timeout"} {
			if set[f] {
				return outbox.Usagef("after --%s goes with --pr", f)
			}
		}
		if dash < 0 || dash == len(args)-1 || len(words) > 0 {
			return outbox.Usagef("after: the command to run follows a `--`, as in `aivoicebus after -- make test` (or `aivoicebus after --pr 12`)")
		}
		return afterCommand(args[dash+1:], o, s)
	}
	if dash >= 0 {
		return outbox.Usagef("after --pr waits for checks and runs no command: leave out the `--`")
	}
	if pr.ref != "" {
		words = append([]string{pr.ref}, words...)
	}
	if len(words) > 1 {
		return outbox.Usagef("after --pr takes one pull request: a number or its URL")
	}
	ref, label := "", "this branch's PR"
	if len(words) == 1 {
		var err error
		if ref, label, err = parsePRRef(words[0], *repo); err != nil {
			return err
		}
	}
	if *repo != "" && !reRepo.MatchString(*repo) {
		return outbox.Usagef("after --repo %q: use OWNER/NAME", *repo)
	}
	if o.interval < afterMinPoll {
		return outbox.Usagef("after --interval %s: not under %s (GitHub's rate limit is shared by everything this account does)", o.interval, afterMinPoll)
	}
	if o.timeout < o.interval {
		return outbox.Usagef("after --timeout %s: it must be at least one --interval (%s)", o.timeout, o.interval)
	}
	if *repo != "" {
		label += " in " + *repo
	}
	return afterChecks(o, ref, *repo, label, s)
}

var (
	reRepo  = regexp.MustCompile(`^[A-Za-z0-9._-]+/[A-Za-z0-9._-]+$`)
	rePRNum = regexp.MustCompile(`^#?([0-9]{1,9})$`)
	rePRURL = regexp.MustCompile(`^https://github\.com/([A-Za-z0-9._-]+/[A-Za-z0-9._-]+)/pull/([0-9]{1,9})/?$`)
)

// parsePRRef is what `gh pr checks` is given: a number, or a pull request's URL (which names its repository
// itself). Nothing else, so a word that looks like a flag never reaches gh.
func parsePRRef(word, repo string) (ref, label string, err error) {
	if m := rePRNum.FindStringSubmatch(word); m != nil {
		return m[1], "PR " + m[1], nil
	}
	if m := rePRURL.FindStringSubmatch(word); m != nil {
		if repo != "" {
			return "", "", outbox.Usagef("after --repo with a pull request's URL: the URL names its repository already")
		}
		return "https://github.com/" + m[1] + "/pull/" + m[2], "PR " + m[2] + " in " + m[1], nil
	}
	return "", "", outbox.Usagef("after --pr %q: a pull request's number (12) or its URL (https://github.com/OWNER/NAME/pull/12)", view.OneLine(word, 60))
}

// ---- running a command ----

// afterCommand runs argv as typed and taps when it ends: the exit code is its own (128 plus the signal that
// killed it; 127 and 126, the shell's, when it did not start), its streams are this process's own, and the
// signals this process is sent are passed on to it.
func afterCommand(argv []string, o afterOpts, s Streams) error {
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = s.In, s.Out, s.Err
	cmd.Env = commandEnv()
	cmd.WaitDelay = afterWaitDelay
	sigc := make(chan os.Signal, 8)
	signal.Notify(sigc, afterSignals...)
	defer signal.Stop(sigc)
	started := afterNow()
	if err := cmd.Start(); err != nil {
		code := 126 // the shell's codes: found but not runnable, and not found
		if errors.Is(err, exec.ErrNotFound) || errors.Is(err, fs.ErrNotExist) {
			code = 127
		}
		reason := view.OneLine(err.Error(), 160)
		line := o.conclude(afterEnd{head: "could not start " + view.OneLine(argv[0], 60) + " (" + reason + ")", ev: sound.Failed, nothingRan: true}, 0)
		o.say(s.Err, line)
		return exitError{code}
	}
	tty := afterTTY()
	var stop os.Signal // the first stop signal this process was sent
	pass := func(sig os.Signal) {
		if stopSignal(sig) && stop == nil {
			stop = sig
		}
		if tty && (sig == syscall.SIGINT || sig == syscall.SIGQUIT) {
			return // the terminal has handed ^C and ^\ to the command itself: a second one would be a harder stop than was asked for
		}
		_ = cmd.Process.Signal(sig)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	var werr error
	for waiting := true; waiting; {
		select {
		case sig := <-sigc:
			pass(sig)
		case werr = <-done:
			waiting = false
		}
	}
	if errors.Is(werr, exec.ErrWaitDelay) && cmd.ProcessState != nil { // it ended, but something it started still holds a stream open: how it ended is what counts
		werr = nil
		if !cmd.ProcessState.Success() {
			werr = &exec.ExitError{ProcessState: cmd.ProcessState}
		}
	}
	code, sig := afterStatus(werr)
	for drained := false; !drained; { // a signal that came with the end of the command
		select {
		case sg := <-sigc:
			pass(sg)
		default:
			drained = true
		}
	}
	if stop == nil && sig != 0 && stopSignal(sig) { // it died of a stop signal: was this process sent it too?
		select {
		case sg := <-sigc:
			pass(sg)
		case <-time.After(afterLate):
		}
	}
	elapsed := afterNow().Sub(started)
	end := afterEnd{head: fmt.Sprintf("exit %d after %s", code, afterDur(elapsed)), ev: sound.Passed, stopped: stop != nil, stopText: signalText(stop)}
	if sig != 0 {
		end.head = fmt.Sprintf("killed by signal %d (%s) after %s", int(sig), sig, afterDur(elapsed))
	}
	if code != 0 {
		end.ev = sound.Failed
	}
	o.say(s.Err, o.conclude(end, elapsed))
	if sig == syscall.SIGINT {
		afterRaise(sig) // a shell that ran this in a loop ends the loop on ^C only when its child died of the signal
	}
	if code == 0 {
		return nil
	}
	return exitError{code}
}

// afterStatus is how the command ended: its exit code, and the signal that killed it (0 when none): 128 plus
// the signal is the shell's code for it.
func afterStatus(err error) (code int, sig syscall.Signal) {
	var ee *exec.ExitError
	switch {
	case err == nil:
		return 0, 0
	case errors.As(err, &ee):
		if ws, ok := ee.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
			return 128 + int(ws.Signal()), ws.Signal()
		}
		return ee.ExitCode(), 0
	}
	return exitFailure, 0 // the streams could not be copied, or similar: not the command's fault, but not a success either
}

// stopSignal says whether sig asks the command to end (it is not one of the signals passed on for the command's own use).
func stopSignal(sig os.Signal) bool {
	switch sig {
	case syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP, syscall.SIGQUIT:
		return true
	}
	return false
}

func signalText(sig os.Signal) string {
	if sig == nil {
		return ""
	}
	return sig.String()
}

// ---- the tap and the line about it ----

// afterEnd is how a job ended, as `conclude` needs it.
type afterEnd struct {
	head       string      // what happened, "exit 3 after 12s": the start of the line
	ev         sound.Event // Passed or Failed
	nothingRan bool        // the command never started, so there is no time to judge it by: the threshold does not apply
	stopped    bool        // a signal that stops it was sent to this process: the person is there, they did it
	stopText   string
}

// conclude taps for e when that is right and returns the line that says so, or why not. It is the one place that
// decides: a quick command, or one stopped by a signal sent to this process, makes no tap (--always overrides
// both), and the sound package has the last word (the master switch, quiet hours, a Focus, an event set to off).
func (o afterOpts) conclude(e afterEnd, elapsed time.Duration) string {
	why := ""
	switch {
	case o.always || e.nothingRan:
	case e.stopped:
		why = "it was stopped by a signal sent to this process (" + e.stopText + ") (--always taps anyway)"
	case elapsed < o.threshold:
		why = "it took under " + afterDur(o.threshold) + " (--always taps anyway)"
	}
	if why == "" {
		if why = afterWhy(e.ev, sound.Options{}); why == "" {
			afterPlay(e.ev, sound.Options{})
			return e.head + ": tapped " + string(e.ev)
		}
	}
	return e.head + ": no tap, " + view.OneLine(why, 200)
}

// say prints the one line `after` owes (nothing under --quiet).
func (o afterOpts) say(w io.Writer, line string) {
	if !o.quiet {
		fmt.Fprintln(w, "aivoicebus after: "+line)
	}
}

// afterDur is d as a person reads a wait: 2.3s, 12s, 12m4s, 1h2m3s.
func afterDur(d time.Duration) string {
	d = max(d, 0)
	if d < 10*time.Second {
		return fmt.Sprintf("%.1fs", d.Seconds())
	}
	return d.Round(time.Second).String()
}
