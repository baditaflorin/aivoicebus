package sound

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/baditaflorin/aivoicebus/internal/config"
)

// A burst's length as the helper plays it: the longest of its thump and its tones.
func burstMS(t *testing.T, arg string) float64 {
	t.Helper()
	parts := strings.Split(arg, ":")
	var base, ms float64
	if n, _ := sscan(parts[0], &base, &ms); n != 2 {
		t.Fatalf("burst %q", arg)
	}
	for _, tone := range parts[1:] {
		var hz, amp, tms float64
		if n, _ := sscan(tone, &hz, &amp, &tms); n != 3 {
			t.Fatalf("tone %q", tone)
		}
		ms = max(ms, tms)
	}
	return ms
}

func TestLocalIsAKnownEventWithItsOwnQuietPattern(t *testing.T) {
	if e, ok := ParseEvent(" LOCAL "); !ok || e != Local {
		t.Fatalf("local is an event a person can name: %q %v", e, ok)
	}
	p, err := Resolve(Default, Local)
	if err != nil || p.Name != "pat" {
		t.Fatalf("local's own pattern: %v %v", p, err)
	}
	if len(p.Args) != 1 || strings.HasPrefix(p.Args[0], "wait:") {
		t.Fatalf("a single tick, no rhythm: %v", p.Args)
	}
	// very short: at most about 12 ms, and shorter than the tick it is fainter than
	tick, _ := Resolve(Default, Sent)
	if got, ref := burstMS(t, p.Args[0]), burstMS(t, tick.Args[0]); got > 12 || got >= ref {
		t.Errorf("pat is %.0f ms, tick %.0f ms: a very short tick is at most 12", got, ref)
	}
	// high: its tone is as high as the table goes (so a voice cannot take it past the helper's 4 kHz), and
	// fainter than the tick's by its own numbers, apart from the strength of the event
	var hz, amp, ms, base, bms, tickHz, tickAmp, tickBase float64
	parts := strings.Split(p.Args[0], ":")
	sscan(parts[0], &base, &bms)
	sscan(parts[1], &hz, &amp, &ms)
	tparts := strings.Split(tick.Args[0], ":")
	sscan(tparts[0], &tickBase, &bms)
	sscan(tparts[1], &tickHz, &tickAmp, &ms)
	if hz < tickHz || hz > 2200 || amp >= tickAmp || base >= tickBase {
		t.Errorf("pat %vHz amp %v thump %v; tick %vHz amp %v thump %v", hz, amp, base, tickHz, tickAmp, tickBase)
	}
	if k := Local.Strength(); k < 0.3 || k > 0.4 {
		t.Errorf("local taps at about a third of the saved level, not %v", k)
	}
	for _, e := range Events {
		if e != Local && e.Strength() != 1 {
			t.Errorf("%s: only local is fainter; every other event taps at the saved level", e)
		}
	}
	if !strings.Contains(Local.When(), "sessions of this Mac") {
		t.Errorf("%q", Local.When())
	}
}

func TestLocalTapsAtAThirdOfTheSavedLevelAndNothingElseDoes(t *testing.T) {
	f, clock := setup(t)
	turnOn(t)
	Play(Sent, Options{})
	*clock = clock.Add(2 * time.Second)
	Play(Local, Options{})
	*clock = clock.Add(2 * time.Second)
	if len(f.started) != 2 {
		t.Fatalf("%v", f.started)
	}
	if lv, _ := levelAndArgs(f.started[0]); lv != "0.80" {
		t.Errorf("sent is at the saved level: %s", lv)
	}
	if lv, args := levelAndArgs(f.started[1]); lv != "0.28" || args != "0.2,3:2200,0.4,8" {
		t.Errorf("local is 0.35 of 0.80, in its own pattern: %s %s", lv, args)
	}
	// it follows the saved level
	if err := Update(func(s *Settings) error { s.Level = 0.6; return nil }); err != nil {
		t.Fatal(err)
	}
	Play(Local, Options{})
	if lv, _ := levelAndArgs(f.started[2]); lv != "0.21" {
		t.Errorf("0.35 of 0.6: %s", lv)
	}
}

func TestTheHelperNeverGetsALevelUnderItsFloor(t *testing.T) {
	f, _ := setup(t)
	turnOn(t)
	if err := Update(func(s *Settings) error { s.Level = MinLevel; return nil }); err != nil {
		t.Fatal(err)
	}
	Play(Local, Options{})
	if lv, _ := levelAndArgs(f.started[0]); lv != "0.10" { // 0.1 x 0.35 would be refused: --level is from 0.1 to 1
		t.Errorf("the faintest the helper takes: %s", lv)
	}
}

// What the event is, not the pattern, makes it faint: a person who gives local the tick still gets a quiet tick.
func TestAChosenPatternForLocalStaysQuiet(t *testing.T) {
	f, _ := setup(t)
	turnOn(t)
	if err := Update(func(s *Settings) error { s.Patterns = map[Event]string{Local: "thud"}; return nil }); err != nil {
		t.Fatal(err)
	}
	Play(Local, Options{})
	if lv, args := levelAndArgs(f.started[0]); lv != "0.28" || args != "0.3,14:130,0.7,60" {
		t.Errorf("%s %s", lv, args)
	}
	// and the faint pattern given to another event is not made fainter: the strength belongs to the event
	if err := Update(func(s *Settings) error { s.Patterns = map[Event]string{Received: "pat"}; return nil }); err != nil {
		t.Fatal(err)
	}
	Play(Received, Options{})
	if lv, args := levelAndArgs(f.started[1]); lv != "0.80" || args != "0.2,3:2200,0.4,8" {
		t.Errorf("%s %s", lv, args)
	}
}

func TestLocalOnTheSpeakersIsTheQuietestSystemSoundAtAThirdOfTheVolume(t *testing.T) {
	f, clock := setup(t)
	setOutput(t, OutputSpeaker)
	Play(Sent, Options{})
	*clock = clock.Add(2 * time.Second)
	Play(Local, Options{})
	if len(f.started) != 2 || !strings.HasPrefix(f.started[0], "afplay -v 0.80 ") || !strings.HasPrefix(f.started[1], "afplay -v 0.28 ") {
		t.Fatalf("%v", f.started)
	}
	if filepath.Base(f.started[1]) != "Pop.aiff" {
		t.Errorf("the quietest of macOS's own sounds: %s", f.started[1])
	}
	// both: the trackpad half and the speaker half are each at a third
	setOutput(t, OutputBoth)
	*clock = clock.Add(2 * time.Second)
	Play(Local, Options{})
	if len(f.started) != 4 || !strings.Contains(f.started[2], "--level 0.28 ") || !strings.HasPrefix(f.started[3], "afplay -v 0.28 ") {
		t.Fatalf("%v", f.started)
	}
}

func TestATestOfLocalFeelsAsTheRealTapDoes(t *testing.T) {
	f, _ := setup(t)
	if err := Test(Local); err != nil {
		t.Fatal(err)
	}
	if len(f.ran) != 1 || !strings.Contains(f.ran[0], "--level 0.28 0.2,3:2200,0.4,8") {
		t.Fatalf("`sound test local` plays what a local tap plays: %v", f.ran)
	}
	if err := TestVoice(Local, "imac"); err != nil {
		t.Fatal(err)
	}
	if lv, _ := levelAndArgs(f.ran[1]); lv != "0.28" {
		t.Errorf("a voiced test of it too: %v", f.ran)
	}
	// a pattern tried by name has no event, so it is heard at the saved level
	if err := TestPattern(presets[len(presets)-1]); err != nil {
		t.Fatal(err)
	}
	if lv, _ := levelAndArgs(f.ran[2]); lv != "0.80" {
		t.Errorf("%v", f.ran)
	}
}

func TestDescribeSaysLocalIsFainter(t *testing.T) {
	setup(t)
	name, desc, err := Describe(Settings{}, Local)
	if err != nil || name != "pat" || !strings.Contains(desc, "very short") || !strings.HasSuffix(desc, "at 35% of the level") {
		t.Errorf("%q %q %v", name, desc, err)
	}
	if _, desc, _ := Describe(Settings{}, Sent); strings.Contains(desc, "% of the level") {
		t.Errorf("only a fainter event says so: %q", desc)
	}
	if name, desc, err := Describe(Settings{Patterns: map[Event]string{Local: Off}}, Local); err != nil || name != Off || desc != "" {
		t.Errorf("off is off: %q %q %v", name, desc, err)
	}
}

func TestLocalHasALongerGapSoBusyChatterIsAPatterNotABuzz(t *testing.T) {
	f, clock := setup(t)
	turnOn(t)
	if Local.Gap() < time.Second || Local.Gap() > 2*time.Second || Sent.Gap() != minGap || Received.Gap() != minGap {
		t.Fatalf("about 1.5 s for local, 0.4 s for the rest: %v %v", Local.Gap(), Sent.Gap())
	}
	Play(Local, Options{})
	for i := 0; i < 3; i++ { // a busy conversation: a message every half second
		*clock = clock.Add(500 * time.Millisecond)
		Play(Local, Options{})
	}
	if len(f.started) != 2 { // at 0 and at 1.5 s
		t.Fatalf("a tick every 1.5 s at most: %d taps", len(f.started))
	}
	// the same pace of a plain event is not held back like that
	Play(Received, Options{})
	*clock = clock.Add(minGap + time.Millisecond)
	Play(Received, Options{})
	if len(f.started) != 4 {
		t.Fatalf("received keeps its 0.4 s: %d taps", len(f.started))
	}
}

func TestADifferentEventGoesThroughAtOnceInTheMiddleOfLocalChatter(t *testing.T) {
	f, clock := setup(t)
	turnOn(t)
	Play(Local, Options{})
	*clock = clock.Add(100 * time.Millisecond)
	Play(Approval, Options{}) // what the person must know is never held back by chatter
	Play(Local, Options{})    // while the chatter still is
	*clock = clock.Add(100 * time.Millisecond)
	Play(Urgent, Options{Urgent: true})
	if len(f.started) != 3 {
		t.Fatalf("local, approval, urgent; not the second local: %v", f.started)
	}
	if !strings.Contains(f.started[1], "wait:110") { // the knock
		t.Errorf("%v", f.started[1])
	}
}

// Each hook, command and listener is a process of its own, so the gap is also kept in a file: a conversation in
// which every message is read or sent by another process is as soft as one in a single process.
func TestTheLongGapIsKeptAcrossProcesses(t *testing.T) {
	f, clock := setup(t)
	turnOn(t)
	forgetProcessMemory := func() {
		gapMu.Lock()
		played = map[Event]time.Time{}
		gapMu.Unlock()
	}
	Play(Local, Options{})
	forgetProcessMemory() // another process: it has not tapped anything yet
	*clock = clock.Add(time.Second)
	Play(Local, Options{})
	if len(f.started) != 1 {
		t.Fatalf("another process tapped a second ago: %v", f.started)
	}
	forgetProcessMemory()
	*clock = clock.Add(600 * time.Millisecond) // 1.6 s after the first
	Play(Local, Options{})
	if len(f.started) != 2 {
		t.Fatalf("after the gap it taps: %v", f.started)
	}
	// the other events keep to their own process: nothing is written for them
	forgetProcessMemory()
	Play(Sent, Options{})
	forgetProcessMemory()
	Play(Sent, Options{})
	if len(f.started) != 4 {
		t.Fatalf("a plain event has no shared gap: %v", f.started)
	}
	d := config.Dir()
	for _, e := range Events {
		_, err := os.Stat(filepath.Join(d, "sound-"+string(e)))
		if (err == nil) != (e == Local) {
			t.Errorf("%s: a file of the last tap exists only for the event with a long gap (%v)", e, err)
		}
	}
}

// Where the shared record cannot be kept (a config directory that cannot be written), the process still keeps its own gap.
func TestTheLongGapStillHoldsInAProcessThatCannotKeepTheSharedRecord(t *testing.T) {
	f, clock := setup(t)
	turnOn(t)
	if err := os.MkdirAll(filepath.Join(config.Dir(), "sound-local"), 0o700); err != nil { // a directory where the file goes: no record can be read or written
		t.Fatal(err)
	}
	Play(Local, Options{})
	for i := 0; i < 3; i++ {
		*clock = clock.Add(500 * time.Millisecond)
		Play(Local, Options{})
	}
	if len(f.started) != 2 { // at 0 and at 1.5 s
		t.Fatalf("%d taps: %v", len(f.started), f.started)
	}
}

func TestTheSharedGapNeverFailsATap(t *testing.T) {
	f, clock := setup(t)
	turnOn(t)
	path := filepath.Join(config.Dir(), "sound-local")
	// a record from the future (the clock moved back) and one nobody can read are no reason to stay silent
	for _, rec := range []string{strconv.FormatInt(clock.Add(time.Hour).UnixNano(), 10), "not a number", "", "-5"} {
		if err := os.WriteFile(path, []byte(rec), 0o600); err != nil {
			t.Fatal(err)
		}
		gapMu.Lock()
		played = map[Event]time.Time{}
		gapMu.Unlock()
		before := len(f.started)
		Play(Local, Options{})
		*clock = clock.Add(2 * time.Second)
		if len(f.started) != before+1 {
			t.Errorf("record %q: %v", rec, f.started)
		}
	}
	// a link planted where the record goes is neither followed nor written through
	other := filepath.Join(t.TempDir(), "elsewhere")
	if err := os.WriteFile(other, []byte("untouched"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(other, path); err != nil {
		t.Skip("no symlinks here")
	}
	gapMu.Lock()
	played = map[Event]time.Time{}
	gapMu.Unlock()
	before := len(f.started)
	Play(Local, Options{})
	if b, _ := os.ReadFile(other); string(b) != "untouched" || len(f.started) != before+1 {
		t.Errorf("a symlink is refused, not written through: %q %v", b, f.started)
	}
}

func TestLocalIsSilencedLikeEveryOtherEvent(t *testing.T) {
	f, clock := setup(t)
	// the switch
	Play(Local, Options{})
	if len(f.started) != 0 {
		t.Fatalf("taps are off until the person turns them on: %v", f.started)
	}
	turnOn(t)
	t.Setenv(envName, "0")
	Play(Local, Options{})
	t.Setenv(envName, "")
	if len(f.started) != 0 {
		t.Fatalf("AIVOICEBUS_SOUND=0: %v", f.started)
	}
	// quiet hours: local is never urgent, so they keep it still
	if err := config.SaveQuiet(config.Quiet{Until: clock.Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	Play(Local, Options{})
	if len(f.started) != 0 {
		t.Fatalf("quiet hours: %v", f.started)
	}
	*clock = clock.Add(2 * time.Hour)
	// a Focus
	writeFocus(t, [2]string{"A-1", "com.apple.donotdisturb.mode.default"})
	Play(Local, Options{})
	if len(f.started) != 0 {
		t.Fatalf("a Focus: %v", f.started)
	}
	if err := Update(func(s *Settings) error { s.IgnoreFocus = true; return nil }); err != nil {
		t.Fatal(err)
	}
	// its own pattern, off
	if err := Update(func(s *Settings) error { s.Patterns = map[Event]string{Local: Off}; return nil }); err != nil {
		t.Fatal(err)
	}
	Play(Local, Options{})
	if len(f.started) != 0 {
		t.Fatalf("`sound set local off`: %v", f.started)
	}
	// and with all of that out of the way it taps
	if err := Update(func(s *Settings) error { s.Patterns = nil; return nil }); err != nil {
		t.Fatal(err)
	}
	*clock = clock.Add(2 * time.Second) // the silenced one above still held the gap
	Play(Local, Options{})
	if len(f.started) != 1 {
		t.Fatalf("%v", f.started)
	}
}

func TestAnArrivalOfLocalChatterTakesThisMachinesVoiceQuietlyAndASendHasNone(t *testing.T) {
	f, clock := setup(t)
	turnOn(t)
	if !Local.Arrives() {
		t.Fatal("local can be an arrival, so it carries a voice")
	}
	Play(Local, Options{Machine: "mac14-m1pro-mbp"})
	*clock = clock.Add(2 * time.Second)
	Play(Local, Options{}) // a send: nothing came
	lvA, voiced := levelAndArgs(f.started[0])
	lvB, plain := levelAndArgs(f.started[1])
	if voiced == plain || lvA != "0.28" || lvB != "0.28" {
		t.Errorf("voiced %q at %s, plain %q at %s", voiced, lvA, plain, lvB)
	}
	_, v := VoiceOf("mac14-m1pro-mbp")
	want, _ := Resolve(Default, Local)
	if _, args := levelAndArgs(f.started[0]); args != strings.Join(want.In(v).Args, " ") {
		t.Errorf("this machine's own voice: %q, want %q", args, strings.Join(want.In(v).Args, " "))
	}
}
