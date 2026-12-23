package agentcfg

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/baditaflorin/aivoicebus/internal/config"
)

// TestTheHookStartsTheProgramOnlyWhenThereIsSomethingForIt runs the installed command as the tools do, with a
// stand-in for the program that writes down each time it is started.
func TestTheHookStartsTheProgramOnlyWhenThereIsSomethingForIt(t *testing.T) {
	const alive, dead = "alive", "dead"
	type files map[string]string // under ~/.config/aivoicebus
	known := func(pid string, more ...string) files {
		f := files{"deliver": "on\n", "deliver.d/abcd1234.json": "{}", "deliver.d/codex.json": "{}"}
		switch pid {
		case alive:
			f["deliver.d/pid"] = strconv.Itoa(os.Getpid()) + "\n"
		case dead:
			f["deliver.d/pid"] = "999999\n"
		}
		for _, m := range more {
			f["deliver.d/"+m] = "{}"
		}
		return f
	}
	for _, c := range []struct {
		name    string
		tool    string
		turnEnd bool
		files   files
		env     string
		want    string // what the program was started with
	}{
		{"the setting is off", "claude", false, files{"deliver.d/abcd1234.now": "{}"}, "", ""},
		{"the setting is off at the end of a turn", "claude", true, files{"deliver.d/abcd1234.turn": "{}"}, "", ""},
		{"nothing waits", "claude", false, known(alive), "", ""},
		{"something waits", "claude", false, known(alive, "abcd1234.now"), "", "hook --tool claude --event tool"},
		{"something waits for another session", "claude", false, known(alive, "ffff0000.now"), "", ""},
		{"something waits for the end of the turn", "claude", false, known(alive, "abcd1234.turn"), "", ""},
		{"a session not known yet", "claude", false, files{"deliver": "shadow\n", "deliver.d/pid": strconv.Itoa(os.Getpid())}, "", "hook --tool claude --event tool"},
		{"no watcher ran yet", "claude", false, known(""), "", "hook --tool claude --event tool"},
		{"the watcher died", "claude", false, known(dead), "", "hook --tool claude --event tool"},
		{"the turn ends and nothing waits", "claude", true, known(alive, "abcd1234.now"), "", ""},
		{"the turn ends and something waits", "claude", true, known(alive, "abcd1234.turn"), "", "hook --tool claude --event turn"},
		{"aivoicebus is off for this session", "claude", false, known(alive, "abcd1234.now"), "AIVOICEBUS_OFF=1", ""},
		{"Codex, something waits for one of its sessions", "codex", false, known(alive, "codex.now"), "", "hook --tool codex --event tool"},
		{"Codex, nothing waits", "codex", true, known(alive), "", ""},
	} {
		home := t.TempDir()
		for name, text := range c.files {
			p := filepath.Join(home, ".config", "aivoicebus", name)
			_ = os.MkdirAll(filepath.Dir(p), 0o700)
			if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		bin := filepath.Join(home, ".local", "bin")
		_ = os.MkdirAll(bin, 0o755)
		if err := os.WriteFile(filepath.Join(bin, "aivoicebus"), []byte("#!/bin/sh\necho \"$@\"\necho trouble >&2\nexit 3\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command("/bin/sh", "-c", DeliverHookCommand(c.tool, c.turnEnd))
		cmd.Dir = home
		cmd.Env = []string{"HOME=" + home, "PATH=/usr/bin:/bin", "CLAUDE_CODE_SESSION_ID=abcd1234", c.env}
		cmd.Stdin = strings.NewReader(strings.Repeat("x", 1<<20))
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Errorf("%s: a hook must exit 0: %v", c.name, err)
		}
		if got := strings.TrimSpace(string(out)); got != c.want {
			t.Errorf("%s: started %q, want %q", c.name, got, c.want)
		}
	}
	// and with no program at all it is as silent
	home := t.TempDir()
	_ = os.MkdirAll(filepath.Join(home, ".config", "aivoicebus"), 0o700)
	_ = os.WriteFile(filepath.Join(home, ".config", "aivoicebus", "deliver"), []byte("on"), 0o600)
	cmd := exec.Command("/bin/sh", "-c", DeliverHookCommand("claude", false))
	cmd.Dir, cmd.Env = home, []string{"HOME=" + home}
	if out, err := cmd.CombinedOutput(); err != nil || len(out) != 0 {
		t.Errorf("no program: %v %q", err, out)
	}
}

func TestDeliverHooksComeAndGoAndLeaveTheRestAlone(t *testing.T) {
	home := t.TempDir()
	for _, d := range []string{".claude", ".codex", ".config/aivoicebus"} {
		if err := os.MkdirAll(filepath.Join(home, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	guard := `{"hooks":{"PostToolUse":[{"matcher":"Bash","hooks":[{"type":"command","command":"guard.py","timeout":10}]}],"Stop":[{"hooks":[{"type":"command","command":"guard.py"}]}]},"model":"x"}`
	settings := filepath.Join(home, ".claude", "settings.json")
	if err := os.WriteFile(settings, []byte(guard), 0o600); err != nil {
		t.Fatal(err)
	}
	o := SoundHookOptions{Home: home, Tools: []string{"claude"}}
	read := func() string { b, _ := os.ReadFile(settings); return string(b) }
	if _, err := Setup(Options{Home: home, URL: "http://127.0.0.1:1", Tools: []string{"claude"}}); err != nil {
		t.Fatal(err)
	}
	if st := DeliverHooksStatus(home); st["claude"] != "missing" {
		t.Fatalf("setup adds no delivery hooks: %v", st)
	}
	before := read()
	if _, err := InstallSoundHooks(o); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if _, err := InstallDeliverHooks(o); err != nil {
			t.Fatal(err)
		}
	}
	if st := DeliverHooksStatus(home); st["claude"] != "current" || st["codex"] != "missing" {
		t.Fatalf("installed for Claude Code only: %v", st)
	}
	if hookStatus(settingsDoc(t, home)) != "current" || SoundHooksStatus(o)[0].State != "current" {
		t.Error("the session hooks and the taps must still be recognised")
	}
	if n := strings.Count(read(), "--event tool"); n != 1 {
		t.Errorf("%d hooks after a tool call", n)
	}

	// An older form is replaced by setup, once the setting is on.
	stale := strings.Replace(read(), `; exit 0"`, `"`, 1)
	if err := os.WriteFile(settings, []byte(stale), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".config/aivoicebus/deliver"), []byte(config.DeliverShadow), 0o600); err != nil {
		t.Fatal(err)
	}
	if DeliverHooksStatus(home)["claude"] != "stale" {
		t.Error("a changed command is stale")
	}
	if _, err := Setup(Options{Home: home, Tools: []string{"claude"}}); err != nil {
		t.Fatal(err)
	}
	if DeliverHooksStatus(home)["claude"] != "current" {
		t.Error("setup brings it up to date")
	}

	if _, err := RemoveSoundHooks(o); err != nil {
		t.Fatal(err)
	}
	if DeliverHooksStatus(home)["claude"] != "current" {
		t.Error("taking the taps out must leave the delivery hooks")
	}
	if _, err := RemoveDeliverHooks(o); err != nil {
		t.Fatal(err)
	}
	if got := read(); got != before {
		t.Errorf("after removing them the file is not what it was:\n%s\nwant\n%s", got, before)
	}
}
