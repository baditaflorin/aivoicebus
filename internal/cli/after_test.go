//go:build unix

package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/baditaflorin/aivoicebus/internal/sound"
)

// afterRig puts `after` on a pretend clock, with taps recorded instead of made. wait advances the clock by what
// was waited, so a wait of hours takes no time.
type afterRig struct {
	taps   []sound.Event
	why    map[sound.Event]string // what the sound package says stops a tap; "" taps
	raised []syscall.Signal
	base   time.Time
	now    time.Time
	script []time.Duration // the times a command run reads the clock at, after base: the start, then the end
	waits  []time.Duration
	stopAt int // wait number (from 1) at which a signal arrives, 0 for never
	stop   os.Signal
	tty    bool
}

func newAfterRig(t *testing.T) *afterRig {
	t.Helper()
	freshHome(t)
	t.Setenv("AIVOICEBUS_SOUND", "")
	t.Setenv("AIVOICEBUS_AGENT", "")
	r := &afterRig{why: map[sound.Event]string{}, base: time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)}
	r.now = r.base
	oNow, oWait, oWhy, oPlay, oTTY, oRaise, oLate := afterNow, afterWait, afterWhy, afterPlay, afterTTY, afterRaise, afterLate
	afterNow = func() time.Time {
		if len(r.script) > 0 {
			v := r.script[0]
			if len(r.script) > 1 {
				r.script = r.script[1:]
			}
			return r.base.Add(v)
		}
		return r.now
	}
	afterWait = func(d time.Duration, _ <-chan os.Signal) os.Signal {
		r.waits = append(r.waits, d)
		r.now = r.now.Add(d)
		if r.stopAt > 0 && len(r.waits) == r.stopAt {
			return r.stop
		}
		return nil
	}
	afterWhy = func(e sound.Event, _ sound.Options) string { return r.why[e] }
	afterPlay = func(e sound.Event, _ sound.Options) { r.taps = append(r.taps, e) }
	afterTTY = func() bool { return r.tty }
	afterRaise = func(sig syscall.Signal) { r.raised = append(r.raised, sig) }
	afterLate = 5 * time.Millisecond
	t.Cleanup(func() {
		afterNow, afterWait, afterWhy, afterPlay, afterTTY, afterRaise, afterLate = oNow, oWait, oWhy, oPlay, oTTY, oRaise, oLate
		setLaunchEnv(nil)
	})
	return r
}

// lasting makes a command run be taken to have taken d.
func (r *afterRig) lasting(d time.Duration) { r.script = []time.Duration{0, d} }

// syncBuf is a stream a command writes to while the test reads it.
type syncBuf struct {
	mu sync.Mutex
	b  strings.Builder
}

func (s *syncBuf) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}
func (s *syncBuf) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// ---- running a command ----

func TestAfterRunsTheCommandAsTypedAndKeepsEveryStream(t *testing.T) {
	r := newAfterRig(t)
	r.lasting(3 * time.Second)
	// stdin reaches it, its stdout and stderr come back apart, and its exit code is ours
	code, out, e := run(t, "typed in\n", "after", "--", "sh", "-c", "cat; echo to-out; echo to-err >&2; exit 3")
	if code != 3 || out != "typed in\nto-out\n" || !strings.HasPrefix(e, "to-err\n") {
		t.Fatalf("code=%d out=%q err=%q", code, out, e)
	}
	// no shell between: each word arrives whole, whatever it looks like, and a `--` or `-h` after the first is the command's
	r.lasting(3 * time.Second)
	code, out, _ = run(t, "", "after", "--", "sh", "-c", `for a in "$@"; do printf '[%s]' "$a"; done`, "sh", "a b", "*", "$HOME", ";", "--", "-h", "`id`")
	if code != 0 || out != "[a b][*][$HOME][;][--][-h][`id`]" {
		t.Fatalf("code=%d out=%q", code, out)
	}
}

// A command that leaves something running behind it (a daemon it started) that still holds its output open is not a failure.
func TestAfterTakesTheCommandsOwnExitCodeWhateverItLeftBehind(t *testing.T) {
	r := newAfterRig(t)
	oldDelay := afterWaitDelay
	afterWaitDelay = 100 * time.Millisecond
	t.Cleanup(func() { afterWaitDelay = oldDelay })
	r.lasting(30 * time.Second)
	code, _, e := run(t, "", "after", "--", "sh", "-c", "sleep 2 & exit 0")
	if code != 0 || fmt.Sprint(r.taps) != "[passed]" {
		t.Fatalf("code=%d err=%q taps=%v", code, e, r.taps)
	}
	r.taps = nil
	r.lasting(30 * time.Second)
	if code, _, e = run(t, "", "after", "--", "sh", "-c", "sleep 2 & exit 5"); code != 5 || fmt.Sprint(r.taps) != "[failed]" {
		t.Fatalf("code=%d err=%q taps=%v", code, e, r.taps)
	}
}

func TestAfterTapsPassedOnSuccessAndFailedOtherwiseWhenItTookLongEnough(t *testing.T) {
	r := newAfterRig(t)
	r.lasting(15 * time.Second)
	code, _, e := run(t, "", "after", "--", "sh", "-c", "exit 0")
	if code != 0 || e != "aivoicebus after: exit 0 after 15s: tapped passed\n" || fmt.Sprint(r.taps) != "[passed]" {
		t.Fatalf("a good run: code=%d err=%q taps=%v", code, e, r.taps)
	}
	r.taps = nil
	r.lasting(12*time.Minute + 4*time.Second)
	code, _, e = run(t, "", "after", "--", "sh", "-c", "exit 3")
	if code != 3 || e != "aivoicebus after: exit 3 after 12m4s: tapped failed\n" || fmt.Sprint(r.taps) != "[failed]" {
		t.Fatalf("a bad run: code=%d err=%q taps=%v", code, e, r.taps)
	}
}

func TestAfterMakesNoTapForACommandUnderTheThreshold(t *testing.T) {
	r := newAfterRig(t)
	r.lasting(9 * time.Second)
	code, _, e := run(t, "", "after", "--", "sh", "-c", "exit 0")
	if code != 0 || len(r.taps) != 0 || e != "aivoicebus after: exit 0 after 9.0s: no tap, it took under 10s (--always taps anyway)\n" {
		t.Fatalf("code=%d err=%q taps=%v", code, e, r.taps)
	}
	// the same 9 seconds, with the threshold lowered, or --always, or a threshold of nothing
	for _, flags := range [][]string{{"--threshold", "5s"}, {"--always"}, {"--threshold", "0"}} {
		r.taps = nil
		r.lasting(9 * time.Second)
		args := append(append([]string{"after"}, flags...), "--", "sh", "-c", "exit 1")
		if code, _, e := run(t, "", args...); code != 1 || fmt.Sprint(r.taps) != "[failed]" {
			t.Fatalf("%v: code=%d err=%q taps=%v", flags, code, e, r.taps)
		}
	}
	// and exactly at the threshold it taps
	r.taps = nil
	r.lasting(10 * time.Second)
	if run(t, "", "after", "--", "sh", "-c", "exit 0"); fmt.Sprint(r.taps) != "[passed]" {
		t.Fatalf("at the threshold: %v", r.taps)
	}
}

func TestAfterSaysWhyNotWhenTheSoundPackageKeepsStill(t *testing.T) {
	r := newAfterRig(t)
	r.why[sound.Passed] = "quiet hours are on (aivoicebus quiet)"
	r.lasting(time.Minute)
	code, _, e := run(t, "", "after", "--", "sh", "-c", "exit 0")
	if code != 0 || len(r.taps) != 0 || e != "aivoicebus after: exit 0 after 1m0s: no tap, quiet hours are on (aivoicebus quiet)\n" {
		t.Fatalf("code=%d err=%q taps=%v", code, e, r.taps)
	}
	// --always does not reach past what silences every other tap
	r.lasting(time.Minute)
	if _, _, e := run(t, "", "after", "--always", "--", "sh", "-c", "exit 0"); len(r.taps) != 0 || !strings.Contains(e, "quiet hours") {
		t.Fatalf("err=%q taps=%v", e, r.taps)
	}
}

func TestAfterIsJustTheCommandWhereSoundsAreOff(t *testing.T) {
	newAfterRig(t)
	afterWhy, afterPlay = sound.Why, sound.Play // the real ones: a fresh home has sounds off
	code, out, e := run(t, "", "after", "--always", "--", "sh", "-c", "echo ran; exit 2")
	if code != 2 || out != "ran\n" || !strings.Contains(e, "exit 2") || !strings.Contains(e, "no tap, sounds are off (aivoicebus sound on)") {
		t.Fatalf("code=%d out=%q err=%q", code, out, e)
	}
}

func TestAfterQuietPrintsNothingOfItsOwn(t *testing.T) {
	r := newAfterRig(t)
	r.lasting(time.Minute)
	code, out, e := run(t, "", "after", "--quiet", "--", "sh", "-c", "echo mine; exit 4")
	if code != 4 || out != "mine\n" || e != "" || fmt.Sprint(r.taps) != "[failed]" {
		t.Fatalf("it still taps: code=%d out=%q err=%q taps=%v", code, out, e, r.taps)
	}
}

func TestAfterTapsWhenTheCommandIsKilledByASignal(t *testing.T) {
	r := newAfterRig(t)
	for _, tc := range []struct {
		sig  string
		code int
		text string
	}{{"KILL", 137, "killed by signal 9 (killed)"}, {"TERM", 143, "killed by signal 15 (terminated)"}} {
		r.taps = nil
		r.lasting(20 * time.Second)
		code, _, e := run(t, "", "after", "--", "sh", "-c", "kill -"+tc.sig+" $$")
		if code != tc.code || fmt.Sprint(r.taps) != "[failed]" || e != "aivoicebus after: "+tc.text+" after 20s: tapped failed\n" {
			t.Errorf("%s: code=%d err=%q taps=%v", tc.sig, code, e, r.taps)
		}
		if len(r.raised) != 0 {
			t.Errorf("%s: only a command that died of ^C ends this process the same way: %v", tc.sig, r.raised)
		}
	}
}

func TestAfterTapsFailedForACommandThatDoesNotStartAtOnce(t *testing.T) {
	r := newAfterRig(t)
	r.script = []time.Duration{0, 0} // it took no time: the threshold does not apply to what never ran
	code, _, e := run(t, "", "after", "--", "no-such-command-for-after-test")
	if code != 127 || fmt.Sprint(r.taps) != "[failed]" || !strings.HasPrefix(e, "aivoicebus after: could not start no-such-command-for-after-test (") || !strings.HasSuffix(e, "): tapped failed\n") {
		t.Fatalf("code=%d err=%q taps=%v", code, e, r.taps)
	}
	r.taps = nil
	notExec := filepath.Join(t.TempDir(), "notexec")
	if err := os.WriteFile(notExec, []byte("#!/bin/sh\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	code, _, e = run(t, "", "after", "--", notExec)
	if code != 126 || fmt.Sprint(r.taps) != "[failed]" || !strings.Contains(e, "permission denied") {
		t.Fatalf("found but not runnable: code=%d err=%q taps=%v", code, e, r.taps)
	}
}

// What a command inherits is what it would have inherited alone: not the settings aivoicebus reads from its own file.
func TestAfterGivesTheCommandTheEnvironmentAsTyped(t *testing.T) {
	r := newAfterRig(t)
	t.Setenv("AIVOICEBUS_HOST", "")
	t.Setenv("KEPT_BY_AFTER", "yes")
	dir := filepath.Join(os.Getenv("HOME"), ".config", "aivoicebus")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "env"), []byte("export AIVOICEBUS_HOST=from-the-file\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	r.lasting(time.Second)
	code, out, _ := run(t, "", "after", "--quiet", "--", "sh", "-c", `echo "[$AIVOICEBUS_HOST][$KEPT_BY_AFTER]"`)
	if code != 0 || out != "[][yes]\n" {
		t.Fatalf("code=%d out=%q", code, out)
	}
	if os.Getenv("AIVOICEBUS_HOST") != "from-the-file" {
		t.Fatalf("the file is still read for aivoicebus itself: %q", os.Getenv("AIVOICEBUS_HOST"))
	}
}

// A signal sent to `after` goes on to the command, and the person who sent it is there: no tap (--always taps).
func TestAfterPassesASignalOnAndMakesNoTapForWhatThePersonStopped(t *testing.T) {
	for _, tc := range []struct {
		name   string
		flags  []string
		script string
		sig    syscall.Signal
		tty    bool
		code   int
		taps   string
		line   string
		raised int
	}{
		{"terminate", nil, `trap 'echo caught; exit 7' TERM; echo ready; while :; do sleep 0.05; done`, syscall.SIGTERM, false, 7, "[]", "exit 7 after 30s: no tap, it was stopped by a signal sent to this process (terminated) (--always taps anyway)", 0},
		{"terminate, but --always", []string{"--always"}, `trap 'exit 7' TERM; echo ready; while :; do sleep 0.05; done`, syscall.SIGTERM, false, 7, "[failed]", "exit 7 after 30s: tapped failed", 0},
		{"interrupt with no terminal", nil, `echo ready; exec sleep 30`, syscall.SIGINT, false, 130, "[]", "killed by signal 2 (interrupt) after 30s: no tap, it was stopped by a signal sent to this process (interrupt) (--always taps anyway)", 1},
		// a terminal hands ^C to the command itself: passing it on too would be a second ^C
		{"interrupt at a terminal", nil, `echo ready; sleep 0.4; echo survived`, syscall.SIGINT, true, 0, "[]", "exit 0 after 30s: no tap, it was stopped by a signal sent to this process (interrupt) (--always taps anyway)", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newAfterRig(t)
			r.tty = tc.tty
			r.lasting(30 * time.Second)
			var out, e syncBuf
			args := append(append([]string{"after"}, tc.flags...), "--", "sh", "-c", tc.script)
			done := make(chan int, 1)
			go func() { done <- Run(args, Streams{In: strings.NewReader(""), Out: &out, Err: &e}) }()
			for deadline := time.Now().Add(10 * time.Second); !strings.Contains(out.String(), "ready"); {
				if time.Now().After(deadline) {
					t.Fatalf("the command never started: %q %q", out.String(), e.String())
				}
				time.Sleep(5 * time.Millisecond)
			}
			if err := syscall.Kill(os.Getpid(), tc.sig); err != nil {
				t.Fatal(err)
			}
			var code int
			select {
			case code = <-done:
			case <-time.After(10 * time.Second):
				t.Fatalf("after did not end: %q %q", out.String(), e.String())
			}
			if code != tc.code || fmt.Sprint(r.taps) != tc.taps || !strings.Contains(e.String(), tc.line) || len(r.raised) != tc.raised {
				t.Fatalf("code=%d (want %d) taps=%v (want %s) raised=%v\nout=%q\nerr=%q\nwant a line with %q", code, tc.code, r.taps, tc.taps, r.raised, out.String(), e.String(), tc.line)
			}
			if tc.tty && !strings.Contains(out.String(), "survived") {
				t.Errorf("^C reached the command twice, once from this process: %q", out.String())
			}
		})
	}
}

func TestAfterUsageErrorsRunNothing(t *testing.T) {
	r := newAfterRig(t)
	marker := filepath.Join(t.TempDir(), "ran")
	touch := []string{"sh", "-c", "touch " + marker}
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"after"}, "follows a `--`"},
		{[]string{"after", "--"}, "follows a `--`"},
		{[]string{"after", "make", "test"}, "follows a `--`"}, // no `--`: nothing is guessed to be the command
		{append([]string{"after", "--repo", "o/n", "--"}, touch...), "--repo goes with --pr"},
		{append([]string{"after", "--timeout", "1h", "--"}, touch...), "--timeout goes with --pr"},
		{append([]string{"after", "--threshold", "-1s", "--"}, touch...), "below zero"},
		{append([]string{"after", "--pr", "12", "--"}, touch...), "leave out the `--`"},
		{[]string{"after", "--nonsense"}, "flag provided but not defined"},
	} {
		code, out, e := run(t, "", tc.args...)
		if code != exitUsage || out != "" || !strings.Contains(e, tc.want) {
			t.Errorf("%v: code=%d out=%q err=%q, want a usage error with %q", tc.args, code, out, e, tc.want)
		}
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("a command ran after a usage error")
	}
	if len(r.taps) != 0 {
		t.Fatalf("taps: %v", r.taps)
	}
	// -h is for `after`, before the `--`, and runs nothing
	if code, out, e := run(t, "", "after", "-h"); code != 0 || !strings.Contains(e+out, "usage: aivoicebus after") || !strings.Contains(e+out, "-threshold") {
		t.Errorf("after -h: %d %q %q", code, out, e)
	}
}

func TestAfterIsInHelpAndHasItsFlagsForCompletion(t *testing.T) {
	if code, out, _ := run(t, "", "help", "after"); code != 0 || !strings.Contains(out, "after: run a command") {
		t.Errorf("help after: %d %q", code, out)
	}
	got := completions(t, "after", "--")
	for _, f := range []string{"--threshold", "--always", "--quiet", "--pr", "--repo", "--interval", "--timeout"} {
		if !contains(got, f) {
			t.Errorf("completion offers %q", got)
			break
		}
	}
}

func TestAfterDurationsAreReadLikeAWait(t *testing.T) {
	for d, want := range map[time.Duration]string{
		-time.Second: "0.0s", 0: "0.0s", 2300 * time.Millisecond: "2.3s", 12 * time.Second: "12s", 90*time.Second + 400*time.Millisecond: "1m30s",
		12*time.Minute + 4*time.Second: "12m4s", time.Hour + 2*time.Minute + 3*time.Second: "1h2m3s",
	} {
		if got := afterDur(d); got != want {
			t.Errorf("%v: %q, want %q", d, got, want)
		}
	}
}
