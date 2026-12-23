package cli

import (
	"strings"
	"testing"
)

// A standby that takes what is addressed lets a note to everyone wait in the inbox and wakes for
// what names its machine.
func TestWaitAddressedLeavesPassingNotesInTheInbox(t *testing.T) {
	nodes(t, 1, nil)
	session(t, "mac/claude.aaaa", "")
	for _, args := range [][]string{
		{"--to", "all", "--why", "a test", "moved another service to the new host"},
		{"--to", "all", "--why", "a test", "lap: your disk is nearly full"},
		{"--to", "lap", "the key was rotated"},
	} {
		if code, _, e := run(t, "", append([]string{"send"}, args...)...); code != 0 {
			t.Fatalf("send %v: %d %s", args, code, e)
		}
	}
	session(t, "lap/codex.bbbb", "")
	code, out, e := run(t, "", "wait", "--only", "addressed", "--for", "30s")
	if code != 0 || !strings.Contains(out, "your disk is nearly full") || !strings.Contains(out, "the key was rotated") || strings.Contains(out, "another service") {
		t.Fatalf("wait: %d %q\n%s", code, e, out)
	}
	if _, inbox, _ := run(t, "", "inbox"); !strings.Contains(inbox, "another service") || strings.Contains(inbox, "disk is nearly full") {
		t.Errorf("the passing note is unread, the others are read:\n%s", inbox)
	}
}
