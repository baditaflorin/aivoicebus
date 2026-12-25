package agentcfg

import (
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/baditaflorin/aivoicebus/internal/person/persontest"
)

const questionCommand = `[ -x "$HOME/.local/bin/aivoicebus" ] || exit 0; exec "$HOME/.local/bin/aivoicebus" question-hook --tool claude`

// byHand is the three hooks as docs/passkey-answers.md told a person to add them.
const byHand = `{"hooks": {"PreToolUse": [{"matcher": "AskUserQuestion|mcp__ccd_turn__wrap_up",
  "hooks": [{"type": "command", "command": "aivoicebus question-hook --tool claude", "timeout": 30000}]}],
 "Stop": [{
  "hooks": [{"type": "command", "command": "aivoicebus question-hook --tool claude", "timeout": 30000, "asyncRewake": true}]}],
 "SessionStart": [{"matcher": "resume",
  "hooks": [{"type": "command", "command": "aivoicebus question-hook --tool claude", "timeout": 30000, "asyncRewake": true}]}]}}`

// enrol gives the home a passkey, as `person passkey trust` leaves it.
func enrol(t *testing.T, home string) {
	t.Helper()
	t.Setenv("HOME", home)
	persontest.New(t).EnrolPasskey(t, "phone")
}

// questionEntries is every question hook of an event, as its matcher and its fields.
func questionEntries(doc map[string]any, event string) []map[string]any {
	hooks, _ := doc["hooks"].(map[string]any)
	entries, _ := hooks[event].([]any)
	var out []map[string]any
	for _, e := range entries {
		for _, h := range hooksOf(e) {
			if !isQuestionHook(h) {
				continue
			}
			got := map[string]any{}
			for k, v := range h.(map[string]any) {
				got[k] = v
			}
			if m, ok := e.(map[string]any)["matcher"]; ok {
				got["matcher"] = m
			}
			out = append(out, got)
		}
	}
	return out
}

func wantQuestionHooks(t *testing.T, path string) {
	t.Helper()
	doc := jsonOf(t, path)
	for event, want := range map[string]map[string]any{
		"PreToolUse":   {"matcher": "AskUserQuestion|mcp__ccd_turn__wrap_up", "type": "command", "command": questionCommand, "timeout": float64(30000)},
		"Stop":         {"type": "command", "command": questionCommand, "timeout": float64(30000), "asyncRewake": true},
		"SessionStart": {"matcher": "resume", "type": "command", "command": questionCommand, "timeout": float64(30000), "asyncRewake": true},
	} {
		if got := questionEntries(doc, event); len(got) != 1 || !reflect.DeepEqual(got[0], want) {
			t.Errorf("%s: want exactly %v, got %v", event, want, got)
		}
	}
}

func TestSetupAddsNoQuestionHookWithoutAPasskey(t *testing.T) {
	home, path := claudeHome(t, personsSettings)
	t.Setenv("HOME", home)
	steps, err := Setup(Options{Home: home, URL: testURL})
	if err != nil {
		t.Fatal(err)
	}
	if got := statusOf(steps, "claude question hooks"); got != "<absent>" {
		t.Errorf("step %q", got)
	}
	if strings.Contains(read(t, path), "question-hook") {
		t.Errorf("a question hook without a passkey: %s", read(t, path))
	}
	if got := levelOf(Doctor(DoctorOptions{Home: home}), "claude question hooks"); got != "<absent>" {
		t.Errorf("doctor: %q", got)
	}
}

func TestSetupAddsTheQuestionHooksWhereAPasskeyIsEnrolled(t *testing.T) {
	home, path := claudeHome(t, personsSettings)
	before := jsonOf(t, path)
	enrol(t, home)
	if got := levelOf(Doctor(DoctorOptions{Home: home}), "claude question hooks"); got != LevelWarn {
		t.Errorf("doctor before setup: %q", got)
	}
	// a dry run says it would, and writes nothing
	steps, err := Setup(Options{Home: home, URL: testURL, DryRun: true})
	if err != nil || statusOf(steps, "claude question hooks") != Changed || !reflect.DeepEqual(jsonOf(t, path), before) {
		t.Fatalf("dry run: %v %v", steps, err)
	}

	steps, err = Setup(Options{Home: home, URL: testURL})
	if err != nil || statusOf(steps, "claude question hooks") != Changed {
		t.Fatalf("%v %v", steps, err)
	}
	// the session hooks were current: they are not reported as changed
	if got := statusOf(steps, "claude hook"); got != OK {
		t.Errorf("claude hook: %q", got)
	}
	wantQuestionHooks(t, path)
	doc := jsonOf(t, path)
	if c := commandsOf(doc, "SessionStart"); len(c) != 2 || !strings.Contains(c[0], "hook --tool claude || true") {
		t.Errorf("the session hook stays beside ours: %q", c)
	}
	if c := commandsOf(doc, "Stop"); len(c) != 2 || !strings.Contains(c[0], "fleet_guard") {
		t.Errorf("another tool's Stop hook keeps its place: %q", c)
	}
	if b := backups(t, path); len(b) != 1 || !reflect.DeepEqual(jsonOf(t, b[0]), before) {
		t.Errorf("one copy, of the file as it was: %v", b)
	}
	if got := levelOf(Doctor(DoctorOptions{Home: home}), "claude question hooks"); got != LevelOK {
		t.Errorf("doctor after setup: %q", got)
	}
	// again: nothing to do
	was := read(t, path)
	steps, err = Setup(Options{Home: home, URL: testURL})
	if err != nil || statusOf(steps, "claude question hooks") != OK || statusOf(steps, "claude hook") != OK || read(t, path) != was {
		t.Errorf("not idempotent: %v %v", steps, err)
	}
}

func TestQuestionHooksAddedByHandAreNotDuplicated(t *testing.T) {
	home, path := claudeHome(t, byHand)
	enrol(t, home)
	if _, err := Setup(Options{Home: home, URL: testURL}); err != nil {
		t.Fatal(err)
	}
	wantQuestionHooks(t, path)
}

// The session hook and the question hook share SessionStart: setup once took the second for an old form of the
// first and removed it.
func TestSetupKeepsAHandAddedQuestionHookWithoutAPasskey(t *testing.T) {
	home, path := claudeHome(t, byHand)
	t.Setenv("HOME", home)
	before := jsonOf(t, path)
	if _, err := Setup(Options{Home: home, URL: testURL}); err != nil {
		t.Fatal(err)
	}
	doc := jsonOf(t, path)
	for _, event := range []string{"PreToolUse", "Stop", "SessionStart"} {
		if got, want := questionEntries(doc, event), questionEntries(before, event); !reflect.DeepEqual(got, want) {
			t.Errorf("%s: %v, want it as it was: %v", event, got, want)
		}
	}
	if c := commandsOf(doc, "SessionStart"); !slices.Contains(c, HookCommand) {
		t.Errorf("the session hook is added beside it: %q", c)
	}
	if got := levelOf(Doctor(DoctorOptions{Home: home}), "claude hook"); got != LevelOK {
		t.Errorf("doctor: the session hooks are current: %q", got)
	}
}

// The state of a Mac that had only the first hook, and one under a matcher that never fires.
func TestDoctorNamesTheQuestionHookThatIsMissing(t *testing.T) {
	home, path := claudeHome(t, `{"hooks": {
  "PreToolUse": [{"matcher": "AskUserQuestion|mcp__ccd_turn__wrap_up", "hooks": [{"type": "command", "command": "[ -x \"$HOME/.local/bin/aivoicebus\" ] || exit 0; exec \"$HOME/.local/bin/aivoicebus\" question-hook --tool claude", "timeout": 30000}]}],
  "SessionStart": [{"matcher": "startup", "hooks": [{"type": "command", "command": "[ -x \"$HOME/.local/bin/aivoicebus\" ] || exit 0; exec \"$HOME/.local/bin/aivoicebus\" question-hook --tool claude", "timeout": 30000, "asyncRewake": true}]}]}}`)
	enrol(t, home)
	var found string
	for _, c := range Doctor(DoctorOptions{Home: home}) {
		if c.Name == "claude question hooks" {
			found = c.Level + ": " + c.Detail
		}
	}
	if !strings.HasPrefix(found, LevelWarn) || !strings.Contains(found, "missing on Stop and not as setup writes it on SessionStart:") {
		t.Errorf("%q", found)
	}
	if _, err := Setup(Options{Home: home, URL: testURL}); err != nil {
		t.Fatal(err)
	}
	wantQuestionHooks(t, path)
}

func TestUninstallRemovesTheQuestionHooks(t *testing.T) {
	for name, settings := range map[string]string{"added by setup": personsSettings, "added by hand": byHand} {
		t.Run(name, func(t *testing.T) {
			home, path := claudeHome(t, settings)
			if name == "added by setup" {
				enrol(t, home)
				if _, err := Setup(Options{Home: home, URL: testURL}); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := Uninstall(RemoveOptions{Home: home}); err != nil {
				t.Fatal(err)
			}
			if got := read(t, path); strings.Contains(got, "aivoicebus") {
				t.Errorf("left behind: %s", got)
			}
		})
	}
}

// The command is run by a shell: the program must take that shell's place, and its exit status 2, which wakes
// a session, must come out.
func TestTheQuestionHookCommandPassesOnTheWakeAndTheParent(t *testing.T) {
	home := t.TempDir()
	seen := filepath.Join(home, "seen")
	write(t, filepath.Join(home, ".local", "bin", "aivoicebus"), "#!/bin/sh\necho \"$PPID $*\" > \""+seen+"\"\nexit 2\n")
	if err := os.Chmod(filepath.Join(home, ".local", "bin", "aivoicebus"), 0o755); err != nil {
		t.Fatal(err)
	}
	run := func(h string) (int, error) {
		c := exec.Command("/bin/sh", "-c", QuestionHookCommand)
		c.Env = append(os.Environ(), "HOME="+h)
		err := c.Run()
		if c.ProcessState == nil {
			return -1, err
		}
		return c.ProcessState.ExitCode(), nil
	}
	if code, err := run(home); code != 2 || err != nil {
		t.Fatalf("exit %d %v, want 2", code, err)
	}
	if got, want := read(t, seen), strconv.Itoa(os.Getpid())+" question-hook --tool claude\n"; got != want {
		t.Errorf("parent and arguments %q, want %q", got, want)
	}
	if code, err := run(t.TempDir()); code != 0 || err != nil {
		t.Errorf("without the program: exit %d %v, want a silent 0", code, err)
	}
}
