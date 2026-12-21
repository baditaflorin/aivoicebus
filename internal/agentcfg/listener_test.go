package agentcfg

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestTheListenerAgentIsAPlainLaunchdAgentThatRunsListenAndNothingElse(t *testing.T) {
	text := ListenerAgent("/Users/x/.local/bin/aivoicebus", "/Users/x/Library/Logs/aivoicebus-listen.log")
	for _, want := range []string{
		"<string>" + ListenerLabel + "</string>",
		"<string>/Users/x/.local/bin/aivoicebus</string>\n    <string>listen</string>", // the installed binary, which `update` keeps current, and one word
		"<key>RunAtLoad</key>\n  <true/>",
		"<key>SuccessfulExit</key>\n    <false/>", // restarted when it fails (an update, a crash), not when it was stopped
		"<key>ThrottleInterval</key>",
		"<key>LowPriorityIO</key>",
		"<key>StandardOutPath</key>\n  <string>/Users/x/Library/Logs/aivoicebus-listen.log</string>",
		listenerMarker,
	} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %q in:\n%s", want, text)
		}
	}
	// no credential, no node address and no message text can be in it: the listener reads those where the hooks do
	for _, leak := range []string{"AIVOICEBUS_URL", "AIVOICEBUS_TOKEN", "AIVOICEBUS_HOST"} {
		if strings.Contains(text, leak) {
			t.Errorf("%q is in the agent's file", leak)
		}
	}
	if !IsListenerAgent(text) {
		t.Fatal("it recognises its own file")
	}
	for _, other := range []string{"", "<plist><dict><key>Label</key><string>" + ListenerLabel + "</string></dict></plist>", "# written by aivoicebus listen install\n"} {
		if IsListenerAgent(other) {
			t.Errorf("not its file: %q", other)
		}
	}
	// a path with markup in it cannot break the file open
	if got := ListenerAgent("/a/<b>&c", "/log"); strings.Contains(got, "<b>") || !strings.Contains(got, "&lt;b&gt;&amp;c") {
		t.Errorf("%s", got)
	}
}

func TestSetupNeverInstallsTheListener(t *testing.T) {
	home := t.TempDir()
	skip := func(string, bool) (string, string) { return Skipped, "" }
	for _, tools := range [][]string{nil, {ListenerTool}, {"claude", ForwarderTool}} {
		if _, err := Setup(Options{Home: home, URL: testURL, Tools: tools, ClaudeMCP: skip}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := os.Stat(filepath.Join(home, "Library")); err == nil {
		t.Fatal("setup wrote under ~/Library: the listener is opt-in")
	}
}

func TestUninstallRemovesTheListenerAgentStopsItFirstAndLeavesOneThatIsNotItsOwn(t *testing.T) {
	home := t.TempDir()
	p := Paths{home}
	write(t, p.ListenerPlist(), ListenerAgent(p.Binary(), p.ListenerLog()))
	stopped := 0
	opts := RemoveOptions{Home: home, ListenerStop: func() {
		stopped++
		if _, err := os.Stat(p.ListenerPlist()); err != nil {
			t.Error("it is stopped while its file is still there: launchd needs it to be")
		}
	}}

	dry := opts
	dry.DryRun = true
	steps, err := Uninstall(dry)
	if err != nil {
		t.Fatal(err)
	}
	if s := stepOf(steps, "listener"); s.Status != Changed || !strings.Contains(s.Detail, p.ListenerPlist()) {
		t.Fatalf("a dry run says it would: %+v", steps)
	}
	if _, err := os.Stat(p.ListenerPlist()); err != nil || stopped != 0 {
		t.Fatal("and does nothing")
	}

	steps, err = Uninstall(opts)
	if err != nil {
		t.Fatal(err)
	}
	if s := stepOf(steps, "listener"); s.Status != Changed {
		t.Fatalf("%+v", steps)
	}
	if _, err := os.Stat(p.ListenerPlist()); err == nil || stopped != 1 {
		t.Fatalf("removed, and stopped once: %d", stopped)
	}
	// again: nothing to say, nothing to stop
	steps, err = Uninstall(opts)
	if err != nil || stepOf(steps, "listener").Name != "" || stopped != 1 {
		t.Fatalf("idempotent: %+v %v %d", steps, err, stopped)
	}

	// --purge goes through the same step, before the config directory is deleted
	write(t, p.ListenerPlist(), ListenerAgent(p.Binary(), p.ListenerLog()))
	purge := opts
	purge.Purge = true
	if _, err := Uninstall(purge); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(p.ListenerPlist()); err == nil || stopped != 2 {
		t.Fatalf("--purge removes it too: %d", stopped)
	}

	// a file of the same name that the person made is not the listener's to remove
	mine := "<plist>mine</plist>\n"
	write(t, p.ListenerPlist(), mine)
	steps, _ = Uninstall(opts)
	if stepOf(steps, "listener").Name != "" || read(t, p.ListenerPlist()) != mine || stopped != 2 {
		t.Fatalf("left alone: %+v", steps)
	}

	// a tool list that does not name it leaves it alone; naming it removes it
	write(t, p.ListenerPlist(), ListenerAgent(p.Binary(), p.ListenerLog()))
	if _, err := Uninstall(RemoveOptions{Home: home, Tools: []string{"claude"}, ListenerStop: opts.ListenerStop}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(p.ListenerPlist()); err != nil {
		t.Fatal("--tools claude is only about claude")
	}
	if _, err := Uninstall(RemoveOptions{Home: home, Tools: []string{ListenerTool}, ListenerStop: opts.ListenerStop}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(p.ListenerPlist()); err == nil {
		t.Fatal("--tools listen removes it")
	}
}
