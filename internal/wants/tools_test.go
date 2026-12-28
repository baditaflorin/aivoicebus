package wants

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/baditaflorin/aivoicebus/internal/agentcfg"
	"github.com/baditaflorin/aivoicebus/internal/msg"
)

// toolHome is a machine of its own: a home, a PATH with only dir on it, and no time limit that a loaded
// build host could hit.
func toolHome(t *testing.T) (home, dir string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("shell scripts")
	}
	home, dir = t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("PATH", dir)
	old, dirs := probeMax, machineDirs
	probeMax = time.Minute
	// the machine of the test: not the build host's own directories
	machineDirs = func(home string) []string { return []string{filepath.Join(home, ".local", "bin"), dir} }
	t.Cleanup(func() { probeMax, machineDirs = old, dirs })
	return home, dir
}

// fakeTool is a tool that prints says and notes each run, with its arguments, in the file it returns.
func fakeTool(t *testing.T, dir, name, says string) (ran string) {
	t.Helper()
	ran = filepath.Join(t.TempDir(), "ran")
	script := "#!/bin/sh\necho \"$*\" >> '" + ran + "'\necho '" + says + "'\n"
	if err := os.WriteFile(filepath.Join(dir, name), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return ran
}

func runs(ran string) string {
	b, _ := os.ReadFile(ran)
	return string(b)
}

func met(t *testing.T, s string) bool { return LocalWithin(time.Minute).Met(cond(t, s)) }

func TestAToolConditionRunsOnlyWhatThisMachineListed(t *testing.T) {
	home, dir := toolHome(t)
	ran := fakeTool(t, dir, "mytool", "mytool 2.40.0")
	if met(t, "tool:mytool>=1.0") || runs(ran) != "" {
		t.Fatalf("a tool nobody listed was run: %q", runs(ran))
	}
	cfg := filepath.Join(home, ".config", "aivoicebus")
	if err := os.MkdirAll(cfg, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cfg, "tools"), []byte("# mine\n/bin/sh\nmytool # the one\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := AddedTools(cfg); len(got) != 1 || got[0] != "mytool" {
		t.Errorf("a path is no name: %q", got)
	}
	if !met(t, "tool:mytool>=2.40") || met(t, "tool:mytool>=2.41") {
		t.Error("2.40.0 is at least 2.40 and not 2.41")
	}
	if got := runs(ran); got != "--version\n" {
		t.Errorf("run once, with --version, and remembered: %q", got)
	}
	// the file changed (an upgrade): asked again
	fakeTool(t, dir, "mytool", "mytool 3.0.0 now")
	if !met(t, "tool:mytool>=3") {
		t.Error("the new version is not seen")
	}
}

func TestTheBuiltInToolsAreAskedTheirOwnWay(t *testing.T) {
	_, dir := toolHome(t)
	gh := fakeTool(t, dir, "gh", "gh version 2.50.1 (2024-05-01)")
	golang := fakeTool(t, dir, "go", "go version go1.25.1 linux/amd64")
	if !met(t, "tool:gh>=2.50") || !met(t, "tool:go>=1.25") || met(t, "tool:node>=1") {
		t.Error("gh and go are there, node is not")
	}
	if runs(gh) != "--version\n" || runs(golang) != "version\n" {
		t.Errorf("%q %q", runs(gh), runs(golang))
	}
}

func TestAHookOfAProbeBudgetOfNothingRunsNoTool(t *testing.T) {
	_, dir := toolHome(t)
	ran := fakeTool(t, dir, "gh", "gh version 9.0.0")
	if LocalWithin(0).Met(cond(t, "tool:gh>=1")) || runs(ran) != "" {
		t.Error("what there is no time for is not known, and not met")
	}
}

func TestVersionsInWhatToolsPrint(t *testing.T) {
	for out, want := range map[string]string{
		"git version 2.39.3 (Apple Git-146)": "2.39.3", "v20.11.0": "20.11.0", "Python 3.13.0rc1": "3.13.0rc1", "jq-1.7.1": "1.7.1",
		"Docker version 24.0.7, build afdd53b": "24.0.7", "2.1.0 (Claude Code)": "2.1.0", "usage: x": "",
		"ShellCheck - shell script analysis tool\nversion: 0.9.0": "0.9.0",
	} {
		if got := versionIn(out); got != want {
			t.Errorf("%q: %q, want %q", out, got, want)
		}
	}
	for _, c := range []struct {
		have, want string
		ok         bool
	}{{"2.50.0", "2.50", true}, {"2.50", "2.50.0", true}, {"2.9.0", "2.10", false}, {"3.0", "2.99", true}, {"1.2.0-rc1", "1.2.0", false}, {"1.2.1-rc1", "1.2.0", true}, {"", "0", false}} {
		if got := atLeast(c.have, c.want); got != c.ok {
			t.Errorf("%q at least %q: %v", c.have, c.want, got)
		}
	}
}

func TestHookConditionReadsTheToolsOwnFile(t *testing.T) {
	home, _ := toolHome(t)
	if met(t, "hook:claude") {
		t.Fatal("nothing is installed")
	}
	p := agentcfg.Paths{Home: home}
	write := func(command string, events ...string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(p.Settings()), 0o700); err != nil {
			t.Fatal(err)
		}
		entry := `[{"hooks":[{"type":"command","command":"` + strings.ReplaceAll(command, `"`, `\"`) + `"}]}]`
		doc := make([]string, len(events))
		for i, e := range events {
			doc[i] = `"` + e + `":` + entry
		}
		if err := os.WriteFile(p.Settings(), []byte(`{"hooks":{`+strings.Join(doc, ",")+`}}`), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(agentcfg.HookCommand, "SessionStart")
	if !met(t, "hook:claude") || met(t, "hook:codex") || met(t, "hook:claude-question") {
		t.Error("the session-start hook of Claude Code, and no other")
	}
	question := "aivoicebus question-hook --tool claude"
	for _, partial := range [][]string{{"PreToolUse"}, {"PreToolUse", "Stop"}, {"Stop", "SessionStart"}} {
		write(question, partial...)
		if met(t, "hook:claude-question") {
			t.Errorf("the question hook is three entries, not %v", partial)
		}
	}
	write(question, "PreToolUse", "Stop", "SessionStart")
	if !met(t, "hook:claude-question") || met(t, "hook:claude") {
		t.Error("the question hook")
	}
}

// Each machine compares itself with the records: the latest about a thing counts, a tool it may not check is not
// called missing, and nothing lapsed counts.
func TestDesiredComparesTheLatestRecordOfEachThing(t *testing.T) {
	now := time.Now()
	gone := now.Add(-time.Minute)
	record := func(id, cond string, age time.Duration) msg.Message {
		return msg.Message{ID: id, From: "a/claude", At: now.Add(-age), Body: msg.DesiredTag + " " + cond}
	}
	lapsed := record("5", "hook:codex", time.Hour)
	lapsed.Exp = &gone
	ms := []msg.Message{
		record("2", "tool:gh>=2.50", time.Minute), record("1", "tool:gh>=9.0", time.Hour), record("3", "tool:mytool>=1", time.Hour),
		record("4", "release>=0.1.0", time.Hour), lapsed, {ID: "6", Body: "a plain note", At: now},
	}
	e := Env{Release: "0.30.0", Tool: func(name string) Tool { return Tool{Listed: name == "gh", Version: "2.40.0"} }}
	var got []string
	for _, w := range Desired(e, ms, now) {
		got = append(got, w.Msg.ID+" "+w.Cond.String()+" "+map[bool]string{true: "ok", false: "no"}[w.Met]+map[bool]string{true: " unchecked", false: ""}[w.Unchecked]+" "+w.Found)
	}
	want := []string{"4 release>=0.1.0 ok ", "2 tool:gh>=2.50 no 2.40.0", "3 tool:mytool>=1 no unchecked "}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("%q", got)
	}
}
