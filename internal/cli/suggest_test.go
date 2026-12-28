package cli

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/baditaflorin/aivoicebus/internal/msg"
)

func TestAnUnknownCommandNamesTheClosestOne(t *testing.T) {
	mesh(t)
	t.Setenv("AIVOICEBUS_ME", sa)
	for _, tc := range []struct{ typed, want string }{
		{"leases", "did you mean `aivoicebus lease`?"},
		{"inbx", "did you mean `aivoicebus inbox`?"},
		{"take", "did you mean `aivoicebus lease take`?"},
		{"allow", "did you mean `aivoicebus worker allow`?"},
		{"--inbox", "did you mean `aivoicebus inbox`?"},
	} {
		code, _, e := run(t, "", tc.typed)
		if code != 1 || !strings.Contains(e, `error: unknown command "`+tc.typed+`"`) || !strings.Contains(e, tc.want) {
			t.Errorf("%s: code %d, %q, want %q", tc.typed, code, e, tc.want)
		}
	}
	// nothing near: no guess
	if _, _, e := run(t, "", "frobnicate"); strings.Contains(e, "did you mean") {
		t.Errorf("a guess for a word like no command: %q", e)
	}
	if code, out, e := run(t, "", "--version"); code != 0 || !strings.Contains(out, "aivoicebus") {
		t.Errorf("--version: code %d, %q %q", code, out, e)
	}
}

func TestAWrongFlagNamesTheOneMeant(t *testing.T) {
	mesh(t)
	t.Setenv("AIVOICEBUS_ME", sa)
	// near a real flag: that one, and not the whole list
	code, out, e := run(t, "", "send", "--priority", "urgent", "--to", "beta", "x")
	if code != exitUsage || out != "" || !strings.Contains(e, "flag provided but not defined: -priority") || !strings.Contains(e, "did you mean --prio?") || strings.Contains(e, "Usage of send") {
		t.Errorf("code %d, out %q, err %q", code, out, e)
	}
	// near nothing: every flag, on one line, with the words the command takes
	_, _, e = run(t, "", "lease", "list", "--long")
	if !strings.Contains(e, "lease list takes: --json") || !strings.Contains(e, "usage: lease list [--json] [GLOB...]") || !strings.Contains(e, "aivoicebus lease list -h") {
		t.Errorf("lease list --long: %q", e)
	}
	// any other parse error is still the flag package's, and -h still prints the flags
	if _, _, e := run(t, "", "lease", "take", "k", "--settle", "soon"); !strings.Contains(e, "invalid value") {
		t.Errorf("a bad value: %q", e)
	}
	if code, _, e := run(t, "", "send", "-h"); code != 0 || !strings.Contains(e, "Usage of send") {
		t.Errorf("send -h: code %d, %q", code, e)
	}
}

func TestLeaseAcceptsTheObviousForms(t *testing.T) {
	mesh(t)
	t.Setenv("AIVOICEBUS_ME", sa)
	const key = "repo/branch"
	for _, args := range [][]string{
		{"lease", "acquire", key, "--settle", "0s"},
		{"lease", "take", key, "2h", "--settle", "0s"},
		{"lease", "take", "--settle", "0s", key, "--for", "2h"},
		{"lease", "take", key, "--for=2h", "--settle", "0s"},
	} {
		code, out, e := run(t, "", args...)
		if code != 0 || !strings.Contains(out, "you hold "+key) {
			t.Fatalf("%q: code %d, %q %q", args, code, out, e)
		}
		if strings.Contains(strings.Join(args, " "), "2h") {
			var live []msg.Lease
			_, out, _ := run(t, "", "lease", "list", "--json")
			if err := json.Unmarshal([]byte(out), &live); err != nil || len(live) != 1 || live[0].Until.Sub(live[0].At) < 90*time.Minute {
				t.Errorf("%q: the 2h was not taken as the ttl: %v %q", args, err, out)
			}
		}
		if code, out, e := run(t, "", "lease", "unlock", key); code != 0 || !strings.Contains(out, "released "+key) {
			t.Fatalf("release after %q: code %d, %q %q", args, code, out, e)
		}
	}
	// two keys are released in one go, and one that is not held does not stop the other
	for _, k := range []string{"one", "two"} {
		if code, _, e := run(t, "", "lease", "take", k, "--settle", "0s"); code != 0 {
			t.Fatal(e)
		}
	}
	code, out, e := run(t, "", "lease", "release", "one", "none", "two")
	if code != exitNotFound || !strings.Contains(out, "released one") || !strings.Contains(out, "released two") || !strings.Contains(e, "no lease on none") {
		t.Errorf("release several: code %d, %q %q", code, out, e)
	}
	// -h is help, never a key to release
	if code, _, e := run(t, "", "lease", "release", "--help"); code != 0 || strings.Contains(e, "holds no lease") {
		t.Errorf("lease release --help: code %d, %q", code, e)
	}
}

func TestAWrongLeaseFormSaysTheRightOne(t *testing.T) {
	mesh(t)
	t.Setenv("AIVOICEBUS_ME", sa)
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"lease", "relase", "k"}, "did you mean `aivoicebus lease release`?"},
		{[]string{"lease", "repo/branch"}, "`aivoicebus lease take repo/branch` holds it"},
		{[]string{"lease", "take", "k", "fixing", "the", "build"}, "a note goes in --note (`aivoicebus lease take k --note"},
		{[]string{"lease", "take", "k", "other"}, `takes one key, and got "other" after k`},
		{[]string{"lease", "take", "k", "2h", "--ttl", "1h"}, `takes one key, and got "2h" after k`},
		{[]string{"lease", "wait", "k", "2h"}, "say which it is, --for 2h"},
		{[]string{"lease", "release", "k", "--ttl", "1h"}, "lease release takes no flags"},
	} {
		code, out, e := run(t, "", tc.args...)
		if code != exitUsage || out != "" || !strings.Contains(e, tc.want) {
			t.Errorf("%q: code %d, out %q, err %q, want %q", tc.args, code, out, e, tc.want)
		}
	}
}

func TestEditDistance(t *testing.T) {
	for _, tc := range []struct {
		a, b string
		want int
	}{{"take", "take", 0}, {"tkae", "take", 1}, {"relase", "release", 1}, {"lst", "list", 1}, {"", "run", 3}, {"abc", "xyz", 3}} {
		if got := editDistance(tc.a, tc.b); got != tc.want {
			t.Errorf("editDistance(%q, %q) = %d, want %d", tc.a, tc.b, got, tc.want)
		}
	}
}

// A candidate one edit past what a word of its length may be off by is no suggestion: a made-up flag
// gets the list of flags, not whichever real one happens to be next nearest.
func TestClosestStopsAtTheEditsAllowed(t *testing.T) {
	for _, tc := range []struct{ word, candidate string }{{"bogus", "about"}, {"lst", "leaf"}} {
		if got := closest(tc.word, []string{tc.candidate}); len(got) != 0 {
			t.Errorf("closest(%q, %q) = %v, want none", tc.word, tc.candidate, got)
		}
	}
	for _, tc := range []struct{ word, candidate string }{{"abuot", "about"}, {"lst", "list"}, {"abxxt", "about"}} {
		if got := closest(tc.word, []string{tc.candidate}); len(got) != 1 {
			t.Errorf("closest(%q, %q) = %v, want it", tc.word, tc.candidate, got)
		}
	}
}
