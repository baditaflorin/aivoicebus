package agentcfg

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/baditaflorin/aivoicebus/internal/config"
)

// A settings file as the person has it: another tool's hooks on the very events these hooks use (Stop, a
// notification), the session hooks of setup, and settings that are none of our business.
const personsSettings = `{
  "env": {"EDITOR": "vi"},
  "permissions": {"allow": ["Bash(ls:*)"]},
  "hooks": {
    "SessionStart": [{"hooks": [{"type": "command", "command": "[ -x \"$HOME/.local/bin/aivoicebus\" ] && \"$HOME/.local/bin/aivoicebus\" hook --tool claude || true", "timeout": 5}]}],
    "UserPromptSubmit": [{"hooks": [{"type": "command", "command": "[ -x \"$HOME/.local/bin/aivoicebus\" ] && \"$HOME/.local/bin/aivoicebus\" hook --tool claude --event prompt || true", "timeout": 2}]}],
    "Stop": [{"hooks": [{"type": "command", "command": "python3 /x/fleet_guard.py --agent claude", "timeout": 10}]}],
    "SubagentStop": [{"hooks": [{"type": "command", "command": "python3 /x/fleet_guard.py --agent claude", "timeout": 10}]}],
    "Notification": [{"matcher": "permission_prompt", "hooks": [{"type": "command", "command": "osascript -e 'beep'"}]}]
  }
}`

func claudeHome(t *testing.T, settings string) (string, string) {
	t.Helper()
	home := t.TempDir()
	path := filepath.Join(home, ".claude", "settings.json")
	if settings != "" {
		write(t, path, settings)
	} else {
		os.MkdirAll(filepath.Dir(path), 0o755)
	}
	return home, path
}

func jsonOf(t *testing.T, path string) map[string]any {
	t.Helper()
	var doc map[string]any
	if err := json.Unmarshal([]byte(read(t, path)), &doc); err != nil {
		t.Fatalf("%s is not valid JSON: %v", path, err)
	}
	return doc
}

func backups(t *testing.T, path string) []string {
	t.Helper()
	m, _ := filepath.Glob(path + ".bak-aivoicebus-*")
	return m
}

func commandsOf(doc map[string]any, event string) []string {
	hooks, _ := doc["hooks"].(map[string]any)
	entries, _ := hooks[event].([]any)
	var out []string
	for _, e := range entries {
		for _, h := range hooksOf(e) {
			out = append(out, commandOf(h))
		}
	}
	return out
}

func TestInstallingTheSoundHooksAddsThemNextToEveryOtherHook(t *testing.T) {
	home, path := claudeHome(t, personsSettings)
	before := jsonOf(t, path)

	steps, err := InstallSoundHooks(SoundHookOptions{Home: home, Tools: []string{"claude"}})
	if err != nil || statusOf(steps, "claude sound hooks") != Changed {
		t.Fatalf("%v %v", steps, err)
	}
	doc := jsonOf(t, path)
	for event, moment := range map[string]string{"Notification": "needs", "Stop": "done", "UserPromptSubmit": "prompt"} {
		var ours []string
		for _, c := range commandsOf(doc, event) {
			if strings.Contains(c, " sound hook ") {
				ours = append(ours, c)
			}
		}
		want := `[ -x "$HOME/.local/bin/aivoicebus" ] && "$HOME/.local/bin/aivoicebus" sound hook --tool claude --event ` + moment + ` || true`
		if len(ours) != 1 || ours[0] != want {
			t.Errorf("%s: want exactly %q, got %q", event, want, ours)
		}
	}
	// what was there is still there, in order, and the hooks that were never ours are untouched
	if c := commandsOf(doc, "Stop"); len(c) != 2 || !strings.Contains(c[0], "fleet_guard") {
		t.Errorf("another tool's Stop hook keeps its place: %q", c)
	}
	if c := commandsOf(doc, "Notification"); len(c) != 2 || c[0] != "osascript -e 'beep'" {
		t.Errorf("the person's own notification hook stays: %q", c)
	}
	if !reflect.DeepEqual(commandsOf(doc, "SubagentStop"), commandsOf(before, "SubagentStop")) {
		t.Error("SubagentStop is not hooked: a subagent must not chime")
	}
	if _, ok := doc["hooks"].(map[string]any)["SubagentStop"]; !ok {
		t.Error("SubagentStop vanished")
	}
	if !reflect.DeepEqual(doc["env"], before["env"]) || !reflect.DeepEqual(doc["permissions"], before["permissions"]) {
		t.Error("settings that are not hooks must stay as they were")
	}
	// the session hooks are neither duplicated nor touched
	if c := commandsOf(doc, "UserPromptSubmit"); len(c) != 2 || !strings.Contains(c[0], "hook --tool claude --event prompt") {
		t.Errorf("the session prompt hook stays, and ours is one more: %q", c)
	}
	if len(backups(t, path)) != 1 {
		t.Errorf("one copy of the file as it was: %v", backups(t, path))
	}
	if b := backups(t, path)[0]; !reflect.DeepEqual(jsonOf(t, b), before) {
		t.Error("the copy must be the file as it was")
	}
}

func TestInstallingTwiceChangesNothingTheSecondTime(t *testing.T) {
	home, path := claudeHome(t, personsSettings)
	if _, err := InstallSoundHooks(SoundHookOptions{Home: home, Tools: []string{"claude"}}); err != nil {
		t.Fatal(err)
	}
	first := read(t, path)
	time.Sleep(1100 * time.Millisecond) // a backup is named by the second: a second write would show as a second file
	steps, err := InstallSoundHooks(SoundHookOptions{Home: home, Tools: []string{"claude"}})
	if err != nil || statusOf(steps, "claude sound hooks") != OK {
		t.Fatalf("already there: %v %v", steps, err)
	}
	if read(t, path) != first || len(backups(t, path)) != 1 {
		t.Fatalf("a second install must not write or copy anything: %v", backups(t, path))
	}
}

func TestUninstallingRemovesExactlyWhatInstallingAdded(t *testing.T) {
	home, path := claudeHome(t, personsSettings)
	before := jsonOf(t, path)
	if _, err := InstallSoundHooks(SoundHookOptions{Home: home}); err != nil {
		t.Fatal(err)
	}
	if reflect.DeepEqual(jsonOf(t, path), before) {
		t.Fatal("install changed nothing")
	}
	steps, err := RemoveSoundHooks(SoundHookOptions{Home: home})
	if err != nil || statusOf(steps, "claude sound hooks") != Changed {
		t.Fatalf("%v %v", steps, err)
	}
	if got := jsonOf(t, path); !reflect.DeepEqual(got, before) {
		t.Fatalf("not the file as it was:\n got %v\nwant %v", got, before)
	}
	steps, _ = RemoveSoundHooks(SoundHookOptions{Home: home})
	if statusOf(steps, "claude sound hooks") != OK {
		t.Fatalf("a second removal has nothing to do: %v", steps)
	}
}

func TestUninstallingLeavesAHookThatSharesOurEntry(t *testing.T) {
	doc := `{"hooks":{"Stop":[{"hooks":[
		{"type":"command","command":"say done"},
		{"type":"command","command":"[ -x \"$HOME/.local/bin/aivoicebus\" ] && \"$HOME/.local/bin/aivoicebus\" sound hook --tool claude --event done || true","timeout":3}]}]}}`
	home, path := claudeHome(t, doc)
	if _, err := RemoveSoundHooks(SoundHookOptions{Home: home}); err != nil {
		t.Fatal(err)
	}
	if c := commandsOf(jsonOf(t, path), "Stop"); len(c) != 1 || c[0] != "say done" {
		t.Fatalf("the person's hook stays: %q", c)
	}
}

func TestInstallingOnAMachineWithNoSettingsFileMakesOneAndUninstallEmptiesIt(t *testing.T) {
	home, path := claudeHome(t, "")
	if _, err := InstallSoundHooks(SoundHookOptions{Home: home, Tools: []string{"claude"}}); err != nil {
		t.Fatal(err)
	}
	if len(commandsOf(jsonOf(t, path), "Stop")) != 1 {
		t.Fatal("hooks written")
	}
	if len(backups(t, path)) != 0 {
		t.Fatal("there was nothing to copy")
	}
	if _, err := RemoveSoundHooks(SoundHookOptions{Home: home, Tools: []string{"claude"}}); err != nil {
		t.Fatal(err)
	}
	if doc := jsonOf(t, path); len(doc) != 0 {
		t.Fatalf("no trace of hooks is left: %v", doc)
	}
}

func TestAToolThatIsNotInstalledIsSkippedAndNothingIsMadeForIt(t *testing.T) {
	home := t.TempDir() // none of the tools
	steps, err := InstallSoundHooks(SoundHookOptions{Home: home})
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range SoundHookTools {
		if statusOf(steps, tool+" sound hooks") != Skipped {
			t.Errorf("%s: %v", tool, steps)
		}
	}
	if es, _ := os.ReadDir(home); len(es) != 0 {
		t.Fatalf("a tool that is not there gets no directory: %v", es)
	}
}

func TestASettingsFileThatIsNotJSONIsLeftAlone(t *testing.T) {
	home, path := claudeHome(t, `{"hooks": [oops`)
	steps, err := InstallSoundHooks(SoundHookOptions{Home: home, Tools: []string{"claude"}})
	if err == nil || statusOf(steps, "claude sound hooks") != Failed || read(t, path) != `{"hooks": [oops` {
		t.Fatalf("%v %v %q", steps, err, read(t, path))
	}
	if steps, err = RemoveSoundHooks(SoundHookOptions{Home: home, Tools: []string{"claude"}}); err == nil || statusOf(steps, "claude sound hooks") != Failed {
		t.Fatalf("removal refuses it too: %v %v", steps, err)
	}
	if len(backups(t, path)) != 0 {
		t.Fatal("nothing was rewritten, so nothing was copied")
	}
}

func TestADryRunWritesNothing(t *testing.T) {
	home, path := claudeHome(t, personsSettings)
	steps, err := InstallSoundHooks(SoundHookOptions{Home: home, DryRun: true})
	if err != nil || statusOf(steps, "claude sound hooks") != Changed {
		t.Fatalf("it says what it would change: %v %v", steps, err)
	}
	if read(t, path) != personsSettings || len(backups(t, path)) != 0 {
		t.Fatal("a dry run wrote")
	}
	if _, err := os.Stat(filepath.Join(home, ".codex")); err == nil {
		t.Fatal("a dry run made a directory")
	}
}

func TestOnlyTheToolsAskedForAreChanged(t *testing.T) {
	home, path := claudeHome(t, personsSettings)
	os.MkdirAll(filepath.Join(home, ".codex"), 0o755)
	if _, err := InstallSoundHooks(SoundHookOptions{Home: home, Tools: []string{"codex"}}); err != nil {
		t.Fatal(err)
	}
	if read(t, path) != personsSettings {
		t.Fatal("claude was not asked for")
	}
	if _, err := os.Stat(filepath.Join(home, ".codex", "hooks.json")); err != nil {
		t.Fatal(err)
	}
}

func TestEachToolGetsTheEventsItReallyHas(t *testing.T) {
	home := t.TempDir()
	for _, d := range []string{".claude", ".codex", ".gemini"} {
		os.MkdirAll(filepath.Join(home, d), 0o755)
	}
	steps, err := InstallSoundHooks(SoundHookOptions{Home: home})
	if err != nil {
		t.Fatal(err)
	}
	if d := stepOf(steps, "codex sound hooks").Detail; !strings.Contains(d, "trust-codex") {
		t.Errorf("Codex runs nothing it was not trusted with, and the install says so: %q", d)
	}
	for tool, want := range map[string][]string{
		"claude": {"Notification", "Stop", "UserPromptSubmit"},
		"codex":  {"PermissionRequest", "Stop", "UserPromptSubmit"},
		"gemini": {"Notification", "AfterAgent", "BeforeAgent"},
	} {
		file := map[string]string{"claude": ".claude/settings.json", "codex": ".codex/hooks.json", "gemini": ".gemini/settings.json"}[tool]
		hooks, _ := jsonOf(t, filepath.Join(home, file))["hooks"].(map[string]any)
		if len(hooks) != len(want) {
			t.Errorf("%s: hooks on %v, want %v", tool, keys(hooks), want)
		}
		for _, ev := range want {
			if _, ok := hooks[ev]; !ok {
				t.Errorf("%s: no %s", tool, ev)
			}
		}
	}
	// Gemini CLI counts a timeout in milliseconds and shows a hook by its name; the others count seconds
	g := jsonOf(t, filepath.Join(home, ".gemini/settings.json"))["hooks"].(map[string]any)["AfterAgent"].([]any)[0].(map[string]any)["hooks"].([]any)[0].(map[string]any)
	if g["timeout"].(float64) != SoundHookTimeout*1000 || g["name"] != "aivoicebus-sound-done" {
		t.Errorf("gemini: %v", g)
	}
	c := jsonOf(t, filepath.Join(home, ".claude/settings.json"))["hooks"].(map[string]any)["Stop"].([]any)[0].(map[string]any)["hooks"].([]any)[0].(map[string]any)
	if c["timeout"].(float64) != SoundHookTimeout {
		t.Errorf("claude: %v", c)
	}
}

func keys(m map[string]any) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	return out
}

func TestSetupAndTheSoundHooksLeaveEachOthersHooksAlone(t *testing.T) {
	home, path := claudeHome(t, "")
	if _, err := InstallSoundHooks(SoundHookOptions{Home: home, Tools: []string{"claude"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := Setup(Options{Home: home, URL: testURL, Tools: []string{"claude"}}); err != nil {
		t.Fatal(err)
	}
	doc := jsonOf(t, path)
	prompt := commandsOf(doc, "UserPromptSubmit")
	if len(prompt) != 2 {
		t.Fatalf("setup keeps its one prompt hook and must not take ours for a copy of it: %q", prompt)
	}
	sound := 0
	for _, c := range prompt {
		if strings.Contains(c, " sound hook ") {
			sound++
		}
	}
	if sound != 1 || hookStatus(doc) != "current" {
		t.Fatalf("one sound hook, and setup's own are current: %d %s", sound, hookStatus(doc))
	}
	// and the other way round: removing the sound hooks leaves what setup wrote
	if _, err := RemoveSoundHooks(SoundHookOptions{Home: home, Tools: []string{"claude"}}); err != nil {
		t.Fatal(err)
	}
	doc = jsonOf(t, path)
	if hookStatus(doc) != "current" || specsStatus(doc, questionHookSpecs) != "current" || len(commandsOf(doc, "UserPromptSubmit")) != 1 || len(commandsOf(doc, "SessionStart")) != 2 {
		t.Fatalf("setup's hooks survive: %v", doc["hooks"])
	}
	if len(commandsOf(doc, "Stop")) != 1 || len(commandsOf(doc, "Notification")) != 0 { // the one Stop hook left is a question hook
		t.Fatalf("ours are gone: %v", doc["hooks"])
	}
}

func TestUninstallRemovesTheSoundHooksAndTheirRecordsToo(t *testing.T) {
	home, path := claudeHome(t, personsSettings)
	if _, err := InstallSoundHooks(SoundHookOptions{Home: home}); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	config.NoteTurnStart("claude\x00s", time.Now())
	config.ClaimGap("agent-done", time.Second, time.Now())
	dir := Paths{home}.ConfigDir()
	if _, err := os.Stat(filepath.Join(dir, config.TurnsDir)); err != nil {
		t.Fatal(err)
	}

	steps, err := Uninstall(RemoveOptions{Home: home})
	if err != nil {
		t.Fatal(err)
	}
	doc := jsonOf(t, path)
	for _, e := range []string{"SessionStart", "UserPromptSubmit", "Stop", "Notification", "SubagentStop"} {
		for _, c := range commandsOf(doc, e) {
			if strings.Contains(c, "aivoicebus") {
				t.Errorf("%s still has %q", e, c)
			}
		}
	}
	if c := commandsOf(doc, "Stop"); len(c) != 1 || !strings.Contains(c[0], "fleet_guard") {
		t.Errorf("another tool's Stop hook stays: %q", c)
	}
	if c := commandsOf(doc, "Notification"); len(c) != 1 || c[0] != "osascript -e 'beep'" {
		t.Errorf("the person's notification hook stays: %q", c)
	}
	if _, err := os.Stat(filepath.Join(dir, config.TurnsDir)); err == nil {
		t.Error("the turn records are removed")
	}
	if g, _ := filepath.Glob(filepath.Join(dir, config.GapPrefix+"*")); len(g) != 0 {
		t.Errorf("the tap records are removed: %v", g)
	}
	_ = steps
}

func TestTheStatusSaysCurrentMissingOrStale(t *testing.T) {
	home, path := claudeHome(t, personsSettings)
	status := func() SoundHookState {
		return SoundHooksStatus(SoundHookOptions{Home: home, Tools: []string{"claude"}})[0]
	}
	if s := status(); s.State != "missing" {
		t.Fatalf("setup's own session hooks are not these: %+v", s)
	}
	if _, err := InstallSoundHooks(SoundHookOptions{Home: home, Tools: []string{"claude"}}); err != nil {
		t.Fatal(err)
	}
	if s := status(); s.State != "current" || len(s.Events) != 3 {
		t.Fatalf("%+v", s)
	}
	// a hand edit (a slower timeout), and a missing event, are not "current"
	write(t, path, strings.Replace(read(t, path), `"timeout": 3`, `"timeout": 9`, 1))
	if s := status(); s.State != "stale" {
		t.Fatalf("an edited hook: %+v", s)
	}
	if _, err := InstallSoundHooks(SoundHookOptions{Home: home, Tools: []string{"claude"}}); err != nil {
		t.Fatal(err)
	}
	if s := status(); s.State != "current" {
		t.Fatalf("install repairs it: %+v", s)
	}
	doc := jsonOf(t, path)
	delete(doc["hooks"].(map[string]any), "Notification")
	b, _ := json.Marshal(doc)
	write(t, path, string(b))
	if s := status(); s.State != "stale" {
		t.Fatalf("a missing event: %+v", s)
	}
	write(t, path, `{`)
	if s := status(); s.State != "unreadable" {
		t.Fatalf("%+v", s)
	}
	if s := SoundHooksStatus(SoundHookOptions{Home: t.TempDir(), Tools: []string{"gemini"}})[0]; s.State != "no-tool" {
		t.Fatalf("%+v", s)
	}
}

func TestCodexDoesNotRunTheSoundHooksUntilTheyAreTrusted(t *testing.T) {
	home := t.TempDir()
	os.MkdirAll(filepath.Join(home, ".codex"), 0o755)
	// setup's session hooks, already trusted by the person
	if _, err := Setup(Options{Home: home, URL: testURL, Tools: []string{"codex"}}); err != nil {
		t.Fatal(err)
	}
	hs, _ := CodexHooks(home)
	var trust strings.Builder
	for _, h := range hs {
		trust.WriteString("[hooks.state.\"" + h.Key + "\"]\ntrusted_hash = \"sha256:x\"\n\n")
	}
	write(t, filepath.Join(home, ".codex", "config.toml"), trust.String())

	if _, err := InstallSoundHooks(SoundHookOptions{Home: home, Tools: []string{"codex"}}); err != nil {
		t.Fatal(err)
	}
	st := SoundHooksStatus(SoundHookOptions{Home: home, Tools: []string{"codex"}})[0]
	if st.State != "current" || !strings.Contains(st.Detail, "Stop") || !strings.Contains(st.Detail, "PermissionRequest") || !strings.Contains(st.Detail, "trust-codex") {
		t.Fatalf("what is not trusted is named: %+v", st)
	}
	var sound []CodexHook
	hs, _ = CodexHooks(home)
	for _, h := range hs {
		if h.Sound {
			sound = append(sound, h)
		} else if !h.Trusted {
			t.Errorf("the session hooks were trusted before: %+v", h)
		}
	}
	if len(sound) != 3 {
		t.Fatalf("three sound hooks seen: %+v", sound)
	}
	for _, h := range sound {
		if h.Trusted {
			t.Errorf("%+v", h)
		}
		if !strings.Contains(h.Key, ":permission_request:0:0") && !strings.Contains(h.Key, ":stop:0:0") && !strings.Contains(h.Key, ":user_prompt_submit:1:0") {
			t.Errorf("Codex keys a hook by event, group and handler: %s", h.Key)
		}
	}
	// the person trusts them in Codex: it records each key
	for _, h := range sound {
		trust.WriteString("[hooks.state.\"" + h.Key + "\"]\ntrusted_hash = \"sha256:y\"\n\n")
	}
	write(t, filepath.Join(home, ".codex", "config.toml"), trust.String())
	if st = SoundHooksStatus(SoundHookOptions{Home: home, Tools: []string{"codex"}})[0]; st.Detail != "Codex trusts them" {
		t.Fatalf("%+v", st)
	}
}

func TestEveryCommandWeWriteEndsInTrueSoTheAgentsTurnNeverFails(t *testing.T) {
	for _, tg := range soundTargets {
		for _, sp := range tg.specs {
			if !strings.HasSuffix(sp.command, " || true") || !strings.HasPrefix(sp.command, `[ -x "$HOME/.local/bin/aivoicebus" ] && `) || !sp.sound || !isSoundHook(map[string]any{"command": sp.command}) {
				t.Errorf("%s %s: %q", tg.tool, sp.event, sp.command)
			}
			if isSessionHook(map[string]any{"command": sp.command}) {
				t.Errorf("a sound hook must never look like a session hook: %q", sp.command)
			}
		}
	}
	for _, sp := range hookSpecs {
		if isSoundHook(map[string]any{"command": sp.command}) {
			t.Errorf("a session hook must never look like a sound hook: %q", sp.command)
		}
	}
}
