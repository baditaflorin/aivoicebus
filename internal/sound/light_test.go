package sound

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/baditaflorin/aivoicebus/internal/config"
)

const lightProbeLine = "keyboard id=1 builtin=1 level=0.245 auto=1 dimmed=0 suppressed=0 saturated=0 autoctl=1 lid=open"

// lightSetup is setup (a pretend Mac with its own HOME, a recording player, a clock the test moves) with the
// keyboard light's helper already built, its answer to a probe, and the light off and the taps off.
func lightSetup(t *testing.T) (*fake, *time.Time) {
	t.Helper()
	f, clock := setup(t)
	t.Setenv(lightEnv, "")
	f.probeOut = lightProbeLine + "\n"
	lightMu.Lock()
	lightPlayed = map[Event]time.Time{}
	lightMu.Unlock()
	oldCompile := compileObjC
	t.Cleanup(func() { compileObjC = oldCompile })
	putLightHelper(t, 0o700)
	return f, clock
}

func putLightHelper(t *testing.T, mode os.FileMode) string {
	t.Helper()
	p := lightHelperPath()
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte("x"), mode); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(p, mode); err != nil {
		t.Fatal(err)
	}
	return p
}

func lightOn(t *testing.T) {
	t.Helper()
	if err := LightUpdate(func(s *LightSettings) error { s.On = true; return nil }); err != nil {
		t.Fatal(err)
	}
}

// flashes are the commands started for the keyboard light, as "name arg arg...".
func flashes(f *fake) []string {
	var out []string
	for _, c := range f.started {
		if strings.Contains(strings.Fields(c)[0], lightHelperName) {
			out = append(out, c)
		}
	}
	return out
}

// lightArgs is what the helper is run with for pattern name: its lock, then the pattern.
func lightArgs(name string) string {
	for _, p := range lightPresets {
		if p.Name == name {
			return lightHelperPath() + " --lock " + filepath.Join(config.Dir(), lightLockFile) + " --result " + filepath.Join(config.Dir(), lightResultFile) + " " + strings.Join(p.Args, " ")
		}
	}
	panic("no light pattern " + name)
}

func TestNothingFlashesUntilThePersonTurnsItOn(t *testing.T) {
	f, _ := lightSetup(t)
	Play(Approval, Options{})
	if len(f.started) != 0 {
		t.Fatalf("off by default: %v", f.started)
	}
	lightOn(t)
	Play(Approval, Options{})
	if got := flashes(f); len(got) != 1 || got[0] != lightArgs("breathe") {
		t.Fatalf("on: %v, want %s", f.started, lightArgs("breathe"))
	}
	if len(f.started) != 1 {
		t.Fatalf("the trackpad was not asked for: %v", f.started)
	}
}

func TestTheLightAndTheTapsAreSwitchesOfTheirOwn(t *testing.T) {
	f, clock := lightSetup(t)
	haveAfplay = func() bool { return false }
	if err := Update(func(s *Settings) error { s.On, s.Output = true, OutputTrackpad; return nil }); err != nil {
		t.Fatal(err)
	}
	Play(Approval, Options{}) // taps on, light off: the tap alone
	if len(f.started) != 1 || len(flashes(f)) != 0 {
		t.Fatalf("taps only: %v", f.started)
	}
	lightOn(t)
	*clock = clock.Add(time.Minute)
	Play(Approval, Options{}) // both: the light, then the tap
	if len(f.started) != 3 || len(flashes(f)) != 1 {
		t.Fatalf("both: %v", f.started)
	}
	if err := Update(func(s *Settings) error { s.On = false; return nil }); err != nil {
		t.Fatal(err)
	}
	*clock = clock.Add(time.Minute)
	Play(Approval, Options{}) // light on, taps off: the flash alone
	if len(f.started) != 4 || len(flashes(f)) != 2 {
		t.Fatalf("light only: %v", f.started)
	}
	if !Active() || Enabled() || !LightEnabled() {
		t.Fatalf("Active is any output: %v %v %v", Active(), Enabled(), LightEnabled())
	}
	if err := LightUpdate(func(s *LightSettings) error { s.On = false; return nil }); err != nil {
		t.Fatal(err)
	}
	if Active() {
		t.Fatal("nothing is on")
	}
}

func TestTheEnvironmentOverridesTheSavedLightSetting(t *testing.T) {
	f, clock := lightSetup(t)
	lightOn(t)
	t.Setenv(lightEnv, "off")
	Play(Urgent, Options{})
	if len(f.started) != 0 || LightEnabled() {
		t.Fatalf("AIVOICEBUS_LIGHT=off beats a saved on: %v", f.started)
	}
	if err := LightUpdate(func(s *LightSettings) error { s.On = false; return nil }); err != nil {
		t.Fatal(err)
	}
	t.Setenv(lightEnv, "1")
	*clock = clock.Add(time.Minute)
	Play(Urgent, Options{})
	if got := flashes(f); len(got) != 1 || got[0] != lightArgs("flash") || !LightEnabled() || !Active() {
		t.Fatalf("=1 turns it on for this process with the default patterns: %v", f.started)
	}
}

func TestOnlyWhatNeedsThePersonFlashesUntilTheyAskForMore(t *testing.T) {
	f, clock := lightSetup(t)
	lightOn(t)
	want := map[Event]string{Approval: "breathe", Escalated: "twice", Stuck: "swell", Urgent: "flash"}
	for _, e := range Events {
		Play(e, Options{})
		*clock = clock.Add(time.Minute)
	}
	got := flashes(f)
	var expect []string
	for _, e := range Events { // in the order of Events
		if name, ok := want[e]; ok {
			expect = append(expect, lightArgs(name))
		}
	}
	if strings.Join(got, "\n") != strings.Join(expect, "\n") {
		t.Fatalf("flashed\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(expect, "\n"))
	}
	for e := range lightDefaults {
		if _, ok := want[e]; !ok {
			t.Errorf("%s flashes by default and should not", e)
		}
	}
	if len(lightDefaults) != 4 {
		t.Errorf("%d events flash by default, want the four that need the person", len(lightDefaults))
	}
}

func TestEachLightEventHasItsOwnPattern(t *testing.T) {
	seen := map[string]Event{}
	for e, name := range lightDefaults {
		if other, dup := seen[name]; dup {
			t.Errorf("%s and %s flash the same pattern", e, other)
		}
		seen[name] = e
		if _, err := ResolveLight(Default, e); err != nil {
			t.Errorf("default of %s: %v", e, err)
		}
	}
}

func TestLightPatternsCanBeChosenSilencedAndPutBack(t *testing.T) {
	f, clock := lightSetup(t)
	lightOn(t)
	if err := LightUpdate(func(s *LightSettings) error {
		s.Patterns = map[Event]string{Task: "BLINK", Approval: Off, Urgent: "swell"} // a name in any case, silence, another
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	for _, e := range []Event{Task, Approval, Urgent, Escalated} {
		Play(e, Options{})
		*clock = clock.Add(time.Minute)
	}
	got := flashes(f)
	if len(got) != 3 || got[0] != lightArgs("blink") || got[1] != lightArgs("swell") || got[2] != lightArgs("twice") {
		t.Fatalf("a chosen pattern, a silenced event, a default: %v", got)
	}
	if err := LightUpdate(func(s *LightSettings) error { delete(s.Patterns, Approval); delete(s.Patterns, Task); return nil }); err != nil {
		t.Fatal(err)
	}
	Play(Approval, Options{})
	Play(Task, Options{})
	if got := flashes(f); len(got) != 4 || got[3] != lightArgs("breathe") {
		t.Fatalf("default puts the release's own back, and an event with none stays dark: %v", got)
	}
}

func TestResolveLightSaysWhatIsAvailableAndTheDescriptionsAreTrue(t *testing.T) {
	if _, err := ResolveLight("klaxon", Urgent); err == nil || !strings.Contains(err.Error(), "blink, breathe, flash, swell, twice") || !strings.Contains(err.Error(), "off") {
		t.Fatalf("%v", err)
	}
	if _, err := ResolveLight(Off, Urgent); !errors.Is(err, errSilent) {
		t.Fatalf("off: %v", err)
	}
	if _, err := ResolveLight("", Task); !errors.Is(err, errSilent) {
		t.Fatalf("an event with no default of its own is dark: %v", err)
	}
	s := LightSettings{Patterns: map[Event]string{Task: "twice"}}
	for e, want := range map[Event][2]string{
		Urgent: {"flash", "three quick flashes"}, Task: {"twice", "two quick flashes"}, Sent: {Off, ""}, Approval: {"breathe", "two slow rises and falls"},
	} {
		if name, desc, err := DescribeLight(s, e); err != nil || name != want[0] || desc != want[1] {
			t.Errorf("%s: %q %q %v, want %v", e, name, desc, err, want)
		}
	}
	s.Patterns[Sent] = "nonsense"
	if name, _, err := DescribeLight(s, Sent); err == nil || name != "nonsense" {
		t.Errorf("a pattern that is not there is said, as typed: %q %v", name, err)
	}
	if LightDefault(Stuck) != "swell" || LightDefault(Done) != "" {
		t.Error("LightDefault")
	}
}

func TestLightSettingsRoundTripAndAMalformedFileIsOff(t *testing.T) {
	lightSetup(t)
	if LightLoad().On {
		t.Fatal("off by default")
	}
	if err := LightUpdate(func(s *LightSettings) error {
		s.On, s.Patterns = true, map[Event]string{Urgent: "blink"}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if s := LightLoad(); !s.On || s.Name(Urgent) != "blink" || s.Name(Stuck) != Default {
		t.Fatalf("%+v", s)
	}
	b, err := os.ReadFile(filepath.Join(config.Dir(), lightFile))
	if err != nil || !strings.Contains(string(b), `"on":true`) {
		t.Fatalf("one small file: %q %v", b, err)
	}
	if err := os.WriteFile(filepath.Join(config.Dir(), lightFile), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if LightLoad().On {
		t.Fatal("a malformed file is off")
	}
	if err := LightUpdate(func(s *LightSettings) error { s.On = true; return nil }); err != nil || !LightLoad().On {
		t.Fatalf("and it is replaced by the next change: %v", err)
	}
	if err := LightUpdate(func(*LightSettings) error { return errors.New("no") }); err == nil {
		t.Fatal("an edit may refuse the change")
	}
	// the taps' own file is not touched
	if _, err := os.Stat(filepath.Join(config.Dir(), settingsFile)); err == nil {
		t.Fatal("the light has a file of its own")
	}
}

func TestQuietHoursKeepTheLightDarkExceptForAnUrgentArrival(t *testing.T) {
	f, clock := lightSetup(t)
	lightOn(t)
	if err := config.SaveQuiet(config.Quiet{Until: clock.Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	Play(Approval, Options{})
	Play(Stuck, Options{})
	if len(f.started) != 0 {
		t.Fatalf("quiet hours are active: %v", f.started)
	}
	Play(Approval, Options{Urgent: true})
	if len(f.started) != 1 {
		t.Fatalf("an urgent message still flashes (the approval requests and questions for the person are sent urgent): %v", f.started)
	}
	*clock = clock.Add(2 * time.Hour)
	Play(Stuck, Options{})
	if len(f.started) != 2 {
		t.Fatalf("after quiet hours: %v", f.started)
	}
}

func TestAFocusKeepsTheLightDarkWhateverTheMessageUnlessThePersonSaysOtherwise(t *testing.T) {
	f, clock := lightSetup(t)
	lightOn(t)
	writeFocus(t, [2]string{"A", "com.apple.sleep.sleep-mode"})
	Play(Approval, Options{})
	Play(Urgent, Options{Urgent: true}) // a Focus silences even an urgent one
	if len(f.started) != 0 {
		t.Fatalf("a Focus is on: %v", f.started)
	}
	writeFocus(t) // it ended
	*clock = clock.Add(time.Minute)
	Play(Approval, Options{})
	if len(flashes(f)) != 1 {
		t.Fatalf("after the Focus: %v", f.started)
	}
	// the same setting the taps follow decides: `sound focus ignore`
	writeFocus(t, [2]string{"A", "com.apple.focus.personal-time"})
	*clock = clock.Add(time.Minute)
	Play(Approval, Options{})
	if len(flashes(f)) != 1 {
		t.Fatalf("Personal is a Focus too: %v", f.started)
	}
	if err := Update(func(s *Settings) error { s.IgnoreFocus = true; return nil }); err != nil {
		t.Fatal(err)
	}
	Play(Approval, Options{})
	if len(flashes(f)) != 2 {
		t.Fatalf("ignoring Focus: %v", f.started)
	}
	// a state macOS does not let us read is no Focus: not knowing is not a reason to stay dark
	if err := Update(func(s *Settings) error { s.IgnoreFocus = false; return nil }); err != nil {
		t.Fatal(err)
	}
	writeRaw(t, "{not json")
	*clock = clock.Add(time.Minute)
	Play(Approval, Options{})
	if len(flashes(f)) != 3 {
		t.Fatalf("an unreadable Focus state: %v", f.started)
	}
}

func TestSeveralOfOneEventWithinAFewSecondsAreOneFlash(t *testing.T) {
	f, clock := lightSetup(t)
	lightOn(t)
	Play(Urgent, Options{})
	*clock = clock.Add(LightGap / 2)
	Play(Urgent, Options{})   // a burst of urgent mail
	Play(Approval, Options{}) // another event has its own gap
	if len(flashes(f)) != 2 {
		t.Fatalf("%v", f.started)
	}
	*clock = clock.Add(LightGap)
	Play(Urgent, Options{})
	if len(flashes(f)) != 3 {
		t.Fatalf("a later one flashes again: %v", f.started)
	}
	*clock = clock.Add(LightGap - time.Millisecond)
	Play(Urgent, Options{})
	if len(flashes(f)) != 3 {
		t.Fatalf("just inside the gap: %v", f.started)
	}
}

func TestTheGapHoldsAcrossProcessesToo(t *testing.T) {
	f, clock := lightSetup(t)
	lightOn(t)
	Play(Urgent, Options{})
	// another process of this Mac (a hook, the listener) has no memory of the first: only the small file does
	lightMu.Lock()
	lightPlayed = map[Event]time.Time{}
	lightMu.Unlock()
	*clock = clock.Add(time.Second)
	Play(Urgent, Options{})
	if len(flashes(f)) != 1 {
		t.Fatalf("a second process within the gap: %v", f.started)
	}
	lightMu.Lock()
	lightPlayed = map[Event]time.Time{}
	lightMu.Unlock()
	*clock = clock.Add(LightGap)
	Play(Urgent, Options{})
	if len(flashes(f)) != 2 {
		t.Fatalf("after the gap: %v", f.started)
	}
	b, err := os.ReadFile(filepath.Join(config.Dir(), lightStamp))
	var times map[string]int64
	if err != nil || json.Unmarshal(b, &times) != nil || times["urgent"] != clock.UnixMilli() {
		t.Fatalf("the times are one small file: %q %v", b, err)
	}
}

func TestAnUnusableStampFileNeverKeepsTheLightDark(t *testing.T) {
	f, clock := lightSetup(t)
	lightOn(t)
	stamp := filepath.Join(config.Dir(), lightStamp)
	if err := os.MkdirAll(config.Dir(), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(stamp, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	Play(Urgent, Options{})
	if len(flashes(f)) != 1 {
		t.Fatalf("garbage in the file: %v", f.started)
	}
	// a clock that went backwards (the Mac's time was set) must not hold an event dark until it catches up
	future, _ := json.Marshal(map[string]int64{"stuck": clock.Add(24 * time.Hour).UnixMilli()})
	if err := os.WriteFile(stamp, future, 0o600); err != nil {
		t.Fatal(err)
	}
	lightMu.Lock()
	lightPlayed = map[Event]time.Time{}
	lightMu.Unlock()
	Play(Stuck, Options{})
	if len(flashes(f)) != 2 {
		t.Fatalf("a time in the future: %v", f.started)
	}
}

func TestNotOnAMacOrWithoutTheHelperNothingFlashesAndTheCallerIsNotTold(t *testing.T) {
	f, clock := lightSetup(t)
	lightOn(t)
	goos = "linux"
	Play(Urgent, Options{})
	if len(f.started) != 0 {
		t.Fatalf("only macOS has the private API: %v", f.started)
	}
	if err := LightTest(Urgent); err == nil || !strings.Contains(err.Error(), "macOS only") {
		t.Fatalf("a person trying it is told why: %v", err)
	}
	if _, _, err := LightSetup(); err == nil || !strings.Contains(err.Error(), "macOS only") {
		t.Fatalf("%v", err)
	}
	goos = "darwin"
	if err := os.Remove(lightHelperPath()); err != nil {
		t.Fatal(err)
	}
	*clock = clock.Add(time.Minute)
	Play(Urgent, Options{})
	if len(f.started) != 0 {
		t.Fatalf("no helper built: %v", f.started)
	}
	if err := LightTest(Urgent); err == nil || !strings.Contains(err.Error(), "light on") {
		t.Fatalf("and a person is told what to run: %v", err)
	}
}

func TestALightHelperOthersCanWriteIsNotRun(t *testing.T) {
	f, _ := lightSetup(t)
	lightOn(t)
	putLightHelper(t, 0o777)
	Play(Urgent, Options{})
	if len(f.started) != 0 {
		t.Fatalf("a world-writable helper is never run: %v", f.started)
	}
	if _, err := lightHelperReady(); err == nil || !strings.Contains(err.Error(), "private executable") {
		t.Fatalf("%v", err)
	}
	putLightHelper(t, 0o600) // not executable
	if _, err := lightHelperReady(); err == nil {
		t.Fatal("a helper that cannot be run is not ready")
	}
}

func TestATestFlashesWhateverTheSettingTheHourOrAFocusAndSaysWhatTheHelperSaid(t *testing.T) {
	f, _ := lightSetup(t)
	writeFocus(t, [2]string{"A", "com.apple.sleep.sleep-mode"})
	if err := config.SaveQuiet(config.Quiet{Until: now().Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	if err := LightTest(Approval); err != nil || len(f.ran) != 1 || f.ran[0] != lightArgs("breathe") {
		t.Fatalf("a person trying it sees it, with the light off, a Focus on and quiet hours: %v %v", err, f.ran)
	}
	if err := LightTestPattern(lightPresets[0]); err != nil || len(f.ran) != 2 || f.ran[1] != lightArgs("blink") {
		t.Fatalf("a pattern by name: %v %v", err, f.ran)
	}
	if len(f.started) != 0 {
		t.Fatalf("a test waits for the flash, it does not start one in the background: %v", f.started)
	}
	f.runOut, f.runErr = "aivoicebus-kblight: no built-in backlit keyboard (an iMac or Mac mini, or only an external keyboard)\n", errors.New("exit status 4")
	if err := LightTest(Approval); err == nil || err.Error() != "no built-in backlit keyboard (an iMac or Mac mini, or only an external keyboard)" {
		t.Fatalf("the helper's reason, without its name: %v", err)
	}
	f.runOut = ""
	if err := LightTest(Approval); err == nil || !strings.Contains(err.Error(), "helper failed") {
		t.Fatalf("%v", err)
	}
	if err := LightTest(Done); !errors.Is(err, errSilent) {
		t.Fatalf("an event with no pattern has nothing to flash: %v", err)
	}
	if err := LightUpdate(func(s *LightSettings) error { s.Patterns = map[Event]string{Done: "klaxon"}; return nil }); err != nil {
		t.Fatal(err)
	}
	if err := LightTest(Done); err == nil || !strings.Contains(err.Error(), "no light pattern named") {
		t.Fatalf("a pattern that is gone: %v", err)
	}
}

func TestLightSetupBuildsTheHelperOnceFromItsOwnSourceAndSweepsOldOnes(t *testing.T) {
	lightSetup(t)
	target := lightHelperPath()
	if err := os.Remove(target); err != nil {
		t.Fatal(err)
	}
	old := filepath.Join(filepath.Dir(target), lightHelperName+"-deadbeef")
	if err := os.WriteFile(old, []byte("old"), 0o700); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(filepath.Dir(target), helperName+"-deadbeef") // the trackpad's helper is not ours to remove
	if err := os.WriteFile(other, []byte("haptic"), 0o700); err != nil {
		t.Fatal(err)
	}
	var builds int
	compileObjC = func(src, out string) ([]byte, error) {
		builds++
		if !strings.HasSuffix(src, ".m") {
			t.Errorf("the compiler picks the language by the file's name: %s", src)
		}
		got, err := os.ReadFile(src)
		if err != nil || string(got) != string(lightHelperSource) {
			t.Errorf("it builds the embedded source: %v", err)
		}
		return nil, os.WriteFile(out, []byte("binary"), 0o600)
	}
	p, built, err := LightSetup()
	if err != nil || !built || p != target || builds != 1 {
		t.Fatalf("%q %v %v builds=%d", p, built, err, builds)
	}
	if fi, err := os.Stat(target); err != nil || fi.Mode().Perm() != 0o700 {
		t.Fatalf("private and executable: %v %v", fi, err)
	}
	if _, err := os.Stat(old); err == nil {
		t.Fatal("an earlier release's helper is swept")
	}
	if _, err := os.Stat(other); err != nil {
		t.Fatal("the trackpad's helper is left alone")
	}
	if left, _ := filepath.Glob(filepath.Join(filepath.Dir(target), ".kblight-*")); len(left) != 0 {
		t.Fatalf("no source left behind: %v", left)
	}
	if _, built, err := LightSetup(); err != nil || built || builds != 1 {
		t.Fatalf("a second setup builds nothing: %v %v %d", built, err, builds)
	}
}

func TestLightSetupSaysWhatIsMissing(t *testing.T) {
	lightSetup(t)
	if err := os.Remove(lightHelperPath()); err != nil {
		t.Fatal(err)
	}
	called := false
	compileObjC = func(src, out string) ([]byte, error) { called = true; return nil, nil }
	haveTools = func() error { return errors.New("no tools") }
	if _, _, err := LightSetup(); err == nil || !strings.Contains(err.Error(), "developer tools") || called {
		t.Fatalf("without the Mac's developer tools the compiler is never asked (it would open an installer): %v %v", err, called)
	}
	haveTools = func() error { return nil }
	compileObjC = func(src, out string) ([]byte, error) {
		return []byte("kblight.m:1: error: boom\n"), errors.New("exit 1")
	}
	if _, _, err := LightSetup(); err == nil || !strings.Contains(err.Error(), "the compiler failed") || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("%v", err)
	}
	if left, _ := filepath.Glob(filepath.Join(filepath.Dir(lightHelperPath()), "*kblight*")); len(left) != 0 {
		t.Fatalf("a failed build leaves nothing: %v", left)
	}
}

func TestLightProbeSaysWhichKeyboardWithoutFlashingIt(t *testing.T) {
	f, _ := lightSetup(t)
	line, err := LightProbe()
	if err != nil || line != lightProbeLine || len(f.probes) != 1 || len(f.ran) != 0 || len(f.started) != 0 {
		t.Fatalf("%q %v %v %v", line, err, f.probes, f.ran)
	}
	f.probeOut, f.probeErr = "aivoicebus-kblight: the lid is closed\n", errors.New("exit status 5")
	if _, err := LightProbe(); err == nil || err.Error() != "the lid is closed" {
		t.Fatalf("%v", err)
	}
	f.probeOut = ""
	if _, err := LightProbe(); err == nil || !strings.Contains(err.Error(), "helper failed") {
		t.Fatalf("%v", err)
	}
	goos = "linux"
	if _, err := LightProbe(); err == nil || !strings.Contains(err.Error(), "macOS only") {
		t.Fatalf("%v", err)
	}
}

// ---- the patterns against the helper's limits ----

// lightMS reads a pattern's items the way helper/kblight.m does and returns how long they last; it fails the test
// for one the helper would refuse.
func lightMS(t *testing.T, name string, argv []string) float64 {
	t.Helper()
	if len(argv) == 0 || len(argv) > 16 {
		t.Errorf("%s: %d items", name, len(argv))
	}
	total := 0.0
	for _, a := range argv {
		var amount, hold, ramp float64
		n, err := sscan(a, &amount, &hold, &ramp)
		if err != nil || n < 2 || amount < 0 || amount > 1 || hold < 0 || hold > 1000 || ramp < 0 || ramp > 1000 {
			t.Errorf("%s: item %q", name, a)
			continue
		}
		if n == 2 {
			ramp = 0
		}
		total += hold + ramp
	}
	return total
}

func TestEveryLightPatternIsWithinTheHelpersLimitsAndLooksDifferent(t *testing.T) {
	seen, shapes := map[string]bool{}, map[string]string{}
	for _, p := range lightPresets {
		if seen[p.Name] || p.Desc == "" {
			t.Errorf("%s: repeated or undescribed", p.Name)
		}
		seen[p.Name] = true
		ms := lightMS(t, p.Name, p.Args)
		if ms < 200 || ms > MaxLightMS || ms > 3000 {
			t.Errorf("%s lasts %.0f ms: a flash is a few hundred milliseconds to about two seconds", p.Name, ms)
		}
		key := strings.Join(p.Args, " ")
		if other, dup := shapes[key]; dup {
			t.Errorf("%s and %s are the same pattern", p.Name, other)
		}
		shapes[key] = p.Name
	}
	for e, name := range lightDefaults {
		if !seen[name] {
			t.Errorf("default of %s: %q is not a pattern", e, name)
		}
	}
}

func TestLightPatternHelpersAreIndependentOfTheTrackpadsTable(t *testing.T) {
	if got := LightPresets(); len(got) != len(lightPresets) || got[0].Name != "blink" {
		t.Fatalf("%v", got)
	}
	p := LightPresets()
	p[0].Name = "changed"
	if lightPresets[0].Name != "blink" {
		t.Fatal("a copy")
	}
	for _, l := range lightPresets {
		for _, tap := range presets {
			if l.Name == tap.Name {
				t.Errorf("%s names a light pattern and a tap pattern: `light test NAME` could not tell them apart from `sound test NAME`", l.Name)
			}
		}
	}
	for _, l := range lightPresets {
		for _, e := range Events {
			if l.Name == string(e) {
				t.Errorf("%s is also an event: `light test` takes either", l.Name)
			}
		}
	}
}

// ---- the real helper, on a Mac with developer tools ----

func buildLightHelper(t *testing.T) string {
	t.Helper()
	if runtime.GOOS != "darwin" {
		t.Skip("the helper is built on a Mac")
	}
	if _, err := exec.LookPath("cc"); err != nil || exec.Command("xcode-select", "-p").Run() != nil {
		t.Skip("no developer tools here")
	}
	dir := t.TempDir()
	src, out := filepath.Join(dir, "kblight.m"), filepath.Join(dir, "helper")
	if err := os.WriteFile(src, lightHelperSource, 0o600); err != nil {
		t.Fatal(err)
	}
	if msg, err := exec.Command("cc", "-O2", "-Wall", "-Wextra", "-Werror", "-Wno-unused-parameter", "-o", out, src, "-framework", "Foundation", "-framework", "IOKit").CombinedOutput(); err != nil {
		t.Fatalf("kblight.m does not build cleanly: %v\n%s", err, msg)
	}
	return out
}

func exitCode(err error) int {
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return ee.ExitCode()
	}
	if err == nil {
		return 0
	}
	return -1
}

// The embedded source must build with every warning an error, and the helper must refuse bad arguments before it
// touches the framework (exit 2), so these never change the keyboard.
func TestTheEmbeddedLightHelperBuildsAndRefusesBadArguments(t *testing.T) {
	out := buildLightHelper(t)
	lock := filepath.Join(t.TempDir(), "lock")
	for name, args := range map[string][]string{
		"no arguments":              {},
		"nothing to play":           {"--check"},
		"nothing to play, locked":   {"--lock", lock},
		"no lock":                   {"1,100"},
		"a lock without a name":     {"--lock"},
		"a result without a name":   {"--result"},
		"nothing to play, a result": {"--result", lock + ".result"},
		"an amount over 1":          {"--check", "2,100"},
		"a negative amount":         {"--check", "-1,100"},
		"a negative hold":           {"--check", "1,-5"},
		"a hold over a second":      {"--check", "1,1001"},
		"a ramp over a second":      {"--check", "1,0,1001"},
		"more than 3 s in all":      {"--check", "1,1000", "1,1000", "1,1000", "1,1"},
		"seventeen items":           {"--check", "1,10", "1,10", "1,10", "1,10", "1,10", "1,10", "1,10", "1,10", "1,10", "1,10", "1,10", "1,10", "1,10", "1,10", "1,10", "1,10", "1,10"},
		"words":                     {"--check", "bright"},
		"an item with no hold":      {"--check", "1"},
		"trailing junk":             {"--check", "1,100x"},
		"not a number":              {"--check", "nan,100"},
		"an unknown flag":           {"--check", "--brightest", "1,100"},
		"a probe with a pattern":    {"--probe", "1,100"},
		"a probe that checks":       {"--probe", "--check"},
		"the guard with too little": {"--guard", "3"},
	} {
		if err := exec.Command(out, args...).Run(); exitCode(err) != 2 {
			t.Errorf("%s %v: %v, want exit 2", name, args, err)
		}
	}
}

// Every pattern in the table is one the real helper accepts, and it reads the same length from it.
func TestTheRealHelperAcceptsEveryLightPatternAndReadsItsLength(t *testing.T) {
	out := buildLightHelper(t)
	for _, p := range lightPresets {
		got, err := exec.Command(out, append([]string{"--check"}, p.Args...)...).CombinedOutput()
		want := fmt.Sprintf("ok: %d items, %.0f ms", len(p.Args), lightMS(t, p.Name, p.Args))
		if err != nil || strings.TrimSpace(string(got)) != want {
			t.Errorf("%s: %q %v, want %q", p.Name, got, err, want)
		}
	}
}

// A probe changes nothing, so it may run on any Mac: it says what it finds, or why there is nothing to flash (an
// iMac, a closed lid, a macOS whose private API changed: then this test says so and passes, as the helper must).
func TestTheRealHelperProbeChangesNothingAndSaysWhatItFinds(t *testing.T) {
	out := buildLightHelper(t)
	got, err := exec.Command(out, "--probe").CombinedOutput()
	line := strings.TrimSpace(string(got))
	switch code := exitCode(err); code {
	case 0:
		for _, want := range []string{"keyboard id=", "builtin=1", "level=", "auto=", "dimmed=", "suppressed=", "saturated=", "autoctl=", "lid="} {
			if !strings.Contains(line, want) {
				t.Errorf("%q lacks %q", line, want)
			}
		}
		if level := fieldOf(line, "level="); level == "" {
			t.Errorf("no level in %q", line)
		} else if v, err := strconv.ParseFloat(level, 64); err != nil || v < 0 || v > 1 {
			t.Errorf("level %q", level)
		}
	case 3, 4, 5:
		if !strings.HasPrefix(line, "aivoicebus-kblight: ") {
			t.Errorf("a refusal says who and why: %q", line)
		}
		t.Logf("probe refused, exit %d: %s", code, line)
	default:
		t.Errorf("probe: exit %d, %q", code, line)
	}
}

func fieldOf(line, key string) string {
	for _, f := range strings.Fields(line) {
		if v, ok := strings.CutPrefix(f, key); ok {
			return v
		}
	}
	return ""
}

// ---- a stand-in for the helper, started the way a flash starts it ----

// The seam `start` is replaced in the tests above; this one uses the real one with a script that records what it
// was run with, so the program name, the lock path and each item reach the helper as separate arguments and a flash
// does not wait for the helper to end.
func TestAFlashStartsTheHelperWithTheLockAndEachItemAsItsOwnArgument(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("a shell script")
	}
	realStart := start
	lightSetup(t)
	start = realStart
	lightOn(t)
	dir := t.TempDir()
	record, hold := filepath.Join(dir, "argv"), filepath.Join(dir, "hold")
	// The helper records what it was run with and then stays until the test lets it go: Play being back while it is
	// still running is the check that a flash does not wait for it. A Play that waited would wait for a release that
	// only comes after it. Taking the hold file away is the release, and a directory that is gone is one too, so the
	// helper ends whatever happens to the test.
	script := "#!/bin/sh\nfor a in \"$@\"; do echo \"$a\"; done > '" + record + ".tmp'\nmv '" + record + ".tmp' '" + record + "'\nwhile [ -e '" + hold + "' ]; do sleep 0.05; done\n"
	if err := os.WriteFile(lightHelperPath(), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(hold, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Remove(hold) })
	played := make(chan struct{})
	go func() { defer close(played); Play(Urgent, Options{}) }()
	select {
	case <-played:
	case <-time.After(30 * time.Second):
		t.Fatal("Play waited for the helper: a hook must not")
	}
	var got []byte
	for end := time.Now().Add(30 * time.Second); len(got) == 0 && time.Now().Before(end); {
		time.Sleep(10 * time.Millisecond)
		got, _ = os.ReadFile(record)
	}
	os.Remove(hold)
	want := append([]string{"--lock", filepath.Join(config.Dir(), lightLockFile), "--result", filepath.Join(config.Dir(), lightResultFile)}, lightDefaultArgs(Urgent)...)
	if strings.TrimSpace(string(got)) != strings.Join(want, "\n") {
		t.Fatalf("the helper was run with\n%s\nwant\n%s", got, strings.Join(want, "\n"))
	}
}

func lightDefaultArgs(e Event) []string {
	p, err := ResolveLight(Default, e)
	if err != nil {
		panic(err)
	}
	return p.Args
}

// `local` is the chatter of the sessions of one Mac (Local): the taps make it a faint tick at a third of the level,
// and a flash has no faint. Whatever is saved for it, a settings file edited by hand included, it never flashes,
// and every other event can still be given a pattern. The taps of it are not touched by the light.
func TestLocalNeverFlashesWhateverIsSavedAndTheTapsOfItAreUntouched(t *testing.T) {
	f, clock := lightSetup(t)
	lightOn(t)
	if LightRefusal(Local) == "" || LightRefusal(Task) != "" || LightRefusal(Sent) != "" || LightRefusal(Urgent) != "" {
		t.Fatalf("only local is refused: %q", LightRefusal(Local))
	}
	if LightDefault(Local) != "" {
		t.Fatal("local is not in the default table")
	}
	if err := LightUpdate(func(s *LightSettings) error {
		s.Patterns = map[Event]string{Local: "flash", Task: "blink"} // as a hand edit would leave it
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		Play(Local, Options{})
		*clock = clock.Add(time.Minute)
	}
	if got := flashes(f); len(got) != 0 {
		t.Fatalf("a chosen pattern for local flashed: %v", got)
	}
	if _, err := ResolveLight("flash", Local); !errors.Is(err, errSilent) {
		t.Fatalf("%v", err)
	}
	if name, desc, err := DescribeLight(LightLoad(), Local); name != Off || desc != "" || err != nil {
		t.Fatalf("%q %q %v", name, desc, err)
	}
	if err := LightTest(Local); !errors.Is(err, errSilent) {
		t.Fatalf("a test of local has nothing to flash: %v", err)
	}
	Play(Task, Options{}) // the refusal is local's alone
	if got := flashes(f); len(got) != 1 || got[0] != lightArgs("blink") {
		t.Fatalf("another event still takes a pattern: %v", got)
	}

	// with the taps on too: the tick is made as #149 made it, and the light adds nothing
	turnOn(t)
	f.started = nil
	*clock = clock.Add(time.Minute)
	Play(Local, Options{})
	if len(flashes(f)) != 0 || len(f.started) != 1 {
		t.Fatalf("one faint tap and no flash: %v", f.started)
	}
	Play(Local, Options{}) // the tap's own gap holds as before
	if len(f.started) != 1 {
		t.Fatalf("local's gap: %v", f.started)
	}
}
