package cli

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/baditaflorin/aivoicebus/internal/client"
	"github.com/baditaflorin/aivoicebus/internal/msg"
	"github.com/baditaflorin/aivoicebus/internal/version"
)

func releaseIs(t *testing.T, v string) {
	t.Helper()
	old := version.Release
	version.Release = v
	t.Cleanup(func() { version.Release = old })
}

func sentMsgs(t *testing.T, id string) []msg.Message {
	t.Helper()
	c, err := client.FromEnv()
	if err != nil {
		t.Fatal(err)
	}
	ms, err := c.Thread(id)
	if err != nil || len(ms) == 0 {
		t.Fatalf("thread %s: %v %v", id, ms, err)
	}
	return ms
}

// task --install writes what it asks, the condition and a key in one, and a later one about the same tool
// replaces it.
func TestTaskInstallWritesTextAndConditionTogether(t *testing.T) {
	mesh(t)
	present(t, sa)
	t.Setenv("AIVOICEBUS_ME", boss)

	code, out, e := run(t, "", "task", "lap", "--install", "gh", "2.50.0")
	if code != 0 {
		t.Fatalf("%d %s", code, e)
	}
	first, _ := sentID(t, out)
	if got := sentMsgs(t, first)[0].Body; got != "Install or update gh to 2.50.0 or newer.\n[done-when: tool:gh>=2.50.0]\n[key: install:gh]" {
		t.Errorf("body: %q", got)
	}
	if strings.Contains(e, "hint:") || strings.Contains(e, "not a built-in") {
		t.Errorf("nothing to say: %q", e)
	}

	code, out, e = run(t, "", "task", "lap", "the new api needs it", "--install", "gh", "2.60")
	if code != 0 {
		t.Fatalf("%d %s", code, e)
	}
	second, _ := sentID(t, out)
	if got := sentMsgs(t, second)[0].Body; got != "the new api needs it\nInstall or update gh to 2.60 or newer.\n[done-when: tool:gh>=2.60]\n[key: install:gh]" {
		t.Errorf("body with words of the sender's: %q", got)
	}
	if got := inboxIDs(t, "lap/claude.new1"); strings.Contains(got, first) || !strings.Contains(got, second) {
		t.Errorf("the later one replaces the earlier: %q", got)
	}

	t.Setenv("AIVOICEBUS_ME", boss)
	if _, _, e := run(t, "", "task", "lap", "--install", "mytool", "1.0"); !strings.Contains(e, "mytool is not a built-in check") {
		t.Errorf("an unlisted tool: %q", e)
	}
	for _, bad := range [][]string{{"--install", "gh"}, {"--install", "gh", "latest"}, {"--install", "gh", "2.5", "--done-when", "hook:claude"}} {
		code, out, e := run(t, "", append([]string{"task", "lap"}, bad...)...)
		if code != exitUsage || strings.Contains(out, "sent") {
			t.Errorf("%q: %d %q %q", bad, code, out, e)
		}
	}
}

// A task that reads as an upgrade gets a hint naming the flags, and is sent as written: a hint, not a block.
func TestTaskHintsAConditionForAnInstall(t *testing.T) {
	mesh(t)
	present(t, sa)
	t.Setenv("AIVOICEBUS_ME", boss)
	code, out, e := run(t, "", "task", "lap", "upgrade gh to 2.50.0")
	if code != 0 || !strings.Contains(e, "--install gh 2.50.0") {
		t.Fatalf("%d %q", code, e)
	}
	id, _ := sentID(t, out)
	if got := sentMsgs(t, id)[0].Body; got != "upgrade gh to 2.50.0" {
		t.Errorf("sent as written: %q", got)
	}
	for _, args := range [][]string{{"run the tests"}, {"upgrade gh to 2.50.0", "--done-when", "tool:gh>=2.50.0"}} {
		if _, _, e := run(t, "", append([]string{"task", "lap"}, args...)...); strings.Contains(e, "hint:") {
			t.Errorf("%q: %q", args, e)
		}
	}
}

// desired set keeps one record a thing, desired compares this machine, the setter's session included, and the
// records are no mail: not in an inbox, a queue or a wait.
func TestDesiredListsAndIsNoMail(t *testing.T) {
	mesh(t)
	releaseIs(t, "0.30.0")
	present(t, sa)
	t.Setenv("AIVOICEBUS_ME", boss)
	for _, args := range [][]string{{"aivoicebus", "999.0.0"}, {"aivoicebus", "0.20.0", "--why", "for the new flags"}, {"hook:claude"}} {
		if code, out, e := run(t, "", append([]string{"desired", "set"}, args...)...); code != 0 || !strings.Contains(out, "nothing is installed") {
			t.Fatalf("set %q: %d %q %q", args, code, out, e)
		}
	}
	for _, me := range []string{boss, sa} {
		t.Setenv("AIVOICEBUS_ME", me)
		code, out, e := run(t, "", "desired", "--json")
		var items []desiredItem
		if err := json.Unmarshal([]byte(out), &items); code != 0 || err != nil {
			t.Fatalf("%s: %d %v %q %q", me, code, err, out, e)
		}
		var got []string
		for _, it := range items {
			got = append(got, it.Condition+" "+it.Status+" "+it.SetBy+" "+it.Why)
		}
		if strings.Join(got, "|") != "release>=0.20.0 ok "+boss+" for the new flags|hook:claude missing "+boss+" " { // by what they are about
			t.Errorf("%s: %q", me, got)
		}
	}
	if got := inboxIDs(t, "lap/claude.new9"); got != "[]" && got != "" && got != "null" {
		t.Errorf("a record is listed as mail: %q", got)
	}
	t.Setenv("AIVOICEBUS_ME", "lap/claude.new8")
	if code, out, _ := run(t, "", "wait", "--for", "1s"); code != exitTimeout {
		t.Errorf("a record woke a wait: %d %q", code, out)
	}
	for _, bad := range [][]string{{"file:~/a b"}, {"exec:id"}, {"gh"}, {"hook:claude", "--on", "@repo=x"}, {"hook:claude", "--on", "lap/claude"}} {
		if code, _, e := run(t, "", append([]string{"desired", "set"}, bad...)...); code != exitUsage {
			t.Errorf("%q: %d %q", bad, code, e)
		}
	}
}

// A task already done on the machine that reads it is closed there: no queue lists it and no wait returns it.
func TestAnAlreadyDoneTaskIsInNoQueueOrWait(t *testing.T) {
	mesh(t)
	releaseIs(t, "0.30.0")
	present(t, sa)
	present(t, sb)
	t.Setenv("AIVOICEBUS_ME", boss)
	code, out, e := run(t, "", "task", "lap", "--install", "aivoicebus", "0.20.0")
	if code != 0 {
		t.Fatalf("%d %s", code, e)
	}
	id, _ := sentID(t, out)

	t.Setenv("AIVOICEBUS_ME", sa)
	if code, out, _ := run(t, "", "wait", "--for", "1s"); code != exitTimeout {
		t.Errorf("a wait was given a done task: %d %q", code, out)
	}
	t.Setenv("AIVOICEBUS_ME", sb)
	if _, out, _ := run(t, "", "queue"); strings.Contains(out, id) {
		t.Errorf("queued: %q", out)
	}
	ms := sentMsgs(t, id)
	var told int
	for _, m := range ms {
		if m.Kind == msg.KindProgress && strings.HasPrefix(m.Body, msg.DoneMetTag) {
			told++
		}
	}
	if told != 1 {
		t.Errorf("its sender is told once: %+v", ms)
	}
}
