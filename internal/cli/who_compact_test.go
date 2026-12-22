package cli

import (
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/baditaflorin/aivoicebus/internal/msg"
	"github.com/baditaflorin/aivoicebus/internal/server"
	"github.com/baditaflorin/aivoicebus/internal/store"
	"github.com/baditaflorin/aivoicebus/internal/view"
)

// `who` on a mesh with many sessions is a few lines; every other form is one flag away. The full
// form is what `who` printed by default before, and was 52 000 characters on a real client.
func TestWhoIsAFewLinesWhateverTheRosterHolds(t *testing.T) {
	s, _ := store.Open(t.TempDir(), "n1")
	srv := httptest.NewServer(server.NewHandler(s, "tok"))
	t.Cleanup(srv.Close)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("AIVOICEBUS_URL", srv.URL)
	t.Setenv("AIVOICEBUS_TOKEN", "tok")
	t.Chdir(t.TempDir())
	const machines, each = 5, 40
	for m := range machines {
		for i := range each {
			me := fmt.Sprintf("mach%d/claude.%02d", m, i)
			s.InboxFor(me, false, msg.Labels{"machine": fmt.Sprintf("mach%d", m), "tool": "claude", "model": "claude-opus-5-6",
				"repo": "api", "origin": "someone/api", "branch": "feature/a-branch-name", "caps": "ask+run", "chip": "m4", "product": "mbp"})
			s.NoteTitle(me, "Fix the login redirect")
		}
	}
	session(t, "me/agent", "")
	ask := func(args ...string) string {
		t.Helper()
		code, out, e := run(t, "", append([]string{"who"}, args...)...)
		if code != 0 {
			t.Fatalf("who %v: %d %q", args, code, e)
		}
		return out
	}

	full := ask("--full")
	if n := strings.Count(full, "claude."); n != machines*each || !strings.Contains(full, "origin=someone/api") || !strings.Contains(full, "can: ask run") {
		t.Errorf("--full is every session with its labels and capabilities: %d of %d", n, machines*each)
	}
	for _, args := range [][]string{nil, {"--all"}, {"--within", "3d"}, {"@machine=mach1"}, {"@tool=claude"}} {
		out := ask(args...)
		t.Logf("who %v: %d characters (--full: %d)", args, utf8.RuneCountInString(out), utf8.RuneCountInString(full))
		if n := utf8.RuneCountInString(out); n > view.RosterBudget {
			t.Errorf("who %v is %d characters:\n%s", args, n, out)
		}
	}
	out := ask()
	for m := range machines {
		if !strings.Contains(out, fmt.Sprintf("mach%d %d active/%d: mach%d/claude.", m, each, each, m)) {
			t.Errorf("no row for mach%d:\n%s", m, out)
		}
	}
	if !strings.Contains(out, "who --full") || !strings.Contains(out, `"Fix the login redirect"`) {
		t.Errorf("it says how to see more:\n%s", out)
	}
	one := ask("@machine=mach1")
	if !strings.Contains(one, "40 session(s) seen in the last 24h match @machine=mach1") || !strings.Contains(one, " more\n") || strings.Contains(one, "mach2/") {
		t.Errorf("a selector lists sessions, and counts what did not fit:\n%s", one)
	}
	// a flag after the selector counts, as the hint says it does
	if every := ask("@machine=mach1", "--full"); strings.Count(every, "mach1/claude.") != each {
		t.Errorf("who SELECTOR --full:\n%s", every)
	}
}
