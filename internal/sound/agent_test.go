package sound

import (
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/baditaflorin/aivoicebus/internal/config"
)

// agentEvents is what each tap's pattern is on the trackpad, so a test can tell which event was tapped.
func patternOf(t *testing.T, e Event) string {
	t.Helper()
	p, err := Resolve(Default, e)
	if err != nil {
		t.Fatal(err)
	}
	return strings.Join(p.Args, " ")
}

func tappedOnly(t *testing.T, f *fake, e Event) {
	t.Helper()
	if len(f.started) != 1 || !strings.HasSuffix(f.started[0], patternOf(t, e)) {
		t.Fatalf("want exactly one tap of %s (%s), got %v", e, patternOf(t, e), f.started)
	}
}

func hookJSON(session string, more ...string) io.Reader {
	s := `{"session_id":"` + session + `"`
	for _, m := range more {
		s += "," + m
	}
	return strings.NewReader(s + "}")
}

func TestTapMakesTheTapOfTheEventThroughPlay(t *testing.T) {
	f, _ := setup(t)
	if r := Tap(Approval, Options{}); r.Tapped || len(f.started) != 0 || !strings.Contains(r.Why, "sounds are off") {
		t.Fatalf("sounds are off, so no tap and a reason: %+v %v", r, f.started)
	}
	turnOn(t)
	r := Tap(Approval, Options{})
	if !r.Tapped || r.Err != nil || r.String() != "tapped" {
		t.Fatalf("on: %+v", r)
	}
	tappedOnly(t, f, Approval)
	if !strings.Contains(f.started[0], " --level 0.80 ") {
		t.Fatalf("the saved level applies as for every tap: %v", f.started)
	}
}

func TestTapObeysWhatEveryTapObeys(t *testing.T) {
	f, clock := setup(t)
	turnOn(t)
	if err := Update(func(s *Settings) error { s.Patterns = map[Event]string{Approval: "tock"}; return nil }); err != nil {
		t.Fatal(err)
	}
	if r := Tap(Approval, Options{}); !r.Tapped || !strings.HasSuffix(f.started[0], "0.4,8:700,0.6,18") {
		t.Fatalf("the person's pattern for the event: %+v %v", r, f.started)
	}
	f.started = nil

	*clock = clock.Add(time.Minute)
	if err := config.SaveQuiet(config.Quiet{Until: clock.Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	if r := Tap(Done, Options{}); r.Tapped || len(f.started) != 0 || !strings.Contains(r.Why, "quiet hours") {
		t.Fatalf("quiet hours silence it: %+v %v", r, f.started)
	}
	*clock = clock.Add(time.Minute)
	if r := Tap(Done, Options{Urgent: true}); !r.Tapped {
		t.Fatalf("an urgent one gets through quiet hours: %+v", r)
	}
}

// Each reason Tap gives for a silent tap is checked against the real thing: the output must really not have started.
func TestTapSaysWhyNothingWasTappedAndNothingWas(t *testing.T) {
	cases := map[string]struct {
		arrange func(t *testing.T, clock *time.Time)
		want    string
	}{
		"the event is off": {func(t *testing.T, _ *time.Time) {
			if err := Update(func(s *Settings) error { s.Patterns = map[Event]string{Done: Off}; return nil }); err != nil {
				t.Fatal(err)
			}
		}, "pattern of done"},
		"quiet hours": {func(t *testing.T, c *time.Time) {
			if err := config.SaveQuiet(config.Quiet{Until: c.Add(time.Hour)}); err != nil {
				t.Fatal(err)
			}
		}, "quiet hours"},
		"a Focus is on": {func(t *testing.T, _ *time.Time) { writeFocus(t, [2]string{"A", "com.apple.sleep.sleep-mode"}) }, "Sleep"},
		"the helper is not built": {func(t *testing.T, _ *time.Time) { // on `auto` the speakers would stand in: ask for the trackpad
			if err := Update(func(s *Settings) error { s.Output = OutputTrackpad; return nil }); err != nil {
				t.Fatal(err)
			}
			if err := os.Remove(helperPath()); err != nil {
				t.Fatal(err)
			}
		}, "aivoicebus sound setup"},
		"not a Mac": {func(t *testing.T, _ *time.Time) { goos = "linux" }, "macOS only"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			f, clock := setup(t)
			turnOn(t)
			c.arrange(t, clock)
			r := Tap(Done, Options{})
			if r.Tapped || r.Err != nil || len(f.started) != 0 {
				t.Fatalf("nothing may be tapped: %+v %v", r, f.started)
			}
			if !strings.Contains(r.Why, c.want) || !strings.HasPrefix(r.String(), "no tap: ") {
				t.Fatalf("the reason should name %q: %q", c.want, r.Why)
			}
		})
	}
}

// A sandboxed agent that may not start the helper is told so, instead of a silence that looks like success.
func TestTapSaysWhenTheOutputCannotBeStarted(t *testing.T) {
	f, _ := setup(t)
	turnOn(t)
	start = func(c *exec.Cmd) error { return errors.New("fork/exec " + c.Path + ": operation not permitted") }
	r := Tap(Approval, Options{})
	if r.Tapped || r.Err == nil || !strings.Contains(r.String(), "could not start the output: fork/exec") || !strings.Contains(r.String(), "operation not permitted") {
		t.Fatalf("the sandbox's refusal is the answer: %+v", r)
	}
	// Tap puts back the way the output is started: the next caller must reach what was there before it
	start = func(c *exec.Cmd) error { f.started = append(f.started, strings.Join(c.Args, " ")); return nil }
	before := len(f.started)
	Tap(Done, Options{}) // a different event, so the gap does not hold it
	if len(f.started) != before+1 {
		t.Fatalf("a tap after a failed one still works: %v", f.started)
	}
}

func TestTapPutsBackTheWayTheOutputIsStarted(t *testing.T) {
	setup(t)
	turnOn(t)
	before := reflect.ValueOf(start).Pointer()
	Tap(Approval, Options{})
	if reflect.ValueOf(start).Pointer() != before {
		t.Fatal("Tap left its own wrapper in place of the way the output is started")
	}
}

func TestSeveralSessionsTappingTogetherMakeOneTap(t *testing.T) {
	f, clock := setup(t)
	turnOn(t)
	Tap(Done, Options{})
	// another session's process: its own memory of what played is empty, the record on disk is shared
	gapMu.Lock()
	played = map[Event]time.Time{}
	gapMu.Unlock()
	*clock = clock.Add(1500 * time.Millisecond)
	r := Tap(Done, Options{})
	if r.Tapped || len(f.started) != 1 || !strings.Contains(r.Why, "less than 2 seconds ago") {
		t.Fatalf("the second session's tap is the first one: %+v %v", r, f.started)
	}
	if r := Tap(Approval, Options{}); !r.Tapped {
		t.Fatalf("another event is not held back: %+v", r)
	}
	*clock = clock.Add(time.Second)
	gapMu.Lock()
	played = map[Event]time.Time{}
	gapMu.Unlock()
	if r := Tap(Done, Options{}); !r.Tapped {
		t.Fatalf("after the gap it taps again: %+v", r)
	}
}

func TestASilentTapDoesNotUseUpTheGapOfTheNext(t *testing.T) {
	f, clock := setup(t)
	// off: nothing is recorded, so turning sounds on at once is not held back by the tap that did nothing
	Tap(Done, Options{})
	if entries, _ := filepath.Glob(filepath.Join(config.Dir(), config.GapPrefix+"*")); len(entries) != 0 {
		t.Fatalf("a tap that did nothing leaves no record: %v", entries)
	}
	turnOn(t)
	*clock = clock.Add(time.Millisecond)
	if r := Tap(Done, Options{}); !r.Tapped || len(f.started) != 1 {
		t.Fatalf("%+v %v", r, f.started)
	}
}

func TestTheTurnSettingDefaultsToThirtySecondsAndTappingEveryTurnIsExplicit(t *testing.T) {
	for _, c := range []struct {
		secs  int
		min   time.Duration
		every bool
	}{{0, 30 * time.Second, false}, {90, 90 * time.Second, false}, {EveryTurn, 0, true}, {-5, 30 * time.Second, false}} {
		if min, every := (Settings{TurnSecs: c.secs}).Turn(); min != c.min || every != c.every {
			t.Errorf("TurnSecs %d: %v %v, want %v %v", c.secs, min, every, c.min, c.every)
		}
	}
	if min, every := (Settings{}).Turn(); every || min != DefaultTurn {
		t.Fatalf("an empty setting must not tap every turn: %v %v", min, every)
	}
}

// ---- the hooks ----

func TestALongTurnTapsDoneAtItsEndAndAShortOneDoesNot(t *testing.T) {
	f, clock := setup(t)
	turnOn(t)
	start0 := *clock
	if r := AgentHook("claude", TurnStarts, hookJSON("s1")); r.Tapped || len(f.started) != 0 {
		t.Fatalf("the start of a turn makes no sound: %+v %v", r, f.started)
	}
	*clock = start0.Add(10 * time.Second)
	if r := AgentHook("claude", TurnEnds, hookJSON("s1")); r.Tapped || len(f.started) != 0 || !strings.Contains(r.Why, "short turn (10s, under 30s)") {
		t.Fatalf("a ten-second turn: %+v %v", r, f.started)
	}

	*clock = start0.Add(time.Minute)
	AgentHook("claude", TurnStarts, hookJSON("s1"))
	*clock = start0.Add(time.Minute + 29*time.Second + 900*time.Millisecond)
	if r := AgentHook("claude", TurnEnds, hookJSON("s1")); r.Tapped || len(f.started) != 0 {
		t.Fatalf("just under the time: %+v %v", r, f.started)
	}

	*clock = start0.Add(10 * time.Minute)
	AgentHook("claude", TurnStarts, hookJSON("s1"))
	*clock = start0.Add(10*time.Minute + 30*time.Second)
	if r := AgentHook("claude", TurnEnds, hookJSON("s1")); !r.Tapped {
		t.Fatalf("exactly the time counts: %+v", r)
	}
	tappedOnly(t, f, Done)
}

func TestTheTimeAShortTurnIsMeasuredAgainstIsTheOneThePersonSet(t *testing.T) {
	f, clock := setup(t)
	turnOn(t)
	if err := Update(func(s *Settings) error { s.TurnSecs = 120; return nil }); err != nil {
		t.Fatal(err)
	}
	t0 := *clock
	AgentHook("claude", TurnStarts, hookJSON("s"))
	*clock = t0.Add(90 * time.Second)
	if AgentHook("claude", TurnEnds, hookJSON("s")).Tapped {
		t.Fatalf("90s is short when the person said 2 minutes: %v", f.started)
	}
	AgentHook("claude", TurnStarts, hookJSON("s"))
	*clock = t0.Add(90*time.Second + 121*time.Second)
	if !AgentHook("claude", TurnEnds, hookJSON("s")).Tapped {
		t.Fatal("121s is long enough")
	}
}

func TestEveryTurnTapsOnlyWhenThePersonAskedForIt(t *testing.T) {
	f, clock := setup(t)
	turnOn(t)
	AgentHook("claude", TurnStarts, hookJSON("s"))
	*clock = clock.Add(2 * time.Second)
	if AgentHook("claude", TurnEnds, hookJSON("s")).Tapped {
		t.Fatal("a two-second turn taps nothing by default")
	}
	if err := Update(func(s *Settings) error { s.TurnSecs = EveryTurn; return nil }); err != nil {
		t.Fatal(err)
	}
	AgentHook("claude", TurnStarts, hookJSON("s"))
	*clock = clock.Add(2 * time.Second)
	if r := AgentHook("claude", TurnEnds, hookJSON("s")); !r.Tapped {
		t.Fatalf("every turn: %+v", r)
	}
	*clock = clock.Add(5 * time.Second)
	if r := AgentHook("claude", TurnEnds, hookJSON("other")); !r.Tapped { // not even a start on record
		t.Fatalf("every turn means every one: %+v", r)
	}
	if len(f.started) != 2 {
		t.Fatalf("two taps: %v", f.started)
	}
}

func TestATurnWithNoStartOnRecordIsNotGuessedAt(t *testing.T) {
	f, clock := setup(t)
	turnOn(t)
	if r := AgentHook("claude", TurnEnds, hookJSON("running-before-the-hooks")); r.Tapped || !strings.Contains(r.Why, "no start of this turn on record") {
		t.Fatalf("a session that was already running: %+v", r)
	}
	// a long turn that ended and was counted, then a background task woke the session: no prompt, no start
	AgentHook("claude", TurnStarts, hookJSON("s"))
	*clock = clock.Add(time.Minute)
	if !AgentHook("claude", TurnEnds, hookJSON("s")).Tapped {
		t.Fatal("the long turn taps")
	}
	*clock = clock.Add(time.Hour)
	if r := AgentHook("claude", TurnEnds, hookJSON("s")); r.Tapped || len(f.started) != 1 {
		t.Fatalf("an hour later a turn nobody prompted must not be measured from the old prompt: %+v %v", r, f.started)
	}
}

func TestSessionsAndToolsKeepTheirOwnClocks(t *testing.T) {
	f, clock := setup(t)
	turnOn(t)
	t0 := *clock
	AgentHook("claude", TurnStarts, hookJSON("a"))
	*clock = t0.Add(25 * time.Second)
	AgentHook("claude", TurnStarts, hookJSON("b"))
	AgentHook("codex", TurnStarts, hookJSON("a")) // the same id in another tool is another session
	*clock = t0.Add(40 * time.Second)
	if AgentHook("claude", TurnEnds, hookJSON("b")).Tapped {
		t.Fatalf("b began 15s ago: %v", f.started)
	}
	if !AgentHook("claude", TurnEnds, hookJSON("a")).Tapped {
		t.Fatal("a began 40s ago")
	}
	*clock = t0.Add(50 * time.Second)
	if AgentHook("codex", TurnEnds, hookJSON("a")).Tapped {
		t.Fatalf("codex's a began 25s ago, not with claude's a: %v", f.started)
	}
}

func TestASubagentEndingIsNotTheEndOfThePersonsWait(t *testing.T) {
	f, clock := setup(t)
	turnOn(t)
	AgentHook("claude", TurnStarts, hookJSON("s"))
	*clock = clock.Add(2 * time.Minute)
	if r := AgentHook("claude", TurnEnds, hookJSON("s", `"agent_id":"sub-1"`)); r.Tapped || !strings.Contains(r.Why, "subagent") {
		t.Fatalf("a subagent finished: %+v", r)
	}
	if !AgentHook("claude", TurnEnds, hookJSON("s")).Tapped || len(f.started) != 1 {
		t.Fatalf("the main turn's end still taps, once, after the subagent's: %v", f.started)
	}
}

func TestAStopThatContinuesTheTurnIsNotCountedAgain(t *testing.T) {
	f, clock := setup(t)
	turnOn(t)
	if err := Update(func(s *Settings) error { s.TurnSecs = EveryTurn; return nil }); err != nil {
		t.Fatal(err)
	}
	AgentHook("claude", TurnStarts, hookJSON("s"))
	*clock = clock.Add(time.Minute)
	if !AgentHook("claude", TurnEnds, hookJSON("s", `"stop_hook_active":false`)).Tapped {
		t.Fatal("the first stop taps")
	}
	*clock = clock.Add(10 * time.Second)
	if r := AgentHook("claude", TurnEnds, hookJSON("s", `"stop_hook_active":true`)); r.Tapped || len(f.started) != 1 {
		t.Fatalf("the agent went on because a stop hook said so: %+v %v", r, f.started)
	}
}

func TestOnlyWhatAsksSomethingOfThePersonTapsApproval(t *testing.T) {
	cases := []struct {
		tool, json string
		taps       bool
	}{
		{"claude", `"notification_type":"permission_prompt","message":"Claude needs your permission to use Bash"`, true},
		{"claude", `"notification_type":"elicitation_dialog"`, true},
		{"claude", `"notification_type":"agent_needs_input"`, true},
		{"claude", `"notification_type":"idle_prompt","message":"Claude is waiting for your input"`, false}, // a reminder, not a request
		{"claude", `"notification_type":"auth_success"`, false},
		{"claude", `"notification_type":"agent_completed"`, false},
		{"claude", `"notification_type":"a_type_added_next_year"`, false}, // silent until it is added here
		{"claude", `"message":"Claude is waiting for your input"`, false}, // an older Claude Code sent no type
		{"claude", `"message":"Claude needs your permission to use Edit"`, true},
		{"claude", `"message":""`, true},
		{"codex", `"hook_event_name":"PermissionRequest","tool_name":"Bash"`, true}, // Codex runs it only to ask
		{"gemini", `"notification_type":"ToolPermission"`, true},
		{"gemini", `"notification_type":"Info"`, false},
	}
	for _, c := range cases {
		f, _ := setup(t)
		turnOn(t)
		r := AgentHook(c.tool, NeedsYou, hookJSON("s", c.json))
		if r.Tapped != c.taps || (len(f.started) == 1) != c.taps {
			t.Errorf("%s %s: tapped %v, want %v (%+v)", c.tool, c.json, r.Tapped, c.taps, r)
		}
		if c.taps {
			tappedOnly(t, f, Approval)
		}
	}
}

func TestAHookNeverFailsOnWhatItIsGiven(t *testing.T) {
	f, _ := setup(t)
	turnOn(t)
	for _, in := range []io.Reader{nil, strings.NewReader(""), strings.NewReader("not json"), strings.NewReader(`[1,2]`), strings.NewReader(`{"session_id":12}`), strings.NewReader(`{`)} {
		for _, m := range []Moment{TurnStarts, NeedsYou, TurnEnds, "bogus"} {
			AgentHook("claude", m, in) // must not panic; no assertion on the tap
		}
	}
	_ = f
}

func TestAHookDoesNotWaitForAToolThatNeverClosesItsInput(t *testing.T) {
	setup(t)
	turnOn(t)
	old := stdinWait
	stdinWait = 30 * time.Millisecond
	defer func() { stdinWait = old }()
	pr, pw := io.Pipe()
	defer pw.Close()
	done := make(chan TapResult, 1)
	go func() { done <- AgentHook("claude", NeedsYou, pr) }()
	select {
	case r := <-done:
		if !r.Tapped { // no input says nothing against it: a permission prompt is still one
			t.Fatalf("%+v", r)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the hook waited on a pipe nobody closes")
	}
}

func TestHooksKeepNoRecordWhileSoundsAreOff(t *testing.T) {
	h := t.TempDir()
	f, _ := setup(t)
	t.Setenv("HOME", h)
	AgentHook("claude", TurnStarts, hookJSON("s"))
	if _, err := os.Stat(filepath.Join(config.Dir(), config.TurnsDir)); err == nil {
		t.Fatal("with sounds off a prompt writes nothing")
	}
	if r := AgentHook("claude", NeedsYou, hookJSON("s")); r.Tapped || len(f.started) != 0 {
		t.Fatalf("%+v", r)
	}
}

func TestAHookStaysSilentInQuietHours(t *testing.T) {
	f, clock := setup(t)
	turnOn(t)
	if err := config.SaveQuiet(config.Quiet{Until: clock.Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	AgentHook("claude", TurnStarts, hookJSON("s"))
	*clock = clock.Add(5 * time.Minute)
	if AgentHook("claude", TurnEnds, hookJSON("s")).Tapped || len(f.started) != 0 {
		t.Fatalf("quiet hours silence a long turn's end too: %v", f.started)
	}
}

func TestParseMoment(t *testing.T) {
	for in, want := range map[string]Moment{"prompt": TurnStarts, " NEEDS ": NeedsYou, "done": TurnEnds} {
		if m, ok := ParseMoment(in); !ok || m != want {
			t.Errorf("%q: %v %v", in, m, ok)
		}
	}
	if _, ok := ParseMoment("stop"); ok {
		t.Error("stop is a tool's name for it, not a moment")
	}
}

// ---- the keyboard light is an output of the same taps ----

// With the trackpad off and the keyboard light on, an agent that needs the person still reaches them: `tap` and the
// hooks asked only whether the trackpad was on, so a Mac with just the light did nothing at all.
func TestTapReachesTheKeyboardLightWhenOnlyTheLightIsOn(t *testing.T) {
	f, clock := lightSetup(t)
	if r := Tap(Approval, Options{}); r.Tapped || len(f.started) != 0 || !strings.Contains(r.Why, "keyboard light") || !strings.Contains(r.Why, "aivoicebus light on") {
		t.Fatalf("both off: no tap, and the reason names the light too: %+v %v", r, f.started)
	}
	lightOn(t)
	*clock = clock.Add(time.Minute)
	r := Tap(Approval, Options{})
	if !r.Tapped || r.Err != nil {
		t.Fatalf("the light alone is an output: %+v", r)
	}
	if got := flashes(f); len(f.started) != 1 || len(got) != 1 || got[0] != lightArgs("breathe") {
		t.Fatalf("one flash of the event's own pattern, no trackpad: %v", f.started)
	}

	// what needs nobody has no flash by default: the person is told why, and the tap of it is the trackpad's alone
	f.started = nil
	*clock = clock.Add(time.Minute)
	r = Tap(Done, Options{})
	if r.Tapped || len(f.started) != 0 || !strings.Contains(r.Why, "sounds are off") || !strings.Contains(r.Why, "no pattern for done") || !strings.Contains(r.Why, "aivoicebus light set done") {
		t.Fatalf("done does not flash unless asked: %+v %v", r, f.started)
	}
	if err := LightUpdate(func(s *LightSettings) error { s.Patterns = map[Event]string{Done: "blink"}; return nil }); err != nil {
		t.Fatal(err)
	}
	*clock = clock.Add(time.Minute)
	if r = Tap(Done, Options{}); !r.Tapped || len(flashes(f)) != 1 || flashes(f)[0] != lightArgs("blink") {
		t.Fatalf("done flashes once the person gives it a pattern: %+v %v", r, f.started)
	}

	// the light's own gap (several seconds, kept across processes) is longer than the tap's two: said, not guessed
	f.started = nil
	*clock = clock.Add(3 * time.Second) // past the 2 s of Tap, inside the 5 s of the light
	r = Tap(Done, Options{})
	if r.Tapped || len(f.started) != 0 || !strings.Contains(r.Why, "flashed for done less than 5s ago") {
		t.Fatalf("a flash 3 s after the last one is the same flash: %+v %v", r, f.started)
	}
}

// With both on, one tap is the flash and the tap, as every other event is.
func TestTapMakesBothOutputsWhenBothAreOn(t *testing.T) {
	f, _ := lightSetup(t)
	haveAfplay = func() bool { return false }
	if err := Update(func(s *Settings) error { s.On, s.Output = true, OutputTrackpad; return nil }); err != nil {
		t.Fatal(err)
	}
	lightOn(t)
	if r := Tap(Approval, Options{}); !r.Tapped || len(f.started) != 2 || len(flashes(f)) != 1 || !strings.HasSuffix(f.started[1], patternOf(t, Approval)) {
		t.Fatalf("the flash, then the tap: %+v %v", r, f.started)
	}
}

// Quiet hours and a Focus hold the light back as they do the trackpad, and the reason is theirs, not the light's.
func TestTapKeepsTheLightDarkInQuietHoursAndSaysSo(t *testing.T) {
	f, clock := lightSetup(t)
	lightOn(t)
	if err := config.SaveQuiet(config.Quiet{Until: clock.Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	if r := Tap(Approval, Options{}); r.Tapped || len(f.started) != 0 || !strings.Contains(r.Why, "quiet hours") {
		t.Fatalf("quiet hours: %+v %v", r, f.started)
	}
	*clock = clock.Add(time.Minute)
	if r := Tap(Approval, Options{Urgent: true}); !r.Tapped || len(flashes(f)) != 1 {
		t.Fatalf("urgent gets through: %+v %v", r, f.started)
	}
}

// A light that cannot flash (not a Mac, no helper) is a reason, never an error of the caller's.
func TestTapSaysWhyTheLightCannotFlash(t *testing.T) {
	f, _ := lightSetup(t)
	lightOn(t)
	goos = "linux"
	r := Tap(Approval, Options{})
	if r.Tapped || r.Err != nil || len(f.started) != 0 || !strings.Contains(r.Why, "macOS only") {
		t.Fatalf("not a Mac: %+v %v", r, f.started)
	}
}

// The hooks follow: a long turn that ends while only the light is on flashes what the person chose for it, an
// approval flashes by default, and a prompt still notes the start.
func TestTheHooksWorkWithOnlyTheKeyboardLightOn(t *testing.T) {
	f, clock := lightSetup(t)
	lightOn(t)
	if r := AgentHook("claude", NeedsYou, hookJSON("s1", `"notification_type":"permission_prompt"`)); !r.Tapped || len(flashes(f)) != 1 || flashes(f)[0] != lightArgs("breathe") {
		t.Fatalf("a permission prompt flashes the light: %+v %v", r, f.started)
	}
	if err := LightUpdate(func(s *LightSettings) error { s.Patterns = map[Event]string{Done: "twice"}; return nil }); err != nil {
		t.Fatal(err)
	}
	f.started = nil
	AgentHook("claude", TurnStarts, hookJSON("s1"))
	*clock = clock.Add(40 * time.Second)
	if r := AgentHook("claude", TurnEnds, hookJSON("s1")); !r.Tapped || len(flashes(f)) != 1 || flashes(f)[0] != lightArgs("twice") {
		t.Fatalf("the end of a 40 s turn flashes what the person chose for done: %+v %v", r, f.started)
	}
	f.started = nil
	AgentHook("claude", TurnStarts, hookJSON("s1"))
	*clock = clock.Add(5 * time.Second)
	if r := AgentHook("claude", TurnEnds, hookJSON("s1")); r.Tapped || len(f.started) != 0 {
		t.Fatalf("a short turn still does not: %+v %v", r, f.started)
	}
	// and with neither output on, nothing is written or started (as before)
	if err := LightUpdate(func(s *LightSettings) error { s.On = false; return nil }); err != nil {
		t.Fatal(err)
	}
	if r := AgentHook("claude", TurnStarts, hookJSON("s2")); r.Tapped {
		t.Fatalf("%+v", r)
	}
	if _, ok := config.TakeTurnStart("claude\x00s2"); ok {
		t.Fatal("with every output off a prompt writes nothing")
	}
}
