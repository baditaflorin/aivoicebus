package hook

import (
	"io"
	"os"
	"testing"
	"time"
)

// The tests are about the hook, not about whichever agent tool runs `go test`. No test raises a real
// notification or starts a real update run (the test binary is not aivoicebus): those that look at
// either put their own in.
//
// The deadlines are the product's: a hook never keeps a session waiting (2.5 s at a session start, 700 ms at a
// prompt). A test that is not about a deadline must not depend on how busy the machine running it is (a hook run
// under -race on a loaded build host gave up at 700 ms, printed nothing, and failed "urgent still arrives"), so
// the tests run with deadlines that do not expire. The ones about a deadline set their own, and restore this.
func TestMain(m *testing.M) {
	Deadline, PromptDeadline, refreshBudget = time.Minute, time.Minute, time.Minute
	memoryGrace = time.Minute
	startProbeBudget, promptProbeBudget = time.Minute, time.Minute
	os.Setenv("AIVOICEBUS_DETECT", "off")
	notifyPerson = func(int) {}
	notifyTouched = func() {}
	startAuto = func() error { return nil }
	startWatcher = func() {}
	os.Exit(m.Run())
}

// finishesWithin runs f and fails the test if it has not returned after limit, and says how long it took. It is for
// "this must not wait for ever" checks: the limit is generous (what is guarded against is a wait that does not end,
// not a slow machine), and f must not call t.Fatal.
func finishesWithin(t *testing.T, limit time.Duration, f func()) time.Duration {
	t.Helper()
	start := time.Now()
	done := make(chan struct{})
	go func() { defer close(done); f() }()
	select {
	case <-done:
	case <-time.After(limit):
		t.Fatalf("still running after %v", limit)
	}
	return time.Since(start)
}

// runSettled is Run, and then waits for what Run left behind. A run that gives up at its deadline leaves its goroutine
// to end by itself, and under load that goroutine can still be starting when the test is over: it then writes into the
// home the test is removing ("TempDir RemoveAll cleanup: ... directory not empty"). Whatever the test does next, nothing
// of the hook is still running.
func runSettled(t *testing.T, args []string, in io.Reader, out io.Writer) {
	t.Helper()
	// back at all: whether the hook gave up on a node that does not answer, not how long that took
	finishesWithin(t, 30*time.Second, func() { Run(args, in, out) })
	if !stalledDisk { // a stalled disk keeps the note's writer for good, until the test lets it go (stalledNote)
		finishesWithin(t, 30*time.Second, background.Wait)
	}
}

// stalledDisk is set by a test that makes the note's file block (stalledNote): its stragglers cannot end before the test does.
var stalledDisk bool
