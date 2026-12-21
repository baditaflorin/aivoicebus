//go:build unix

package cli

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// ghReply is what the fake gh answers to one call.
type ghReply struct {
	out  string
	err  string
	code int
}

// fakeGH puts a `gh` first on PATH that answers its n-th call with replies[n-1] (the last one for every call after),
// and keeps what it was asked and what environment it ran in. Nothing else is faked: the real command is run.
func fakeGH(t *testing.T, replies ...ghReply) (dir string) {
	t.Helper()
	dir = t.TempDir()
	for i, r := range replies {
		n := fmt.Sprint(i + 1)
		if i == len(replies)-1 {
			n = "last"
		}
		for ext, text := range map[string]string{"out": r.out, "err": r.err, "code": fmt.Sprint(r.code)} {
			if err := os.WriteFile(filepath.Join(dir, n+"."+ext), []byte(text), 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	// the last reply is also the one for every call number that has no file of its own
	script := `#!/bin/sh
d="$(cd "$(dirname "$0")" && pwd)"
n=$(( $(cat "$d/calls" 2>/dev/null || echo 0) + 1 ))
echo "$n" > "$d/calls"
printf '%s\n' "$*" >> "$d/argv"
printf '%s|%s|%s\n' "$GH_PROMPT_DISABLED" "$NO_COLOR" "$GH_NO_UPDATE_NOTIFIER" >> "$d/env"
[ -f "$d/$n.out" ] || n=last
cat "$d/$n.out"
cat "$d/$n.err" >&2
exit "$(cat "$d/$n.code")"
`
	if err := os.WriteFile(filepath.Join(dir, "gh"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return dir
}

func ghCalls(t *testing.T, dir string) []string {
	t.Helper()
	b, _ := os.ReadFile(filepath.Join(dir, "argv"))
	return strings.Split(strings.TrimSpace(string(b)), "\n")
}

// checks is gh's JSON for a list of "name state bucket" words.
func checks(items ...string) string {
	var parts []string
	for _, it := range items {
		f := strings.Fields(it)
		parts = append(parts, fmt.Sprintf(`{"name":%q,"state":%q,"bucket":%q}`, f[0], f[1], f[2]))
	}
	return "[" + strings.Join(parts, ",") + "]"
}

var (
	allPending = checks("build IN_PROGRESS pending", "test QUEUED pending", "lint SUCCESS pass")
	allGood    = checks("build SUCCESS pass", "test SUCCESS pass", "lint SUCCESS pass")
	oneBad     = checks("build SUCCESS pass", "test FAILURE fail", "lint SUCCESS pass")
)

func TestAfterPRTapsPassedWhenEveryCheckHasPassed(t *testing.T) {
	r := newAfterRig(t)
	dir := fakeGH(t, ghReply{allPending, "", 8}, ghReply{allPending, "", 8}, ghReply{allGood, "", 0})
	code, out, e := run(t, "", "after", "--pr", "12", "--repo", "acme/widgets")
	if code != 0 || out != "" || fmt.Sprint(r.taps) != "[passed]" {
		t.Fatalf("code=%d out=%q err=%q taps=%v", code, out, e, r.taps)
	}
	if e != "aivoicebus after: PR 12 in acme/widgets: all 3 checks passed after 50s: tapped passed\n" {
		t.Fatalf("err=%q", e)
	}
	if fmt.Sprint(r.waits) != "[25s 25s]" {
		t.Fatalf("it looks every 25 seconds: %v", r.waits)
	}
	want := "pr checks 12 --repo acme/widgets --json name,state,bucket"
	if calls := ghCalls(t, dir); len(calls) != 3 || calls[0] != want {
		t.Fatalf("gh was asked %q", calls)
	}
	// gh is told never to ask a question, draw colour or check for updates
	if b, _ := os.ReadFile(filepath.Join(dir, "env")); !strings.HasPrefix(string(b), "1|1|1\n") {
		t.Fatalf("gh's environment: %q", b)
	}
}

func TestAfterPRTapsFailedWhenAnyCheckFailedOrWasCancelled(t *testing.T) {
	for name, body := range map[string]string{
		"failed":    oneBad,
		"cancelled": checks("build SUCCESS pass", "test CANCELLED cancel", "lint SUCCESS pass"),
		"two":       checks("build FAILURE fail", "test CANCELLED cancel", "lint SUCCESS pass", "e2e SKIPPED skipping"),
	} {
		t.Run(name, func(t *testing.T) {
			r := newAfterRig(t)
			// gh exits 1 when a check failed, and still prints the list: the list is the answer
			fakeGH(t, ghReply{allPending, "", 8}, ghReply{body, "", 1})
			code, _, e := run(t, "", "after", "--pr", "7")
			if code != exitFailure || fmt.Sprint(r.taps) != "[failed]" || !strings.Contains(e, "PR 7: ") || !strings.HasSuffix(e, "after 25s: tapped failed\n") {
				t.Fatalf("code=%d err=%q taps=%v", code, e, r.taps)
			}
			switch name {
			case "failed":
				if !strings.Contains(e, "1 of 3 checks failed (test)") {
					t.Errorf("err=%q", e)
				}
			case "two":
				if !strings.Contains(e, "2 of 4 checks failed (build, test)") {
					t.Errorf("err=%q", e)
				}
			}
		})
	}
}

func TestAfterPRWaitsForEveryCheckEvenWhenOneHasFailed(t *testing.T) {
	r := newAfterRig(t)
	dir := fakeGH(t, ghReply{checks("build FAILURE fail", "test IN_PROGRESS pending"), "", 1}, ghReply{checks("build FAILURE fail", "test SUCCESS pass"), "", 1})
	code, _, e := run(t, "", "after", "--pr", "7")
	if code != exitFailure || len(ghCalls(t, dir)) != 2 || fmt.Sprint(r.taps) != "[failed]" {
		t.Fatalf("code=%d calls=%q err=%q taps=%v", code, ghCalls(t, dir), e, r.taps)
	}
}

func TestAfterPRRecoversFromAnErrorAndBacksOff(t *testing.T) {
	r := newAfterRig(t)
	fakeGH(t,
		ghReply{"", "error connecting to api.github.com\n", 1},
		ghReply{"", "HTTP 502: Bad Gateway\n", 1},
		ghReply{allPending, "", 8},
		ghReply{allGood, "", 0})
	code, _, e := run(t, "", "after", "--pr", "12")
	if code != 0 || fmt.Sprint(r.taps) != "[passed]" {
		t.Fatalf("code=%d err=%q taps=%v", code, e, r.taps)
	}
	// 25s doubled for each error in a row, and back to 25s once a look worked
	if fmt.Sprint(r.waits) != "[50s 1m40s 25s]" {
		t.Fatalf("waits %v", r.waits)
	}
	if !strings.Contains(e, "could not read the checks of PR 12 (error connecting to api.github.com): trying again in 50s") || !strings.Contains(e, "reading the checks works again") {
		t.Fatalf("a log says what happened: %q", e)
	}
}

func TestAfterDelayBacksOffToAFewMinutesAndRespectsARateLimit(t *testing.T) {
	for _, tc := range []struct {
		errs int
		rate bool
		want time.Duration
	}{
		{0, false, 25 * time.Second}, {1, false, 50 * time.Second}, {2, false, 100 * time.Second}, {3, false, 200 * time.Second},
		{4, false, 5 * time.Minute}, {40, false, 5 * time.Minute}, {1, true, 2 * time.Minute}, {4, true, 5 * time.Minute},
	} {
		if got := afterDelay(25*time.Second, tc.errs, tc.rate); got != tc.want {
			t.Errorf("%d errors, rate limited %v: %v, want %v", tc.errs, tc.rate, got, tc.want)
		}
	}
	r := newAfterRig(t)
	fakeGH(t, ghReply{"", "HTTP 403: API rate limit exceeded for user\n", 1}, ghReply{allGood, "", 0})
	if code, _, e := run(t, "", "after", "--pr", "12"); code != 0 || fmt.Sprint(r.waits) != "[2m0s]" || fmt.Sprint(r.taps) != "[passed]" {
		t.Fatalf("a rate limit waits two minutes at least: code=%d waits=%v err=%q", code, r.waits, e)
	}
}

func TestAfterPRStopsAtOnceForAnErrorRetryingCannotMend(t *testing.T) {
	for name, tc := range map[string]struct {
		reply ghReply
		code  int
		want  string
	}{
		"not logged in": {ghReply{"", "To get started with GitHub CLI, please run:  gh auth login\n", 4}, exitFailure, "run `gh auth login`"},
		"a bad token":   {ghReply{"", "HTTP 401: Bad credentials (https://api.github.com/graphql)\n", 1}, exitFailure, "run `gh auth login`"},
		"no such PR":    {ghReply{"", "no pull requests found for branch \"x\"\n", 1}, exitNotFound, "no such pull request"},
		"an old gh":     {ghReply{"", "Unknown JSON field: \"bucket\"\n", 1}, exitFailure, "too old"},
		"not even a PR": {ghReply{"", "GraphQL: Could not resolve to a PullRequest with the number of 9. (repository.pullRequest)\n", 1}, exitNotFound, "no such pull request"},
	} {
		t.Run(name, func(t *testing.T) {
			r := newAfterRig(t)
			dir := fakeGH(t, tc.reply)
			code, out, e := run(t, "", "after", "--pr", "12")
			if code != tc.code || out != "" || !strings.Contains(e, tc.want) || len(r.taps) != 0 || len(ghCalls(t, dir)) != 1 || len(r.waits) != 0 {
				t.Fatalf("code=%d err=%q taps=%v calls=%q waits=%v", code, e, r.taps, ghCalls(t, dir), r.waits)
			}
		})
	}
}

func TestAfterPRTapsWhenGHFailsForGoodAfterAnAnswer(t *testing.T) {
	r := newAfterRig(t)
	fakeGH(t, ghReply{allPending, "", 8}, ghReply{"", "HTTP 401: Bad credentials\n", 1})
	// the second look comes 25s in: past the threshold, so someone who left is told
	code, _, e := run(t, "", "after", "--pr", "12")
	if code != exitFailure || fmt.Sprint(r.taps) != "[failed]" || !strings.Contains(e, "gh auth login") {
		t.Fatalf("code=%d err=%q taps=%v", code, e, r.taps)
	}
}

func TestAfterPRTreatsAnAnswerThatIsNotTheListAsAnError(t *testing.T) {
	r := newAfterRig(t)
	fakeGH(t, ghReply{"[{", "", 0}, ghReply{allGood, "", 0})
	if code, _, e := run(t, "", "after", "--pr", "12"); code != 0 || fmt.Sprint(r.taps) != "[passed]" || !strings.Contains(e, "not the list of checks") {
		t.Fatalf("code=%d err=%q taps=%v", code, e, r.taps)
	}
}

func TestAfterPRGivesUpAtTheTimeoutAndTapsFailed(t *testing.T) {
	r := newAfterRig(t)
	fakeGH(t, ghReply{allPending, "", 8})
	code, _, e := run(t, "", "after", "--pr", "12", "--interval", "20s", "--timeout", "1m")
	if code != exitTimeout || fmt.Sprint(r.taps) != "[failed]" {
		t.Fatalf("code=%d err=%q taps=%v", code, e, r.taps)
	}
	if !strings.Contains(e, "PR 12: timed out, 2 of 3 checks still pending after 1m0s: tapped failed") || fmt.Sprint(r.waits) != "[20s 20s 20s]" {
		t.Fatalf("err=%q waits=%v", e, r.waits)
	}
	// a wait never runs past the timeout: the last one is cut to what is left
	r = newAfterRig(t)
	fakeGH(t, ghReply{allPending, "", 8})
	if code, _, _ := run(t, "", "after", "--pr", "12", "--interval", "40s", "--timeout", "1m"); code != exitTimeout || fmt.Sprint(r.waits) != "[40s 20s]" {
		t.Fatalf("code=%d waits=%v", code, r.waits)
	}
}

// The repository's own Woodpecker can leave checks pending for ever; after a long wait with nothing running a
// person is told that, and told how to bound the wait.
func TestAfterPRSaysWhenNothingHasRunForAWhileAndOffersATimeout(t *testing.T) {
	newAfterRig(t)
	fakeGH(t, ghReply{checks("ci/woodpecker/pr/build PENDING pending", "ci/woodpecker/pr/test PENDING pending", "lint SUCCESS pass"), "", 8})
	code, _, e := run(t, "", "after", "--pr", "12", "--interval", "5m", "--timeout", "2h")
	if code != exitTimeout {
		t.Fatalf("code=%d err=%q", code, e)
	}
	if n := strings.Count(e, "have been pending for"); n != 4 { // at 30m, 1h, 1h30m and 2h: not at every look
		t.Fatalf("%d notes in %q", n, e)
	}
	for _, want := range []string{"2 checks have been pending for 30m0s with none reported as running", "a stuck CI queue leaves them pending forever", "Woodpecker", "--timeout sets how long to wait (now 2h0m0s)"} {
		if !strings.Contains(e, want) {
			t.Errorf("the note lacks %q: %q", want, e)
		}
	}
	// a check that is running, or one that changed, is not a stuck queue
	newAfterRig(t)
	fakeGH(t, ghReply{checks("build IN_PROGRESS pending", "test QUEUED pending"), "", 8})
	if _, _, e := run(t, "", "after", "--pr", "12", "--interval", "5m", "--timeout", "2h"); strings.Contains(e, "have been pending") {
		t.Fatalf("a check is running: %q", e)
	}
}

func TestAfterPRWithNoChecksWaitsAWhileThenSaysThereAreNone(t *testing.T) {
	for name, reply := range map[string]ghReply{
		"an empty list": {"[]", "", 0},
		"gh's message":  {"", "no checks reported on the 'feature' branch\n", 1},
	} {
		t.Run(name, func(t *testing.T) {
			r := newAfterRig(t)
			fakeGH(t, reply)
			code, _, e := run(t, "", "after", "--pr")
			if code != exitNotFound || fmt.Sprint(r.taps) != "[failed]" || !strings.Contains(e, "this branch's PR: no checks reported after 3m") {
				t.Fatalf("code=%d err=%q taps=%v waits=%v", code, e, r.taps, r.waits)
			}
			if len(r.waits) < 5 { // checks are reported a little after a push: it looked again and again first
				t.Fatalf("waits %v", r.waits)
			}
		})
	}
	// and when they show up late, they are waited for
	r := newAfterRig(t)
	fakeGH(t, ghReply{"[]", "", 0}, ghReply{allPending, "", 8}, ghReply{allGood, "", 0})
	if code, _, e := run(t, "", "after", "--pr"); code != 0 || fmt.Sprint(r.taps) != "[passed]" {
		t.Fatalf("code=%d err=%q taps=%v", code, e, r.taps)
	}
}

func TestAfterPRWithoutANumberAsksForTheCurrentBranch(t *testing.T) {
	newAfterRig(t)
	dir := fakeGH(t, ghReply{allGood, "", 0})
	if code, _, e := run(t, "", "after", "--pr", "--always"); code != 0 {
		t.Fatalf("%d %q", code, e)
	}
	if calls := ghCalls(t, dir); calls[0] != "pr checks --json name,state,bucket" {
		t.Fatalf("%q", calls)
	}
}

func TestAfterPRTakesTheNumberInEitherPlaceAndAURL(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"--pr", "12"}, "pr checks 12 --json name,state,bucket"},
		{[]string{"--pr=12"}, "pr checks 12 --json name,state,bucket"},
		{[]string{"--pr", "#12", "--repo", "a/b"}, "pr checks 12 --repo a/b --json name,state,bucket"},
		{[]string{"--repo", "a/b", "--pr", "12", "--always"}, "pr checks 12 --repo a/b --json name,state,bucket"},
		{[]string{"--pr", "https://github.com/a/b/pull/12"}, "pr checks https://github.com/a/b/pull/12 --json name,state,bucket"},
	} {
		newAfterRig(t)
		dir := fakeGH(t, ghReply{allGood, "", 0})
		if code, _, e := run(t, "", append([]string{"after"}, tc.args...)...); code != 0 {
			t.Fatalf("%v: %d %q", tc.args, code, e)
		}
		if calls := ghCalls(t, dir); calls[0] != tc.want {
			t.Errorf("%v: gh was asked %q, want %q", tc.args, calls[0], tc.want)
		}
	}
}

func TestAfterPRRefusesWhatWouldReachGHAsAnythingButAPullRequest(t *testing.T) {
	newAfterRig(t)
	dir := fakeGH(t, ghReply{allGood, "", 0})
	for _, tc := range [][]string{
		{"--pr", "--web"}, {"--pr", "-R"}, {"--pr", "12abc"}, {"--pr", "feature-branch"}, {"--pr", "12", "13"},
		{"--pr", "12", "--repo", "not a repo"}, {"--pr", "12", "--repo", "--web"}, {"--pr", "12", "--repo", "a/b/c"},
		{"--pr", "https://github.com/a/b/pull/12", "--repo", "a/b"}, {"--pr", "https://evil.example/a/b/pull/12"},
		{"--pr", "12", "--interval", "5s"}, {"--pr", "12", "--timeout", "5s"}, {"--pr", "--interval", "1h", "--timeout", "30m", "12"},
	} {
		if code, _, e := run(t, "", append([]string{"after"}, tc...)...); code != exitUsage {
			t.Errorf("%v: code=%d err=%q", tc, code, e)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "argv")); err == nil {
		t.Fatalf("gh was called: %q", ghCalls(t, dir))
	}
}

func TestAfterPRNeedsGHAndSaysSo(t *testing.T) {
	newAfterRig(t)
	t.Setenv("PATH", t.TempDir())
	code, _, e := run(t, "", "after", "--pr", "12")
	if code != exitFailure || !strings.Contains(e, "`gh`, the GitHub CLI, is not on PATH") || !strings.Contains(e, "gh auth login") {
		t.Fatalf("code=%d err=%q", code, e)
	}
}

func TestAfterPRChecksFinishedAtOnceMakeNoTapUnlessAsked(t *testing.T) {
	r := newAfterRig(t)
	fakeGH(t, ghReply{allGood, "", 0})
	code, _, e := run(t, "", "after", "--pr", "12")
	if code != 0 || len(r.taps) != 0 || !strings.Contains(e, "all 3 checks passed after 0.0s: no tap, it took under 10s (--always taps anyway)") {
		t.Fatalf("code=%d err=%q taps=%v", code, e, r.taps)
	}
	if code, _, _ := run(t, "", "after", "--pr", "12", "--always"); code != 0 || fmt.Sprint(r.taps) != "[passed]" {
		t.Fatalf("--always: %v", r.taps)
	}
}

func TestAfterPRStopsOnASignalWithoutATap(t *testing.T) {
	r := newAfterRig(t)
	fakeGH(t, ghReply{allPending, "", 8})
	r.stopAt, r.stop = 2, syscall.SIGINT
	code, _, e := run(t, "", "after", "--pr", "12")
	if code != 130 || len(r.taps) != 0 || fmt.Sprint(r.raised) != "[interrupt]" || !strings.Contains(e, "stopped while waiting for PR 12 after 50s: no tap, you stopped it") {
		t.Fatalf("code=%d err=%q taps=%v raised=%v", code, e, r.taps, r.raised)
	}
	r = newAfterRig(t)
	fakeGH(t, ghReply{allPending, "", 8})
	r.stopAt, r.stop = 1, syscall.SIGTERM
	if code, _, _ := run(t, "", "after", "--pr", "12"); code != 143 || len(r.raised) != 0 {
		t.Fatalf("code=%d raised=%v", code, r.raised)
	}
}

func TestAfterPRQuietPrintsNothingButStillTaps(t *testing.T) {
	r := newAfterRig(t)
	fakeGH(t, ghReply{allPending, "", 8}, ghReply{"", "HTTP 502\n", 1}, ghReply{allGood, "", 0})
	if code, out, e := run(t, "", "after", "--pr", "12", "--quiet"); code != 0 || out != "" || e != "" || fmt.Sprint(r.taps) != "[passed]" {
		t.Fatalf("code=%d out=%q err=%q taps=%v", code, out, e, r.taps)
	}
}

// No token is read, kept or printed: what gh says is scrubbed before it is shown, and nothing is put on its command line.
func TestAfterPRNeverShowsATokenWhateverGHSays(t *testing.T) {
	r := newAfterRig(t)
	fromEnv := "gho_" + strings.Repeat("Zq7", 10)
	shaped := "gh" + "p_" + strings.Repeat("a1B2", 8)
	fine := "github" + "_pat_" + strings.Repeat("x9Y8", 8)
	t.Setenv("GH_TOKEN", fromEnv)
	t.Setenv("GITHUB_TOKEN", "plain-secret-value-1234")
	dir := fakeGH(t,
		ghReply{"", "error: bad token " + fromEnv + " and " + shaped + " and " + fine + " and plain-secret-value-1234\n", 1},
		ghReply{allPending, "", 8},
		ghReply{"", "Authorization: Bearer abcdefgh1234567890ABCDEFGH1234567890xyz\n", 1},
		ghReply{allGood, "", 0})
	code, out, e := run(t, "", "after", "--pr", "12")
	if code != 0 || fmt.Sprint(r.taps) != "[passed]" {
		t.Fatalf("code=%d err=%q taps=%v", code, e, r.taps)
	}
	argv, _ := os.ReadFile(filepath.Join(dir, "argv"))
	for _, secret := range []string{fromEnv, shaped, fine, "plain-secret-value-1234", "abcdefgh1234567890ABCDEFGH1234567890xyz"} {
		if strings.Contains(out+e, secret) || bytes.Contains(argv, []byte(secret)) {
			t.Errorf("%q was shown or passed on:\nout=%q\nerr=%q\nargv=%q", secret, out, e, argv)
		}
	}
	if !strings.Contains(e, "[redacted]") || !strings.Contains(e, "looks like it holds a credential") {
		t.Errorf("what was left out is said: %q", e)
	}
}

func TestAfterPRDrawsItsProgressLineOnATerminalOnly(t *testing.T) {
	var buf bytes.Buffer
	l := &afterLine{w: &buf, tty: false}
	l.show("progress")
	if buf.Len() != 0 {
		t.Fatalf("a log gets no redrawn line: %q", buf.String())
	}
	l = &afterLine{w: &buf, tty: true}
	l.show("one")
	l.show("two")
	l.say("a note")
	l.show("three")
	l.clear()
	l.clear()
	got := buf.String()
	for _, part := range []string{"\r\x1b[2Kone", "\r\x1b[2Ktwo", "\r\x1b[2K" + "aivoicebus after: a note\n", "\r\x1b[2Kthree", "\r\x1b[2K"} {
		i := strings.Index(got, part)
		if i < 0 {
			t.Fatalf("%q is missing from %q", part, got)
		}
		got = got[i+len(part):]
	}
	if got != "" {
		t.Fatalf("clearing an empty line draws nothing: %q left", got)
	}
	buf.Reset()
	q := &afterLine{w: &buf, tty: true, quiet: true}
	q.show("x")
	q.say("y")
	if buf.Len() != 0 {
		t.Fatalf("--quiet: %q", buf.String())
	}
	long := &afterLine{w: &buf, tty: true}
	long.show(strings.Repeat("x", 300))
	if n := len([]rune(buf.String())); n > 120 {
		t.Fatalf("a line that wraps cannot be redrawn: %d runes", n)
	}
}

func TestAfterPRCountsEveryKindOfCheckTheWayGHNamesThem(t *testing.T) {
	for _, tc := range []struct {
		c    ghCheck
		want string
	}{
		{ghCheck{"a", "SUCCESS", "pass"}, "pass"}, {ghCheck{"a", "FAILURE", "fail"}, "fail"}, {ghCheck{"a", "IN_PROGRESS", "pending"}, "pending"},
		{ghCheck{"a", "SKIPPED", "skipping"}, "skipping"}, {ghCheck{"a", "CANCELLED", "cancel"}, "cancel"},
		// a gh that gives no bucket: the state says
		{ghCheck{"a", "SUCCESS", ""}, "pass"}, {ghCheck{"a", "NEUTRAL", ""}, "pass"}, {ghCheck{"a", "SKIPPED", ""}, "skipping"},
		{ghCheck{"a", "TIMED_OUT", ""}, "fail"}, {ghCheck{"a", "ERROR", ""}, "fail"}, {ghCheck{"a", "ACTION_REQUIRED", ""}, "fail"},
		{ghCheck{"a", "CANCELLED", ""}, "cancel"}, {ghCheck{"a", "PENDING", ""}, "pending"}, {ghCheck{"a", "QUEUED", ""}, "pending"},
		{ghCheck{"a", "SOMETHING_NEW", ""}, "pending"}, {ghCheck{"a", "SOMETHING_NEW", "weird"}, "pending"},
	} {
		if got := bucketOf(tc.c); got != tc.want {
			t.Errorf("%+v: %s, want %s", tc.c, got, tc.want)
		}
	}
	st := summarise([]ghCheck{{"a", "SUCCESS", "pass"}, {"b", "FAILURE", "fail"}, {"c", "IN_PROGRESS", "pending"}, {"d", "CANCELLED", "cancel"}, {"e", "SKIPPED", "skipping"}})
	if st.total != 5 || st.passed != 1 || st.failed != 1 || st.cancelled != 1 || st.skipped != 1 || st.pending != 1 || st.running != 1 || st.done() || st.finished() != 4 || fmt.Sprint(st.bad) != "[b d]" {
		t.Fatalf("%+v", st)
	}
	if !summarise([]ghCheck{{"a", "SUCCESS", "pass"}, {"e", "SKIPPED", "skipping"}}).done() || summarise(nil).done() {
		t.Fatal("a skipped check has ended, and no checks at all is not done")
	}
}

func TestAfterPRNamesOnlyTheFirstFewFailedChecks(t *testing.T) {
	if got := names([]string{"a", "b", "c", "d", "e"}); got != "a, b, c, and 2 more" {
		t.Errorf("%q", got)
	}
	if got := names([]string{"x\x1b[31m red\ny"}); strings.ContainsAny(got, "\x1b\n") {
		t.Errorf("a check's name comes from a CI service: %q", got)
	}
}
