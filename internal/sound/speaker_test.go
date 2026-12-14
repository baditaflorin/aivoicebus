package sound

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func setOutput(t *testing.T, out string) {
	t.Helper()
	if err := Update(func(s *Settings) error { s.On, s.Output = true, out; return nil }); err != nil {
		t.Fatal(err)
	}
}

func TestParseOutput(t *testing.T) {
	for _, in := range []string{"auto", "Trackpad", " SPEAKER ", "both"} {
		if _, ok := ParseOutput(in); !ok {
			t.Errorf("%q is an output", in)
		}
	}
	if _, ok := ParseOutput("headphones"); ok {
		t.Error("headphones is not")
	}
	if (Settings{}).output() != OutputAuto || (Settings{Output: "nonsense"}).output() != OutputAuto {
		t.Error("no setting, or one nobody understands, is auto")
	}
}

func TestAutoTapsTheTrackpadWhenThereIsOneAndNeverTouchesTheSpeakers(t *testing.T) {
	f, _ := setup(t)
	setOutput(t, "")
	Play(Sent, Options{})
	if len(f.started) != 1 || strings.Contains(f.started[0], "afplay") || len(f.probes) != 1 {
		t.Fatalf("a Mac with a haptic trackpad taps it: %v probes %v", f.started, f.probes)
	}
}

func TestAutoFallsBackToTheSpeakersOnAMacWithNoHapticTrackpad(t *testing.T) {
	f, clock := setup(t)
	setOutput(t, OutputAuto)
	f.probeOut, f.probeErr = "aivoicebus-haptic: the trackpad has no haptic motor (it needs Force Touch)\n", errors.New("exit status 5") // an iMac with a Magic Mouse
	for _, e := range Events {
		Play(e, Options{})
		*clock = clock.Add(time.Second)
	}
	if len(f.started) != len(Events) {
		t.Fatalf("%v", f.started)
	}
	// each event's own sound: the pattern it taps by default has a system sound of its own
	// (Local is the faint one: Pop again, at 35% of the volume; the rest are at the saved level)
	for i, want := range []string{"Pop.aiff", "Glass.aiff", "Funk.aiff", "Hero.aiff", "Sosumi.aiff", "Basso.aiff", "Morse.aiff", "Purr.aiff", "Frog.aiff", "Ping.aiff", "Pop.aiff", "Bottle.aiff", "Blow.aiff", "Tink.aiff", "Submarine.aiff"} {
		level := "afplay -v 0.80 "
		if Events[i] == Local {
			level = "afplay -v 0.28 "
		}
		if !strings.HasPrefix(f.started[i], level) || filepath.Base(f.started[i]) != want {
			t.Errorf("event %d (%s): %s, want %s... %s", i, Events[i], f.started[i], level, want)
		}
	}
	if len(f.probes) != 1 {
		t.Errorf("the answer is kept for a minute, not asked for every tap: %d probes", len(f.probes))
	}
	*clock = clock.Add(2 * time.Minute)
	Play(Sent, Options{})
	if len(f.probes) != 2 {
		t.Errorf("after a minute it asks again (a Magic Trackpad may have been plugged in): %d probes", len(f.probes))
	}
}

func TestSpeakerOnlyNeverNeedsTheHelperOrDeveloperTools(t *testing.T) {
	f, _ := setup(t)
	setOutput(t, OutputSpeaker)
	if err := removeHelper(t); err != nil { // an iMac with no Xcode: nothing was ever built
		t.Fatal(err)
	}
	Play(Retracted, Options{})
	if len(f.started) != 1 || filepath.Base(f.started[0]) != "Funk.aiff" || len(f.probes) != 0 {
		t.Fatalf("%v probes %v", f.started, f.probes)
	}
	if err := Update(func(s *Settings) error { s.Level = 0.5; return nil }); err != nil {
		t.Fatal(err)
	}
	f.started = nil
	Play(Sent, Options{})
	if !strings.HasPrefix(f.started[0], "afplay -v 0.50 ") {
		t.Fatalf("the level is the player's volume: %v", f.started)
	}
}

func TestTrackpadOnlyStaysSilentWhereThereIsNoTrackpad(t *testing.T) {
	f, _ := setup(t)
	setOutput(t, OutputTrackpad)
	f.probeErr = errors.New("exit status 4")
	if err := removeHelper(t); err != nil {
		t.Fatal(err)
	}
	Play(Sent, Options{})
	if len(f.started) != 0 {
		t.Fatalf("trackpad means trackpad: %v", f.started)
	}
	if err := Test(Sent); err == nil || !strings.Contains(err.Error(), "sound setup") {
		t.Fatalf("and a person is told what is missing: %v", err)
	}
}

func TestBothTapsAndPlaysAndDegradesToWhatIsThere(t *testing.T) {
	f, _ := setup(t)
	setOutput(t, OutputBoth)
	Play(Sent, Options{})
	if len(f.started) != 2 || strings.Contains(f.started[0], "afplay") || !strings.Contains(f.started[1], "afplay") {
		t.Fatalf("the trackpad and the speakers: %v", f.started)
	}
	if err := removeHelper(t); err != nil {
		t.Fatal(err)
	}
	f.started = nil
	gapMu.Lock()
	played = map[Event]time.Time{}
	gapMu.Unlock()
	Play(Sent, Options{})
	if len(f.started) != 1 || !strings.Contains(f.started[0], "afplay") {
		t.Fatalf("with no helper only the speakers: %v", f.started)
	}
}

func TestATestThroughTheSpeakersSaysWhenThePlayerFails(t *testing.T) {
	f, _ := setup(t)
	setOutput(t, OutputSpeaker)
	f.runOut, f.runErr = "Error: AudioFileOpen failed\n", errors.New("exit status 1")
	if err := Test(Received); err == nil || !strings.Contains(err.Error(), "the speaker player failed: Error: AudioFileOpen failed") {
		t.Fatalf("%v", err)
	}
	f.runOut, f.runErr = "", nil
	if err := Test(Received); err != nil || len(f.ran) != 2 || !strings.HasPrefix(f.ran[1], "afplay ") {
		t.Fatalf("%v %v", err, f.ran)
	}
	haveAfplay = func() bool { return false }
	if err := Test(Received); err == nil || !strings.Contains(err.Error(), "no `afplay`") {
		t.Fatalf("%v", err)
	}
}

func TestATestWithBothHalvesFailedIsAnErrorButOneHalfIsEnough(t *testing.T) {
	f, _ := setup(t)
	setOutput(t, OutputBoth)
	f.runOut, f.runErr = "x\n", errors.New("exit status 1")
	if err := Test(Sent); err == nil {
		t.Fatal("both failed")
	}
	// only the speaker half works: the helper is gone
	f.runOut, f.runErr = "", nil
	if err := removeHelper(t); err != nil {
		t.Fatal(err)
	}
	if err := Test(Sent); err != nil {
		t.Fatalf("one half is a tap: %v", err)
	}
}

func TestUsingSaysWhatTheSettingComesToHere(t *testing.T) {
	f, _ := setup(t)
	cases := []struct {
		out      string
		trackpad bool
		afplay   bool
		wantUse  string
		whyHas   string
	}{
		{OutputAuto, true, true, "trackpad", ""},
		{OutputAuto, false, true, "speaker", "no haptic trackpad here"},
		{OutputAuto, false, false, "none", "afplay"},
		{OutputTrackpad, false, true, "none", "trackpad:"},
		{OutputSpeaker, true, true, "speaker", ""},
		{OutputBoth, true, true, "trackpad and speaker", ""},
		{OutputBoth, false, true, "speaker", "trackpad:"},
		{OutputBoth, true, false, "trackpad", "afplay"},
	}
	for _, c := range cases {
		f.probes, f.probeErr = nil, nil
		if !c.trackpad {
			f.probeOut, f.probeErr = "aivoicebus-haptic: no trackpad found\n", errors.New("exit status 4")
		} else {
			f.probeOut = "trackpad id=1 builtin=1\n"
		}
		haveAfplay = func() bool { return c.afplay }
		probeMu.Lock()
		probeAt = time.Time{}
		probeMu.Unlock()
		use, why := Using(Settings{Output: c.out})
		if use != c.wantUse || !strings.Contains(why, c.whyHas) {
			t.Errorf("%+v: %q (%s)", c, use, why)
		}
	}
	goos = "linux"
	if use, why := Using(Settings{}); use != "none" || !strings.Contains(why, "macOS only") {
		t.Errorf("%q %s", use, why)
	}
}

func TestEveryPatternHasItsOwnSystemSound(t *testing.T) {
	setup(t)
	seen := map[string]string{}
	for _, p := range presets {
		name := SpeakerSound(p.Name)
		if name == "" {
			t.Errorf("%s has no system sound", p.Name)
			continue
		}
		// pat is tick made fainter (Local taps it at a third of the volume): the same sound. macOS has fourteen sounds and
		// the program more patterns than that, so latch (two light clicks) shares tock's Tink: the one pair left to share.
		if other, dup := seen[name]; dup && !(p.Name == "pat" && other == "tick") && !(p.Name == "latch" && other == "tock") {
			t.Errorf("%s and %s share %s: two patterns that feel different must sound different", p.Name, other, name)
		}
		seen[name] = p.Name
		if _, err := speakerCommand(Settings{}, p); err != nil {
			t.Errorf("%s: %v", p.Name, err)
		}
	}
}

func TestAMissingSystemSoundIsSaidNotPlayed(t *testing.T) {
	setup(t)
	systemSounds = filepath.Join(t.TempDir(), "nowhere")
	if _, err := speakerCommand(Settings{}, presets[0]); err == nil || !strings.Contains(err.Error(), "is not at") {
		t.Fatalf("%v", err)
	}
}

// removeHelper deletes the built helper of the pretend Mac: it was never built, or this is a release that has not been set up.
func removeHelper(t *testing.T) error {
	t.Helper()
	return os.Remove(helperPath())
}
