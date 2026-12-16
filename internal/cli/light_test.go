package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/baditaflorin/aivoicebus/internal/sound"
)

// lightHome gives the test a HOME of its own, with neither the light nor the taps forced by the environment.
func lightHome(t *testing.T) string {
	t.Helper()
	h := t.TempDir()
	t.Setenv("HOME", h)
	t.Setenv("AIVOICEBUS_LIGHT", "")
	t.Setenv("AIVOICEBUS_SOUND", "")
	return h
}

type lightStatusJSON struct {
	On          bool     `json:"on"`
	Saved       bool     `json:"saved"`
	Keyboard    string   `json:"keyboard"`
	Problem     string   `json:"problem"`
	FollowFocus bool     `json:"follow_focus"`
	Focus       []string `json:"focus"`
	Signature   bool     `json:"signature"`
	Letter      string   `json:"letter"`
	Held        string   `json:"held"`
	LastFlash   *struct {
		At      string  `json:"at"`
		Result  string  `json:"result"`
		Level   float64 `json:"level"`
		Auto    int     `json:"auto"`
		Problem bool    `json:"problem"`
		Says    string  `json:"says"`
	} `json:"last_flash"`
	Events []struct {
		Event   string `json:"event"`
		Pattern string `json:"pattern"`
		Chosen  bool   `json:"chosen"`
		Desc    string `json:"desc"`
	} `json:"events"`
}

func lightJSON(t *testing.T) lightStatusJSON {
	t.Helper()
	code, out, e := run(t, "", "light", "--json")
	var st lightStatusJSON
	if code != 0 || json.Unmarshal([]byte(out), &st) != nil {
		t.Fatalf("light --json: code %d, %q %q", code, out, e)
	}
	return st
}

func TestLightIsOffUntilTheyTurnItOnAndOffAgain(t *testing.T) {
	h := lightHome(t)
	code, out, _ := run(t, "", "light")
	if code != 0 || !strings.Contains(out, "light: off") || !strings.Contains(out, "aivoicebus light on") || !strings.Contains(out, "breathe (default)") {
		t.Fatalf("a fresh machine is dark and says how to change that: %d %q", code, out)
	}
	st := lightJSON(t)
	if st.On || st.Saved || len(st.Events) != len(sound.Events) || !st.FollowFocus || st.Problem == "" {
		t.Fatalf("%+v", st) // with no helper built there is nothing to flash, and it says so
	}
	flashing := map[string]string{}
	for _, e := range st.Events {
		if e.Pattern != "off" {
			flashing[e.Event] = e.Pattern
		}
		if e.Chosen {
			t.Errorf("%s: nothing was chosen yet", e.Event)
		}
	}
	want := map[string]string{"approval": "breathe", "escalated": "twice", "stuck": "swell", "urgent": "flash"}
	if len(flashing) != len(want) {
		t.Fatalf("only what needs the person flashes by default: %v", flashing)
	}
	for e, p := range want {
		if flashing[e] != p {
			t.Errorf("%s flashes %q, want %q", e, flashing[e], p)
		}
	}
	if runtime.GOOS != "darwin" {
		// only a Mac has the private API: turning it on elsewhere is refused with the reason, and nothing is saved
		for _, w := range []string{"on", "toggle", "setup", "test"} {
			if code, _, e := run(t, "", "light", w); code != exitUsage || !strings.Contains(e, "macOS only") {
				t.Fatalf("%s: code %d, %q", w, code, e)
			}
		}
		if lightJSON(t).On {
			t.Fatal("a refused `on` saved nothing")
		}
		if _, err := os.Stat(filepath.Join(h, ".config", "aivoicebus", "light")); err == nil {
			t.Fatal("a refused `on` wrote a file")
		}
	}
	// `on`, `toggle` and `test` on a Mac build the helper and flash the real keyboard: not for a test
	if code, out, _ := run(t, "", "light", "off"); code != 0 || !strings.Contains(out, "light: off") || lightJSON(t).On {
		t.Fatalf("off is always allowed: %d %q", code, out)
	}
}

func TestTheEnvironmentOverridesTheSavedLightSettingAndStatusSaysSo(t *testing.T) {
	lightHome(t)
	t.Setenv("AIVOICEBUS_LIGHT", "1")
	code, out, _ := run(t, "", "light")
	if code != 0 || !strings.Contains(out, "light: on (AIVOICEBUS_LIGHT=1 overrides the saved setting, which is false)") {
		t.Fatalf("%d %q", code, out)
	}
	if st := lightJSON(t); !st.On || st.Saved {
		t.Fatalf("on for this process, off in the file: %+v", st)
	}
	t.Setenv("AIVOICEBUS_LIGHT", "off")
	if code, out, _ := run(t, "", "light", "off"); code != 0 || strings.Contains(out, "note:") {
		t.Fatalf("an override that agrees needs no note: %d %q", code, out)
	}
	t.Setenv("AIVOICEBUS_LIGHT", "1")
	if code, out, _ := run(t, "", "light", "off"); code != 0 || !strings.Contains(out, "note: AIVOICEBUS_LIGHT=1 in this environment overrides the saved setting") {
		t.Fatalf("an override that disagrees is said: %d %q", code, out)
	}
}

func TestLightSetIsCheckedAtOnceAndEveryEventCanBeSilencedChosenAndPutBack(t *testing.T) {
	h := lightHome(t)
	for name, args := range map[string][]string{
		"an unknown event":       {"light", "set", "sneezed", "off"},
		"an unknown pattern":     {"light", "set", "urgent", "klaxon"},
		"a tap pattern":          {"light", "set", "urgent", "buzz"},
		"too few arguments":      {"light", "set", "urgent"},
		"too many arguments":     {"light", "set", "urgent", "flash", "now"},
		"an unknown word":        {"light", "shout"},
		"too many to test":       {"light", "test", "urgent", "flash"},
		"a switch with an extra": {"light", "on", "now"},
		"json on a change":       {"light", "off", "--json"},
		"a path is no pattern":   {"light", "set", "urgent", "/System/Library/Sounds/Pop.aiff"},
	} {
		if code, _, e := run(t, "", args...); code != exitUsage {
			t.Errorf("%s: code %d, %q", name, code, e)
		}
	}
	rowOf := func(event string) (pattern string, chosen bool) {
		for _, r := range lightJSON(t).Events {
			if r.Event == event {
				return r.Pattern, r.Chosen
			}
		}
		t.Fatalf("no row for %s", event)
		return
	}
	if code, out, _ := run(t, "", "light", "set", "urgent", "SWELL"); code != 0 || !strings.Contains(out, "urgent: swell") {
		t.Fatalf("a pattern in any case: %d %q", code, out)
	}
	if p, chosen := rowOf("urgent"); p != "swell" || !chosen {
		t.Fatalf("%q %v", p, chosen)
	}
	if code, out, _ := run(t, "", "light", "set", "task", "blink"); code != 0 || !strings.Contains(out, "task: blink") {
		t.Fatalf("an event that does not flash by default can be given a pattern: %d %q", code, out)
	}
	if p, chosen := rowOf("task"); p != "blink" || !chosen {
		t.Fatalf("%q %v", p, chosen)
	}
	if code, _, _ := run(t, "", "light", "set", "approval", "off"); code != 0 {
		t.Fatal("silencing one event is always allowed")
	}
	if p, _ := rowOf("approval"); p != "off" {
		t.Fatalf("%q", p)
	}
	for event, want := range map[string]string{"urgent": "flash", "task": "off", "approval": "breathe"} {
		if code, out, _ := run(t, "", "light", "set", event, "default"); code != 0 || !strings.Contains(out, event+": "+want) {
			t.Fatalf("default puts the release's own back: %s: %d %q", event, code, out)
		}
		if p, chosen := rowOf(event); p != want || chosen {
			t.Fatalf("%s: %q %v", event, p, chosen)
		}
	}
	if b, err := os.ReadFile(filepath.Join(h, ".config", "aivoicebus", "light")); err != nil || !strings.Contains(string(b), `"on"`) {
		t.Fatalf("the setting is one small file of its own: %q %v", b, err)
	}
	if _, err := os.Stat(filepath.Join(h, ".config", "aivoicebus", "sound")); err == nil {
		t.Fatal("the trackpad's file is not touched")
	}
}

func TestLightTestChecksWhatIsAskedForBeforeItBuildsOrFlashesAnything(t *testing.T) {
	h := lightHome(t)
	for _, arg := range []string{"nonsense", "tick", "off", "default", "/etc/passwd"} { // not a light pattern, not an event
		if code, _, e := run(t, "", "light", "test", arg); code != exitUsage {
			t.Errorf("%q: code %d, %q", arg, code, e)
		} else if runtime.GOOS == "darwin" && !strings.Contains(e, "is not an event") {
			t.Errorf("%q: %q", arg, e)
		}
	}
	if runtime.GOOS == "darwin" {
		if _, err := os.Stat(filepath.Join(h, ".config", "aivoicebus", "bin")); err == nil {
			t.Error("a refused test built the helper")
		}
	}
}

func TestLightListNamesEveryPatternAndEveryEvent(t *testing.T) {
	lightHome(t)
	code, out, _ := run(t, "", "light", "list")
	if code != 0 {
		t.Fatal(code)
	}
	for _, p := range sound.LightPresets() {
		if !strings.Contains(out, p.Name+" ") || !strings.Contains(out, p.Desc) {
			t.Errorf("%s is not listed: %q", p.Name, out)
		}
	}
	for _, e := range sound.Events {
		if !strings.Contains(out, string(e)+" ") {
			t.Errorf("%s is not listed: %q", e, out)
		}
	}
	if !strings.Contains(out, "approval  breathe") || !strings.Contains(out, "sent      off") {
		t.Errorf("the defaults are listed: %q", out)
	}
}

func TestLightIsInHelpAndInTheSoundStatus(t *testing.T) {
	lightHome(t)
	if _, out, _ := run(t, "", "help"); !strings.Contains(out, "light") || !strings.Contains(out, "keyboard backlight") {
		t.Error("help lists the command")
	}
	if _, out, _ := run(t, "", "sound"); !strings.Contains(out, "light: off (`aivoicebus light on`") {
		t.Errorf("`sound` points at the light: %q", out)
	}
	t.Setenv("AIVOICEBUS_LIGHT", "1")
	if _, out, _ := run(t, "", "sound"); !strings.Contains(out, "light: on, the keyboard backlight flashes") {
		t.Errorf("and says when it is on: %q", out)
	}
}

func TestLightStatusSaysWhichFocusModesAreOn(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("only a Mac keeps a Focus state")
	}
	h := lightHome(t)
	dir := filepath.Join(h, "Library", "DoNotDisturb", "DB")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	state := `{"data":[{"storeAssertionRecords":[{"assertionUUID":"A","assertionDetails":{"assertionDetailsModeIdentifier":"com.apple.sleep.sleep-mode"}}]}]}`
	if err := os.WriteFile(filepath.Join(dir, "Assertions.json"), []byte(state), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, out, _ := run(t, "", "light"); !strings.Contains(out, "focus: Sleep is on: flashes are dark until it ends") {
		t.Fatalf("%q", out)
	}
	if code, _, _ := run(t, "", "sound", "focus", "ignore"); code != 0 { // the one setting the taps follow
		t.Fatal(code)
	}
	if _, out, _ := run(t, "", "light"); !strings.Contains(out, "focus: ignored, flashes do not wait for a Focus") || !strings.Contains(out, "Sleep is on now") {
		t.Fatalf("the same setting decides for the light: %q", out)
	}
	if st := lightJSON(t); st.FollowFocus || len(st.Focus) != 1 || st.Focus[0] != "Sleep" {
		t.Fatalf("%+v", st)
	}
}

// `local` is the chatter of sessions of one Mac: the taps make it a faint tick, a flash has no faint. The light says
// so everywhere it can be asked about it, and nothing is saved for it.
func TestLightRefusesLocalAndSaysWhyEverywhere(t *testing.T) {
	h := lightHome(t)
	for name, args := range map[string][]string{
		"a pattern for local": {"light", "set", "local", "flash"},
		"a test of local":     {"light", "test", "local"},
	} {
		code, _, e := run(t, "", args...)
		if code != exitUsage || !strings.Contains(e, "local") || !strings.Contains(e, "no faint") {
			t.Errorf("%s: code %d, %q", name, code, e)
		}
	}
	if b, err := os.ReadFile(filepath.Join(h, ".config", "aivoicebus", "light")); err == nil && strings.Contains(string(b), "local") {
		t.Fatalf("a refused setting was saved: %s", b)
	}
	for _, word := range []string{"off", "default"} { // putting it back to nothing is always allowed
		if code, out, e := run(t, "", "light", "set", "local", word); code != 0 || !strings.Contains(out, "local: off") {
			t.Fatalf("%s: %d %q %q", word, code, out, e)
		}
	}
	for _, e := range lightJSON(t).Events {
		if e.Event == "local" && (e.Pattern != "off" || !strings.Contains(e.Desc, "never flashes")) {
			t.Fatalf("status shows it as never: %+v", e)
		}
	}
	if _, out, _ := run(t, "", "light"); !strings.Contains(out, "never flashes") {
		t.Fatalf("status: %q", out)
	}
	if _, out, _ := run(t, "", "light", "list"); !strings.Contains(out, "local     never") {
		t.Fatalf("list: %q", out)
	}
}

// A flash that did not show, or showed only after auto-brightness was switched off, is said by `light`: the helper
// writes down how each flash went, and the keyboard's own flags say what to expect while macOS holds it off.
func TestLightStatusSaysHowTheLastFlashWentAndWhatToExpectWhileMacOSHoldsTheKeyboardOff(t *testing.T) {
	h := lightHome(t)
	old := lightProbe
	t.Cleanup(func() { lightProbe = old })
	lightProbe = func() (string, error) {
		return "keyboard id=1 builtin=1 level=0.000 auto=1 dimmed=0 suppressed=1 saturated=1 autoctl=1 lid=open", nil
	}
	write := func(line string) {
		t.Helper()
		dir := filepath.Join(h, ".config", "aivoicebus")
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "light.result"), []byte(line+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// no flash yet: no line about one, and the note about the room stands
	_, out, _ := run(t, "", "light")
	if strings.Contains(out, "last flash") || !strings.Contains(out, "note: macOS is holding the keyboard off because the room is bright") {
		t.Fatalf("%q", out)
	}
	at := time.Now().Add(-time.Minute).Unix()
	write(fmt.Sprintf("at=%d result=ignored level=0.000 auto=1 saturated=1", at))
	_, out, _ = run(t, "", "light")
	if !strings.Contains(out, "!! last flash: ") || !strings.Contains(out, "did not show: macOS held the keyboard at 0.000 and took no level with auto-brightness on and with it switched off for the flash") {
		t.Fatalf("a flash that did not show is a problem, in the status: %q", out)
	}
	st := lightJSON(t)
	if st.LastFlash == nil || st.LastFlash.Result != "ignored" || !st.LastFlash.Problem || st.LastFlash.Auto != 1 || !strings.Contains(st.LastFlash.Says, "did not show") || !strings.Contains(st.Held, "room is bright") {
		t.Fatalf("%+v", st)
	}
	write(fmt.Sprintf("at=%d result=shown-auto-off level=0.000 auto=1 saturated=1", at))
	_, out, _ = run(t, "", "light")
	if strings.Contains(out, "!! last flash") || !strings.Contains(out, "last flash: ") || !strings.Contains(out, "switched off for the flash and on again: it showed") {
		t.Fatalf("a flash that showed is no problem: %q", out)
	}
	if st := lightJSON(t); st.LastFlash == nil || st.LastFlash.Problem || st.LastFlash.Result != "shown-auto-off" {
		t.Fatalf("%+v", st)
	}
	// a keyboard macOS is not holding off needs no note, and a file that is not the helper's is no flash
	lightProbe = func() (string, error) {
		return "keyboard id=1 builtin=1 level=0.245 auto=1 dimmed=0 suppressed=0 saturated=0 autoctl=1 lid=open", nil
	}
	write("nonsense")
	_, out, _ = run(t, "", "light")
	if strings.Contains(out, "note: macOS is holding") || strings.Contains(out, "last flash") {
		t.Fatalf("%q", out)
	}
	if st := lightJSON(t); st.Held != "" || st.LastFlash != nil {
		t.Fatalf("%+v", st)
	}
	// no keyboard to ask: no note about one, the problem is the same as ever
	lightProbe = func() (string, error) { return "", errors.New("the lid is closed") }
	if _, out, _ := run(t, "", "light"); !strings.Contains(out, "!! keyboard: the lid is closed") || strings.Contains(out, "note: macOS is holding") {
		t.Fatalf("%q", out)
	}
}

// After a test that needed auto-brightness off to show, the person is told, because the real flashes do the same;
// after a plain one nothing is added, and a result left by an earlier flash is not taken for this test's.
func TestALightTestSaysWhenAutoBrightnessHadToBeSwitchedOffForIt(t *testing.T) {
	h := lightHome(t)
	dir := filepath.Join(h, ".config", "aivoicebus")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	write := func(result string, ago time.Duration) {
		t.Helper()
		line := fmt.Sprintf("at=%d result=%s level=0.000 auto=1 saturated=1\n", time.Now().Add(-ago).Unix(), result)
		if err := os.WriteFile(filepath.Join(dir, "light.result"), []byte(line), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	done := func() string {
		var out strings.Builder
		lightTestDone(Streams{Out: &out, Err: &out})
		return out.String()
	}
	write("shown-auto-off", 2*time.Second)
	if got := done(); !strings.Contains(got, "note: macOS held the keyboard at 0.000 with auto-brightness on and ignored the level") || !strings.Contains(got, "the real flashes do the same, and always put auto-brightness back") {
		t.Fatalf("%q", got)
	}
	write("shown", 2*time.Second)
	if got := done(); strings.Contains(got, "auto-brightness") {
		t.Fatalf("a plain flash says nothing more: %q", got)
	}
	write("shown-auto-off", 10*time.Minute)
	if got := done(); strings.Contains(got, "auto-brightness") {
		t.Fatalf("an old flash is not this test's: %q", got)
	}
}
