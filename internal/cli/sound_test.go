package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/baditaflorin/aivoicebus/internal/config"
	"github.com/baditaflorin/aivoicebus/internal/sound"
)

// soundHome gives the test a HOME of its own, with taps not forced either way by the environment.
func soundHome(t *testing.T) string {
	t.Helper()
	h := t.TempDir()
	t.Setenv("HOME", h)
	t.Setenv("AIVOICEBUS_SOUND", "")
	return h
}

type soundStatusJSON struct {
	On          bool     `json:"on"`
	Saved       bool     `json:"saved"`
	Level       float64  `json:"level"`
	Output      string   `json:"output"`
	FollowFocus bool     `json:"follow_focus"`
	Focus       []string `json:"focus"`
	Voices      bool     `json:"voices"`
	Voice       struct {
		Machine string  `json:"machine"`
		Voice   string  `json:"voice"`
		Pitch   float64 `json:"pitch"`
	} `json:"voice"`
	Events []soundEventJSON `json:"events"`
}

type soundEventJSON struct {
	Event   string `json:"event"`
	Pattern string `json:"pattern"`
	Chosen  bool   `json:"chosen"`
}

func soundJSON(t *testing.T) soundStatusJSON {
	t.Helper()
	code, out, e := run(t, "", "sound", "--json")
	var st soundStatusJSON
	if code != 0 || json.Unmarshal([]byte(out), &st) != nil {
		t.Fatalf("sound --json: code %d, %q %q", code, out, e)
	}
	return st
}

// soundRow is the row of event name in a `sound --json` status: found by its name, never by its place in the list.
func soundRow(t *testing.T, st soundStatusJSON, name string) soundEventJSON {
	t.Helper()
	for _, e := range st.Events {
		if e.Event == name {
			return e
		}
	}
	t.Fatalf("no row for %s in %+v", name, st.Events)
	return soundEventJSON{}
}

func TestSoundIsOffUntilTheyTurnItOnAndOffAgain(t *testing.T) {
	soundHome(t)
	code, out, _ := run(t, "", "sound")
	if code != 0 || !strings.Contains(out, "sounds: off") || !strings.Contains(out, "aivoicebus sound on") || !strings.Contains(out, "double (default)") {
		t.Fatalf("a fresh machine is still and says how to change that: %d %q", code, out)
	}
	if st := soundJSON(t); st.On || st.Level != 0.8 || len(st.Events) != len(sound.Events) || st.Events[0].Event != "sent" || st.Events[1].Event != "received" || st.Events[2].Event != "retracted" {
		t.Fatalf("%+v", st)
	}
	if runtime.GOOS != "darwin" {
		// only a Mac has the motor: turning it on elsewhere is refused with the reason, and nothing is saved
		for _, w := range []string{"on", "toggle", "setup", "test"} {
			if code, _, e := run(t, "", "sound", w); code != exitUsage || !strings.Contains(e, "macOS only") {
				t.Fatalf("%s: code %d, %q", w, code, e)
			}
		}
		if soundJSON(t).On {
			t.Fatal("a refused `on` saved nothing")
		}
	}
	// `on`, `toggle` and `test` on a Mac build the helper and tap the real trackpad: not for a test
	if code, out, _ := run(t, "", "sound", "off"); code != 0 || !strings.Contains(out, "sounds: off") || soundJSON(t).On {
		t.Fatalf("off is always allowed: %d %q", code, out)
	}
}

func TestTheEnvironmentOverridesTheSavedSettingAndStatusSaysSo(t *testing.T) {
	soundHome(t)
	t.Setenv("AIVOICEBUS_SOUND", "1")
	code, out, _ := run(t, "", "sound")
	if code != 0 || !strings.Contains(out, "sounds: on (AIVOICEBUS_SOUND=1 overrides the saved setting, which is false)") {
		t.Fatalf("%d %q", code, out)
	}
	if st := soundJSON(t); !st.On || st.Saved {
		t.Fatalf("on for this process, off in the file: %+v", st)
	}
	t.Setenv("AIVOICEBUS_SOUND", "off")
	if code, out, _ := run(t, "", "sound", "off"); code != 0 || strings.Contains(out, "note:") {
		t.Fatalf("an override that agrees needs no note: %d %q", code, out)
	}
}

func TestSoundSetAndLevelAreCheckedAtOnce(t *testing.T) {
	h := soundHome(t)
	for name, args := range map[string][]string{
		"an unknown event":     {"sound", "set", "sneezed", "off"},
		"an unknown pattern":   {"sound", "set", "sent", "klaxon"},
		"too few arguments":    {"sound", "set", "sent"},
		"a level of nought":    {"sound", "level", "0"},
		"a level too high":     {"sound", "level", "3"},
		"not a number":         {"sound", "level", "loud"},
		"an unknown word":      {"sound", "shout"},
		"too many to test":     {"sound", "test", "sent", "tick"},
		"the old volume":       {"sound", "volume", "50%"},
		"a path is no pattern": {"sound", "set", "sent", "/System/Library/Sounds/Pop.aiff"},
	} {
		if code, _, e := run(t, "", args...); code != exitUsage {
			t.Errorf("%s: code %d, %q", name, code, e)
		}
	}
	if code, out, _ := run(t, "", "sound", "set", "retracted", "THUD"); code != 0 || !strings.Contains(out, "retracted: thud") {
		t.Fatalf("a pattern in any case: %d %q", code, out)
	}
	if st := soundJSON(t); st.Events[2].Pattern != "thud" || !st.Events[2].Chosen || st.Events[0].Pattern != "tick" || st.Events[0].Chosen {
		t.Fatalf("%+v", st)
	}
	if code, _, _ := run(t, "", "sound", "set", "retracted", "off"); code != 0 || soundJSON(t).Events[2].Pattern != "off" {
		t.Fatal("silencing one event is always allowed")
	}
	if code, _, _ := run(t, "", "sound", "set", "retracted", "default"); code != 0 || soundJSON(t).Events[2].Pattern != "fall" || soundJSON(t).Events[2].Chosen {
		t.Fatal("default puts the release's own pattern back")
	}
	if code, out, _ := run(t, "", "sound", "level", "50%"); code != 0 || !strings.Contains(out, "0.50") || soundJSON(t).Level != 0.5 {
		t.Fatalf("a percentage is a level: %d %q", code, out)
	}
	if code, out, _ := run(t, "", "sound", "level", "default"); code != 0 || !strings.Contains(out, "default") || soundJSON(t).Level != 0.8 {
		t.Fatalf("default: %d %q", code, out)
	}
	if b, err := os.ReadFile(filepath.Join(h, ".config", "aivoicebus", "sound")); err != nil || !strings.Contains(string(b), `"on"`) {
		t.Fatalf("the setting is one small file: %q %v", b, err)
	}
}

func TestSoundListNamesEveryPattern(t *testing.T) {
	soundHome(t)
	code, out, _ := run(t, "", "sound", "list")
	if code != 0 {
		t.Fatal(code)
	}
	for _, name := range []string{"tick", "tock", "double", "rise", "fall", "thud", "buzz"} {
		if !strings.Contains(out, name+" ") {
			t.Errorf("%s is not listed: %q", name, out)
		}
	}
}

func TestSoundIsInHelp(t *testing.T) {
	if _, out, _ := run(t, "", "help"); !strings.Contains(out, "sound") {
		t.Error("help lists the command")
	}
}

func TestSoundFocusShowsAndSetsWhetherTapsWaitForAFocus(t *testing.T) {
	soundHome(t)
	code, out, _ := run(t, "", "sound", "focus")
	if code != 0 || !strings.Contains(out, "focus: none is on") || !strings.Contains(out, "Sleep, Personal") {
		t.Fatalf("by default taps follow the Mac's Focus: %d %q", code, out)
	}
	if st := soundJSON(t); !st.FollowFocus || st.Focus == nil || len(st.Focus) != 0 {
		t.Fatalf("%+v", st)
	}
	if code, out, _ := run(t, "", "sound", "focus", "ignore"); code != 0 || !strings.Contains(out, "focus: ignored") || soundJSON(t).FollowFocus {
		t.Fatalf("ignore: %d %q", code, out)
	}
	if _, out, _ := run(t, "", "sound"); !strings.Contains(out, "focus: ignored") {
		t.Fatalf("status says it too: %q", out)
	}
	if code, out, _ := run(t, "", "sound", "focus", "FOLLOW"); code != 0 || !strings.Contains(out, "focus: none is on") || !soundJSON(t).FollowFocus {
		t.Fatalf("follow: %d %q", code, out)
	}
	for _, args := range [][]string{{"sound", "focus", "maybe"}, {"sound", "focus", "follow", "ignore"}} {
		if code, _, e := run(t, "", args...); code != exitUsage {
			t.Errorf("%v: code %d, %q", args, code, e)
		}
	}
}

// On a Mac the state is read from the person's own library; elsewhere there is none, so this runs there.
func TestSoundSaysWhichFocusModesAreOn(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("only a Mac keeps a Focus state")
	}
	h := soundHome(t)
	dir := filepath.Join(h, "Library", "DoNotDisturb", "DB")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	state := `{"data":[{"storeAssertionRecords":[` +
		`{"assertionUUID":"A","assertionDetails":{"assertionDetailsModeIdentifier":"com.apple.sleep.sleep-mode"}},` +
		`{"assertionUUID":"B","assertionDetails":{"assertionDetailsModeIdentifier":"com.apple.focus.personal-time"}}]}]}`
	if err := os.WriteFile(filepath.Join(dir, "Assertions.json"), []byte(state), 0o644); err != nil {
		t.Fatal(err)
	}
	if code, out, _ := run(t, "", "sound", "focus"); code != 0 || !strings.Contains(out, "focus: Personal, Sleep are on: taps are silent until it ends") {
		t.Fatalf("%d %q", code, out)
	}
	if st := soundJSON(t); len(st.Focus) != 2 || st.Focus[0] != "Personal" || st.Focus[1] != "Sleep" {
		t.Fatalf("%+v", st)
	}
	if _, out, _ := run(t, "", "sound"); !strings.Contains(out, "Personal, Sleep are on") {
		t.Fatalf("status says it too: %q", out)
	}
}

func TestSoundOutputShowsAndSetsWhereTapsAreMade(t *testing.T) {
	soundHome(t)
	code, out, _ := run(t, "", "sound", "output")
	if code != 0 || !strings.Contains(out, "output: auto") {
		t.Fatalf("by default the trackpad where there is one, else the speakers: %d %q", code, out)
	}
	if st := soundJSON(t); st.Output != "auto" {
		t.Fatalf("%+v", st)
	}
	for _, o := range []string{"speaker", "both", "TRACKPAD"} {
		if code, out, _ := run(t, "", "sound", "output", o); code != 0 || !strings.Contains(out, "output: "+strings.ToLower(o)) {
			t.Fatalf("%s: %d %q", o, code, out)
		}
	}
	if code, _, _ := run(t, "", "sound", "output", "speaker"); code != 0 || soundJSON(t).Output != "speaker" {
		t.Fatal("the choice is saved")
	}
	if _, out, _ := run(t, "", "sound"); !strings.Contains(out, "output: speaker") {
		t.Fatalf("status says it too: %q", out)
	}
	if code, _, _ := run(t, "", "sound", "output", "auto"); code != 0 || soundJSON(t).Output != "auto" {
		t.Fatal("auto puts the default back")
	}
	for _, args := range [][]string{{"sound", "output", "headphones"}, {"sound", "output", "speaker", "both"}} {
		if code, _, e := run(t, "", args...); code != exitUsage {
			t.Errorf("%v: code %d, %q", args, code, e)
		}
	}
}

func TestEveryEventIsInTheStatusTableAndCanBeSetSilencedAndPutBack(t *testing.T) {
	soundHome(t)
	want := map[string]string{
		"sent": "tick", "received": "double", "retracted": "fall",
		"task": "rise", "urgent": "buzz", "escalated": "thud", "approval": "knock", "ended": "settle", "stuck": "rattle", "done": "chime",
		"local":  "pat",
		"passed": "cheer", "failed": "clunk",
		"claimed": "latch", "answered": "arc",
	}
	st := soundJSON(t)
	if len(st.Events) != len(want) {
		t.Fatalf("%d events in the table, want %d: %+v", len(st.Events), len(want), st.Events)
	}
	_, text, _ := run(t, "", "sound")
	seen := map[string]bool{}
	for _, e := range st.Events {
		if want[e.Event] == "" || e.Pattern != want[e.Event] || e.Chosen {
			t.Errorf("%s: %+v", e.Event, e)
		}
		if seen[e.Pattern] {
			t.Errorf("two events tap %s by default", e.Pattern)
		}
		seen[e.Pattern] = true
		if !strings.Contains(text, "  "+e.Event+" ") || !strings.Contains(text, e.Pattern+" (default)") {
			t.Errorf("%s is not a row of the status table:\n%s", e.Event, text)
		}
	}
	for ev := range want {
		if code, out, e := run(t, "", "sound", "set", ev, "thud"); code != 0 || !strings.Contains(out, ev+": thud") {
			t.Fatalf("set %s: %d %q %q", ev, code, out, e)
		}
		if code, _, _ := run(t, "", "sound", "set", ev, "off"); code != 0 {
			t.Fatalf("off %s: %d", ev, code)
		}
		if code, _, e := run(t, "", "sound", "set", ev, "klaxon"); code != exitUsage || !strings.Contains(e, "no pattern named") {
			t.Fatalf("%s: a pattern that is not there is refused: %d %q", ev, code, e)
		}
		if code, _, _ := run(t, "", "sound", "set", ev, "default"); code != 0 {
			t.Fatalf("default %s: %d", ev, code)
		}
	}
	if st := soundJSON(t); len(st.Events) != len(want) {
		t.Fatal(st)
	} else {
		for _, e := range st.Events {
			if e.Pattern != want[e.Event] || e.Chosen {
				t.Errorf("default puts the release's own back: %+v", e)
			}
		}
	}
	// the error and the usage name every event, and so does `list`
	_, _, e := run(t, "", "sound", "set", "sneezed", "off")
	_, list, _ := run(t, "", "sound", "list")
	_, _, usage := run(t, "", "sound", "set")
	for ev := range want {
		if !strings.Contains(e, ev) || !strings.Contains(usage, ev) || !strings.Contains(list, ev+" ") {
			t.Errorf("%s is missing from the error %q, the usage %q or the list %q", ev, e, usage, list)
		}
	}
	for _, p := range []string{"knock", "settle", "chime", "rattle", "pat", "cheer", "clunk", "latch", "arc"} {
		if !strings.Contains(list, p+" ") {
			t.Errorf("the new pattern %s is not listed", p)
		}
	}
}

func TestSoundVoicesSwitchAndListWhichMachineHasWhich(t *testing.T) {
	h := soundHome(t)
	t.Setenv("AIVOICEBUS_ME", "air/claude.a1")
	if st := soundJSON(t); !st.Voices || st.Voice.Machine != "air" {
		t.Fatalf("on by default: %+v", st)
	}
	_, v := sound.VoiceOf("air")
	code, out, _ := run(t, "", "sound", "voices")
	if code != 0 || !strings.Contains(out, "voices: on") || !strings.Contains(out, "air") || !strings.Contains(out, v.Name) || !strings.Contains(out, "(this machine)") || !strings.Contains(out, fmt.Sprintf("x%.2f", v.Pitch)) {
		t.Fatalf("%d %q", code, out)
	}
	if _, status, _ := run(t, "", "sound"); !strings.Contains(status, "voices: on") {
		t.Fatalf("the status says it: %q", status)
	}
	if st := soundJSON(t); st.Voice.Voice != v.Name || st.Voice.Pitch != v.Pitch {
		t.Fatalf("%+v", st.Voice)
	}

	// the machines this one has heard from, then any that are named, each once
	for _, m := range []string{"mini", "imac"} {
		if err := config.PinMachine(m, "key-"+m, "box-"+m); err != nil {
			t.Fatal(err)
		}
	}
	_, out, _ = run(t, "", "sound", "voices", "Laptop-X", "AIR/claude.q1")
	for _, name := range []string{"imac", "mini", "laptop-x"} {
		if strings.Count(out, "\n  "+name+" ") != 1 {
			t.Errorf("%s is not listed once: %q", name, out)
		}
	}
	if strings.Count(out, "(this machine)") != 1 || strings.Index(out, "\n  air") > strings.Index(out, "\n  imac") {
		t.Errorf("this machine first, and once: %q", out)
	}
	var j struct {
		Voices   bool `json:"voices"`
		Machines []struct {
			Machine string  `json:"machine"`
			Voice   string  `json:"voice"`
			Pitch   float64 `json:"pitch"`
			This    bool    `json:"this"`
		} `json:"machines"`
	}
	_, js, _ := run(t, "", "sound", "voices", "--json")
	if err := json.Unmarshal([]byte(js), &j); err != nil || !j.Voices || len(j.Machines) != 3 || !j.Machines[0].This || j.Machines[0].Machine != "air" {
		t.Fatalf("%v: %s", err, js)
	}

	// machines that sound alike are said so
	var a, b string
	byVoice := map[int]string{}
	for i := 0; b == ""; i++ {
		n := fmt.Sprintf("box%d", i)
		if idx, _ := sound.VoiceOf(n); byVoice[idx] != "" {
			a, b = byVoice[idx], n
		} else {
			byVoice[idx] = n
		}
	}
	_, out, _ = run(t, "", "sound", "voices", a, b)
	if !strings.Contains(out, "!! "+a+", "+b+" have one voice") {
		t.Fatalf("%q", out)
	}

	// off and on are saved, and the status and the listing follow
	if code, out, _ := run(t, "", "sound", "voices", "off"); code != 0 || !strings.Contains(out, "voices: off") || soundJSON(t).Voices {
		t.Fatalf("off: %d %q", code, out)
	}
	if _, out, _ := run(t, "", "sound", "voices"); !strings.Contains(out, "voices: off") || !strings.Contains(out, "air") {
		t.Fatalf("the mapping is still there to read: %q", out)
	}
	if b, err := os.ReadFile(filepath.Join(h, ".config", "aivoicebus", "sound")); err != nil || !strings.Contains(string(b), `"no_voices":true`) {
		t.Fatalf("%q %v", b, err)
	}
	if code, out, _ := run(t, "", "sound", "voices", "ON"); code != 0 || !strings.Contains(out, "voices: on") || !soundJSON(t).Voices {
		t.Fatalf("on: %d %q", code, out)
	}
	for _, args := range [][]string{{"sound", "voices", "on", "off"}, {"sound", "voices", "off", "air"}} {
		if code, _, e := run(t, "", args...); code != exitUsage {
			t.Errorf("%v: %d %q", args, code, e)
		}
	}
}

func TestSoundVoicesTestNeedsAMac(t *testing.T) {
	soundHome(t)
	if runtime.GOOS == "darwin" {
		t.Skip("on a Mac this builds the helper and taps the real trackpad")
	}
	if code, _, e := run(t, "", "sound", "voices", "test"); code != exitUsage || !strings.Contains(e, "macOS only") {
		t.Fatalf("%d %q", code, e)
	}
}

// Local chatter has its own row in the status table, says that it is fainter, is listed with when it taps, and is set,
// silenced and put back like every other event.
func TestLocalIsAnEventLikeTheOthersAndSaysItIsFainter(t *testing.T) {
	soundHome(t)
	_, text, _ := run(t, "", "sound")
	if !strings.Contains(text, "  local ") || !strings.Contains(text, "pat (default)") || !strings.Contains(text, "at 35% of the level") {
		t.Fatalf("a row for local, with its own pattern and its strength:\n%s", text)
	}
	if _, list, _ := run(t, "", "sound", "list"); !strings.Contains(list, "local ") || !strings.Contains(list, "sessions of this Mac") || !strings.Contains(list, "pat ") {
		t.Fatalf("`sound list` says when local taps: %q", list)
	}
	if code, out, e := run(t, "", "sound", "set", "local", "tick"); code != 0 || !strings.Contains(out, "local: tick") {
		t.Fatalf("%d %q %q", code, out, e)
	}
	if r := soundRow(t, soundJSON(t), "local"); r.Pattern != "tick" || !r.Chosen {
		t.Fatalf("%+v", r)
	}
	if code, _, _ := run(t, "", "sound", "set", "LOCAL", "off"); code != 0 {
		t.Fatal(code)
	}
	if _, text, _ := run(t, "", "sound"); !strings.Contains(text, "local") || strings.Contains(text, "tick (chosen) one very short") {
		t.Fatalf("%s", text)
	}
	if code, _, _ := run(t, "", "sound", "set", "local", "default"); code != 0 {
		t.Fatal(code)
	}
	if r := soundRow(t, soundJSON(t), "local"); r.Pattern != "pat" || r.Chosen {
		t.Fatalf("default puts pat back: %+v", r)
	}
	if runtime.GOOS != "darwin" {
		if code, _, e := run(t, "", "sound", "test", "local"); code != exitUsage || !strings.Contains(e, "macOS only") {
			t.Fatalf("`sound test local` needs a Mac: %d %q", code, e)
		}
	}
}
