package cli

import (
	"strings"
	"testing"
)

// Taking, waiting for or running under a key that somebody holds in another spelling says so, once, and
// still does what was asked: only the session can tell whether the two are one thing.
func TestALeaseSaysWhenItsKeyIsHeldInAnotherSpelling(t *testing.T) {
	mesh(t)
	const held, mine = "load:prod/db/import-users", "import-users"
	t.Setenv("AIVOICEBUS_ME", sa)
	if code, _, e := run(t, "", "lease", "take", held, "--settle", "0s"); code != 0 || strings.Contains(e, "looks like") {
		t.Fatalf("the first lease: %d %q", code, e)
	}
	t.Setenv("AIVOICEBUS_ME", sb)
	want := mine + " looks like " + held + ", which " + sa + " holds until "
	for _, args := range [][]string{
		{"lease", "take", mine, "--settle", "0s"},
		{"lease", "wait", mine, "--settle", "0s", "--for", "5s"},
		{"lease", "run", mine, "--settle", "0s", "--", "true"},
		{"lease", "run", "--wait", mine, "--settle", "0s", "--for", "5s", "--", "true"},
	} {
		code, _, e := run(t, "", args...)
		if code != 0 || strings.Count(e, want) != 1 || !strings.Contains(e, "aivoicebus lease wait "+held) {
			t.Errorf("%v: %d %q, want one line with %q", args, code, e, want)
		}
		_, _, _ = run(t, "", "lease", "release", mine)
	}
	if code, _, e := run(t, "", "lease", "take", "deploy:prod:web", "--settle", "0s"); code != 0 || strings.Contains(e, "looks like") {
		t.Errorf("a key of its own is warned about: %d %q", code, e)
	}
}
