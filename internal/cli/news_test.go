package cli

import (
	"strings"
	"testing"
)

func TestNewsShowsWhatStandsAndSendSaysHowToReplaceANote(t *testing.T) {
	nodes(t, 1, nil)
	session(t, "mac/claude.aaaa", "")
	hint := "--key SUBJECT replaces your earlier note"
	send := func(args ...string) string {
		t.Helper()
		code, out, e := run(t, "", append([]string{"send", "--to", "all", "--why", "everyone waits for it"}, args...)...)
		if code != 0 {
			t.Fatalf("send %v: %d %s", args, code, e)
		}
		return out + e
	}
	send("the first step is done, on to the second")
	send("the second step is done, on to the third")
	if got := send("the third step is done, on to the fourth"); !strings.Contains(got, hint) || !strings.Contains(got, "you sent 2 or more") {
		t.Errorf("a third note to everyone with no key is not told:\n%s", got)
	}
	if got := send("--key", "move", "moving: 3 of 9 services"); strings.Contains(got, hint) {
		t.Errorf("a keyed note was told:\n%s", got)
	}
	send("--key", "move", "moving: 9 of 9 services")

	session(t, "lap/codex.bbbb", "")
	code, out, e := run(t, "", "news")
	if code != 0 || !strings.Contains(out, "9 of 9 services") || strings.Contains(out, "3 of 9") ||
		!strings.Contains(out, "(+2 earlier from it)") || !strings.Contains(out, "4 announcement(s) stand, on 2 subject(s)") {
		t.Fatalf("news: %d %q\n%s", code, e, out)
	}
	if _, inbox, _ := run(t, "", "inbox"); !strings.Contains(inbox, "9 of 9 services") {
		t.Errorf("news marked something read:\n%s", inbox)
	}
	if code, _, _ := run(t, "", "news", "extra"); code != exitUsage {
		t.Errorf("an argument: %d", code)
	}
}
