package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/baditaflorin/aivoicebus/internal/config"
	"github.com/baditaflorin/aivoicebus/internal/sound"
)

// stillHome is a HOME where nothing can make a real sound, on any machine the tests run on: sounds are forced
// on (so the hooks and `tap` go as far as they can) but the output is the trackpad, and no helper is built
// there. On Linux nothing taps at all.
func stillHome(t *testing.T) string {
	t.Helper()
	h := soundHome(t)
	t.Setenv("AIVOICEBUS_OFF", "")
	t.Chdir(t.TempDir())
	if code, _, e := run(t, "", "sound", "output", "trackpad"); code != 0 {
		t.Fatal(e)
	}
	t.Setenv("AIVOICEBUS_SOUND", "1")
	return h
}

func TestTapPrintsNothingAndNeverFailsTheCaller(t *testing.T) {
	stillHome(t)
	for _, c := range []struct {
		name string
		args []string
	}{
		{"an event", []string{"tap", "approval"}},
		{"another event", []string{"tap", "done"}},
		{"urgent", []string{"tap", "--urgent", "stuck"}},
		{"no event", []string{"tap"}},
		{"an event this release does not know", []string{"tap", "sneezed"}},
		{"a flag it does not know", []string{"tap", "--loud", "approval"}},
		{"sounds off", []string{"tap", "approval"}},
	} {
		name, args := c.name, c.args
		if name == "sounds off" {
			t.Setenv("AIVOICEBUS_SOUND", "0")
		}
		code, out, e := run(t, "", args...)
		if code != 0 || out != "" || e != "" {
			t.Errorf("%s: code %d, stdout %q, stderr %q: a tap in a hook must be silent and exit 0", name, code, out, e)
		}
	}
}

func TestTapSaysWhyNothingHappenedOnlyWhenAsked(t *testing.T) {
	stillHome(t)
	code, out, e := run(t, "", "tap", "--verbose", "approval")
	if code != 0 || e != "" || !strings.HasPrefix(out, "tap approval: ") {
		t.Fatalf("code %d, %q, %q", code, out, e)
	}
	// a machine with no helper (or no Mac at all) is told why
	if !strings.Contains(out, "no tap: ") && !strings.Contains(out, "tapped") {
		t.Fatalf("it says what came of it: %q", out)
	}
	if code, out, _ = run(t, "", "tap", "-v", "sneezed"); code != 0 || !strings.Contains(out, `"sneezed" is not an event`) || !strings.Contains(out, "approval") {
		t.Fatalf("a typo is found with --verbose: %d %q", code, out)
	}
	t.Setenv("AIVOICEBUS_SOUND", "0")
	if code, out, _ = run(t, "", "tap", "--verbose", "done"); code != 0 || !strings.Contains(out, "sounds are off") {
		t.Fatalf("%d %q", code, out)
	}
}

func TestTapAnswersHelpWithItsUsage(t *testing.T) {
	soundHome(t)
	code, out, _ := run(t, "", "tap", "-h")
	if code != 0 || !strings.Contains(out, "usage: aivoicebus tap") || !strings.Contains(out, "--verbose") {
		t.Fatalf("%d %q", code, out)
	}
}

func TestSoundHookPrintsNothingTheAgentCouldReadAndNeverFails(t *testing.T) {
	stillHome(t)
	stdin := `{"session_id":"s1","notification_type":"permission_prompt","stop_hook_active":false}`
	for _, tool := range []string{"claude", "codex", "gemini", "", "nonesuch"} {
		for _, ev := range []string{"prompt", "needs", "done", "bogus", ""} {
			code, out, e := run(t, stdin, "sound", "hook", "--tool", tool, "--event", ev)
			want := ""
			if tool == "codex" || tool == "gemini" {
				want = "{}\n" // those tools read a hook's stdout as JSON: an object with nothing in it
			}
			if code != 0 || out != want || e != "" {
				t.Errorf("%s %s: code %d, stdout %q (want %q), stderr %q", tool, ev, code, out, want, e)
			}
		}
	}
	for _, bad := range []string{"", "not json", "{", "[]"} {
		if code, out, e := run(t, bad, "sound", "hook", "--tool", "claude", "--event", "done"); code != 0 || out != "" || e != "" {
			t.Errorf("stdin %q: %d %q %q", bad, code, out, e)
		}
	}
	if code, out, _ := run(t, stdin, "sound", "hook", "--tool"); code != 0 || out != "" {
		t.Errorf("a flag with no value: %d %q", code, out)
	}
}

func TestSoundHookKeepsTheStartOfATurnAndASessionOfAWorkerOrAnOptedOutProjectKeepsNone(t *testing.T) {
	h := stillHome(t)
	turns := filepath.Join(h, ".config", "aivoicebus", config.TurnsDir)
	prompt := func() { run(t, `{"session_id":"s1"}`, "sound", "hook", "--tool", "claude", "--event", "prompt") }

	t.Setenv("AIVOICEBUS_OFF", "1") // what a worker's run has: the task, not this machine's attention
	prompt()
	if _, err := os.Stat(turns); err == nil {
		t.Fatal("an agent a worker started must not call the person")
	}
	t.Setenv("AIVOICEBUS_OFF", "")

	if err := os.WriteFile(".aivoicebus-off", nil, 0o644); err != nil { // the project opted out of aivoicebus's hooks
		t.Fatal(err)
	}
	prompt()
	if _, err := os.Stat(turns); err == nil {
		t.Fatal("a project that opted out keeps no record")
	}
	if err := os.Remove(".aivoicebus-off"); err != nil {
		t.Fatal(err)
	}

	prompt()
	if es, err := os.ReadDir(turns); err != nil || len(es) != 1 {
		t.Fatalf("the prompt of a session that may tap leaves its start: %v %v", es, err)
	}
	if code, out, e := run(t, `{"session_id":"s1"}`, "sound", "hook", "--tool", "claude", "--event", "prompt", "--verbose"); code != 0 || out != "" || !strings.Contains(e, "sound hook claude prompt: ") {
		t.Fatalf("--verbose talks on stderr, never on stdout: %d %q %q", code, out, e)
	}
}

func TestSoundHooksInstallStatusAndUninstallForTheToolsThere(t *testing.T) {
	h := soundHome(t)
	settings := filepath.Join(h, ".claude", "settings.json")
	if err := os.MkdirAll(filepath.Dir(settings), 0o755); err != nil {
		t.Fatal(err)
	}
	original := `{"hooks":{"Stop":[{"hooks":[{"type":"command","command":"say done"}]}]}}`
	if err := os.WriteFile(settings, []byte(original), 0o644); err != nil {
		t.Fatal(err)
	}

	if code, out, _ := run(t, "", "sound", "hooks"); code != 0 || !strings.Contains(out, "claude  off") || !strings.Contains(out, "codex   not installed") ||
		!strings.Contains(out, "grok    no hook") || !strings.Contains(out, "at least 30s") || !strings.Contains(out, "sounds are off") {
		t.Fatalf("status before: %d %q", code, out)
	}
	code, out, e := run(t, "", "sound", "hooks", "install", "--dry-run")
	if code != 0 || !strings.Contains(out, "would change") || strings.Contains(out, "The agent now taps") {
		t.Fatalf("dry run: %d %q %q", code, out, e)
	}
	if b, _ := os.ReadFile(settings); string(b) != original {
		t.Fatal("a dry run wrote")
	}

	code, out, e = run(t, "", "sound", "hooks", "install", "--after", "2m")
	if code != 0 || !strings.Contains(out, "changed") || !strings.Contains(out, "claude sound hooks") || !strings.Contains(out, "skipped") ||
		!strings.Contains(out, "at least 2m0s") || !strings.Contains(out, "sounds are off, so the hooks do nothing yet") {
		t.Fatalf("install: %d %q %q", code, out, e)
	}
	if got := sound.Load().TurnSecs; got != 120 {
		t.Fatalf("--after is saved with the setting: %d", got)
	}
	if code, out, _ = run(t, "", "sound", "hooks", "status"); code != 0 || !strings.Contains(out, "claude  on: Notification, Stop, UserPromptSubmit in "+settings) || !strings.Contains(out, "at least 2m0s") {
		t.Fatalf("status after: %q", out)
	}
	var st struct {
		Tools []struct{ Tool, State string } `json:"tools"`
		Every bool                           `json:"every_turn"`
		Secs  int                            `json:"turn_secs"`
	}
	if code, out, _ = run(t, "", "sound", "hooks", "--json"); code != 0 || json.Unmarshal([]byte(out), &st) != nil || len(st.Tools) != 3 || st.Tools[0].State != "current" || st.Secs != 120 || st.Every {
		t.Fatalf("json: %d %q", code, out)
	}

	if code, out, e = run(t, "", "sound", "hooks", "uninstall"); code != 0 || !strings.Contains(out, "changed") || !strings.Contains(out, "only the hooks `sound hooks install` wrote") {
		t.Fatalf("uninstall: %d %q %q", code, out, e)
	}
	var doc, orig map[string]any
	b, _ := os.ReadFile(settings)
	if json.Unmarshal(b, &doc) != nil || json.Unmarshal([]byte(original), &orig) != nil || len(doc) != len(orig) || !strings.Contains(string(b), "say done") || strings.Contains(string(b), "sound hook") {
		t.Fatalf("what was there is back: %s", b)
	}
}

func TestSoundHooksRefuseWhatTheyCannotDo(t *testing.T) {
	soundHome(t)
	for name, c := range map[string]struct {
		args []string
		want string
	}{
		"grok":                {[]string{"hooks", "install", "--tools", "grok"}, "Grok Build has no hook"},
		"an unknown tool":     {[]string{"hooks", "install", "--tools", "vim"}, `"vim" is not a tool`},
		"a bad time":          {[]string{"hooks", "install", "--after", "soon"}, `"soon" is not a time`},
		"a time too short":    {[]string{"hooks", "install", "--after", "0s"}, "out of range"},
		"after on uninstall":  {[]string{"hooks", "uninstall", "--after", "1m"}, "usage: aivoicebus sound hooks"},
		"a word it lacks":     {[]string{"hooks", "frobnicate"}, `"frobnicate" is not a command here`},
		"after with no value": {[]string{"hooks", "after", "soon"}, `"soon" is not a time`},
		"after with two":      {[]string{"hooks", "after", "1m", "2m"}, "usage: aivoicebus sound hooks"},
	} {
		code, _, e := run(t, "", append([]string{"sound"}, c.args...)...)
		if code != exitUsage || !strings.Contains(e, c.want) {
			t.Errorf("%s: code %d, %q, want %q", name, code, e, c.want)
		}
	}
	if sound.Load().TurnSecs != 0 {
		t.Fatal("a refused command saves nothing")
	}
}

func TestSoundHooksAfterSetsAndShowsHowLongATurnMustBe(t *testing.T) {
	soundHome(t)
	for _, c := range []struct {
		arg  string
		secs int
		say  string
	}{
		{"", 0, "at least 30s (the default"},
		{"45s", 45, "at least 45s"},
		{"90", 90, "at least 1m30s"},
		{"2m", 120, "at least 2m0s"},
		{"every", sound.EveryTurn, "every turn's end taps `done`, however short"},
		{"default", 0, "at least 30s (the default"},
	} {
		args := []string{"sound", "hooks", "after"}
		if c.arg != "" {
			args = append(args, c.arg)
		}
		code, out, e := run(t, "", args...)
		if code != 0 || !strings.Contains(out, c.say) || sound.Load().TurnSecs != c.secs {
			t.Errorf("after %q: code %d %q %q, saved %d (want %d)", c.arg, code, out, e, sound.Load().TurnSecs, c.secs)
		}
	}
}

// Everything the help lists runs `-h` for completion: none of it may do anything, and `tap` is listed.
func TestTapIsInTheHelp(t *testing.T) {
	soundHome(t)
	if code, out, _ := run(t, "", "help"); code != 0 || !strings.Contains(out, "\n  tap ") && !strings.Contains(out, "tap ") {
		t.Fatalf("%d %q", code, out)
	}
	if code, out, _ := run(t, "", "__complete", "tap", "--"); code != 0 || !strings.Contains(out, "--verbose") || !strings.Contains(out, "--urgent") {
		t.Fatalf("completion offers its flags: %d %q", code, out)
	}
}

// The hooks reach the keyboard light as they reach the trackpad, so a Mac with only the light on has nothing to be
// warned about: `sound hooks` says "do nothing" only when no output is on.
func TestSoundHooksStatusWarnsOnlyWhenNoOutputIsOn(t *testing.T) {
	soundHome(t)
	t.Setenv("AIVOICEBUS_SOUND", "0")
	t.Setenv("AIVOICEBUS_LIGHT", "0")
	if code, out, _ := run(t, "", "sound", "hooks"); code != 0 || !strings.Contains(out, "!! sounds are off, so the hooks do nothing") || !strings.Contains(out, "aivoicebus light on") {
		t.Fatalf("nothing on: %d %q", code, out)
	}
	t.Setenv("AIVOICEBUS_LIGHT", "1")
	if code, out, _ := run(t, "", "sound", "hooks"); code != 0 || strings.Contains(out, "!!") {
		t.Fatalf("the light alone is an output: %d %q", code, out)
	}
	code, out, _ := run(t, "", "sound", "hooks", "status", "--json")
	var st struct {
		Sounds bool `json:"sounds"`
		Light  bool `json:"light"`
	}
	if err := json.Unmarshal([]byte(out), &st); err != nil || code != 0 || st.Sounds || !st.Light {
		t.Fatalf("the JSON says which output is on: %d %q %v", code, out, err)
	}
	if code, out, e := run(t, "", "tap", "--verbose", "done"); code != 0 || e != "" || !strings.Contains(out, "no tap: ") || !strings.Contains(out, "keyboard light has no pattern for done") {
		t.Fatalf("with the light on the reason is the light's, not a flat 'everything is off': %d %q %q", code, out, e)
	}
}
