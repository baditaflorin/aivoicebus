package sound

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/baditaflorin/aivoicebus/internal/config"
)

// The voices are what a person learns by feel, so what a name maps to must not move between releases:
// this table is the promise. A change to the salt, the hash or the table shows up here first.
func TestAMachinesVoiceIsStableAndComesFromItsNameAlone(t *testing.T) {
	want := map[string]int{"air": 2, "imac": 2, "mini": 1, "laptop-a": 4, "laptop-b": 0, "pentest-air": 3}
	for name, i := range want {
		got, v := VoiceOf(name)
		if got != i || v != voices[i] {
			t.Errorf("%s: voice %d (%s), the release promised %d", name, got, v.Name, i)
		}
	}
	// the same machine however it is written: an identity is cut to its host, case does not matter
	a, _ := VoiceOf("imac")
	for _, same := range []string{"IMAC", " imac ", "imac/claude.a1", "Imac/codex.zz9", "imac/"} {
		if b, _ := VoiceOf(same); b != a {
			t.Errorf("%q is not the voice of imac", same)
		}
	}
	// and two sessions of one machine never differ, nor does anything but the machine matter
	if x, _ := VoiceOf("imac/claude.a1"); x != a {
		t.Error("a session name changes the voice")
	}
}

func TestMachinesAreSpreadOverEveryVoice(t *testing.T) {
	count := make([]int, len(voices))
	const n = 4000
	for i := range n {
		idx, _ := VoiceOf(fmt.Sprintf("host-%d", i))
		count[idx]++
	}
	for i, c := range count {
		if share := float64(c) / n; share < 0.09 || share > 0.16 { // 1/8 each, give or take
			t.Errorf("voice %s has %.1f%% of machines: %v", voices[i].Name, share*100, count)
		}
	}
}

func TestVoicesAreInOrderAndFarEnoughApartToBeToldApart(t *testing.T) {
	if len(voices) != 8 {
		t.Fatalf("%d voices", len(voices))
	}
	names := map[string]bool{}
	for i, v := range voices {
		if names[v.Name] || v.Name == "" {
			t.Errorf("voice %d: %q is repeated or empty", i, v.Name)
		}
		names[v.Name] = true
		if i == 0 {
			continue
		}
		if r := v.Pitch / voices[i-1].Pitch; r < 1.12 || r > 1.25 { // between two and four semitones
			t.Errorf("%s is %.2f times %s", v.Name, r, voices[i-1].Name)
		}
	}
	// the top voice stays inside the helper's range for every default pattern, so it is never cut short
	top := voices[len(voices)-1]
	for _, e := range Events {
		p, _ := Resolve(Default, e)
		for _, arg := range p.Args {
			for _, tone := range strings.Split(arg, ":")[1:] {
				var hz float64
				if _, err := fmt.Sscanf(tone, "%f", &hz); err != nil || hz*top.Pitch > maxHz {
					t.Errorf("%s: %q in voice %s: %v", e, tone, top.Name, err)
				}
			}
		}
	}
}

func TestAVoiceMovesThePitchAndLeavesTheRhythmAlone(t *testing.T) {
	double, _ := Resolve("double", Received)
	high := Voice{"test-high", 1.5}
	low := Voice{"test-low", 0.5}
	if got := double.In(high).Args; !reflect.DeepEqual(got, []string{"0.3,6:2100,0.5,14", "wait:90", "0.3,6:2850,0.5,14"}) {
		t.Errorf("high: %v", got)
	}
	if got := double.In(low).Args; !reflect.DeepEqual(got, []string{"0.3,6:700,0.5,14", "wait:90", "0.3,6:950,0.5,14"}) {
		t.Errorf("low: %v", got)
	}
	// a voice never changes its source pattern
	if !reflect.DeepEqual(double.Args, []string{"0.3,6:1400,0.5,14", "wait:90", "0.3,6:1900,0.5,14"}) {
		t.Errorf("the table was changed: %v", double.Args)
	}
	// the helper's range: a low tone is lifted to 95 Hz, a high one cut to 4 kHz, and a burst without a tone is alone
	thud, _ := Resolve("thud", Escalated)
	if got := thud.In(Voice{"x", 0.3}).Args; got[0] != "0.3,14:95,0.7,60" {
		t.Errorf("floor: %v", got)
	}
	tick, _ := Resolve("tick", Sent)
	if got := tick.In(Voice{"x", 3}).Args; got[0] != "0.3,6:4000,0.5,12" {
		t.Errorf("ceiling: %v", got)
	}
	if got := (Pattern{Args: []string{"0.3,6", "wait:10", "0.3,6:oops", "0.3,6:1,2"}}).In(high).Args; !reflect.DeepEqual(got, []string{"0.3,6", "wait:10", "0.3,6:oops", "0.3,6:1,2"}) {
		t.Errorf("what is no tone is left to the helper to judge: %v", got)
	}
}

func TestAnArrivalTapsInItsSendersVoice(t *testing.T) {
	f, clock := setup(t)
	turnOn(t)
	tapped := func(e Event, o Options) string {
		t.Helper()
		before := len(f.started)
		Play(e, o)
		*clock = clock.Add(2 * time.Second) // past every event's gap, local chatter's included
		if len(f.started) != before+1 {
			t.Fatalf("%s %+v: no tap: %v", e, o, f.started)
		}
		_, args := levelAndArgs(f.started[before])
		return args
	}
	// two machines with two different voices
	a, b := "", ""
	for i := 0; b == ""; i++ {
		n := fmt.Sprintf("mac%d", i)
		if va, _ := VoiceOf(a); a == "" {
			a = n
		} else if vn, _ := VoiceOf(n); vn != va {
			b = n
		}
	}
	plain := tapped(Received, Options{})
	fromA, fromB := tapped(Received, Options{Machine: a}), tapped(Received, Options{Machine: b})
	if fromA == fromB || fromA == plain || fromB == plain {
		t.Errorf("one voice per machine: plain %q, %s %q, %s %q", plain, a, fromA, b, fromB)
	}
	if again := tapped(Received, Options{Machine: a}); again != fromA {
		t.Errorf("a machine keeps its voice: %q then %q", fromA, again)
	}
	if viaID := tapped(Received, Options{Machine: strings.ToUpper(a) + "/claude.a1"}); viaID != fromA {
		t.Errorf("an identity is its machine: %q", viaID)
	}
	// what arrives has a voice; what this machine did itself (a send, a retraction) has none
	for _, e := range Events {
		voiced, own := tapped(e, Options{Machine: a}), tapped(e, Options{})
		if e.Arrives() == (voiced == own) {
			t.Errorf("%s: arrives=%t, voiced %q, plain %q", e, e.Arrives(), voiced, own)
		}
	}
	// off: every arrival plays as it is
	if err := Update(func(s *Settings) error { s.NoVoices = true; return nil }); err != nil {
		t.Fatal(err)
	}
	if off := tapped(Received, Options{Machine: a}); off != plain {
		t.Errorf("voices off: %q, want %q", off, plain)
	}
}

func TestVoicesStayStillWhereTapsDo(t *testing.T) {
	f, clock := setup(t)
	turnOn(t)
	if err := config.SaveQuiet(config.Quiet{Until: clock.Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	Play(Task, Options{Machine: "imac"})
	if len(f.started) != 0 {
		t.Fatalf("quiet hours silence a voiced tap too: %v", f.started)
	}
	Play(Task, Options{Machine: "imac", Urgent: true})
	if len(f.started) != 1 {
		t.Fatalf("an urgent one still gets through: %v", f.started)
	}
	t.Setenv(envName, "0")
	Play(Stuck, Options{Machine: "imac", Urgent: true})
	if len(f.started) != 1 {
		t.Fatalf("AIVOICEBUS_SOUND=0 beats it all: %v", f.started)
	}
}

func TestTestVoiceTapsTheEventsPatternInAMachinesVoiceWhateverTheSwitch(t *testing.T) {
	f, _ := setup(t)
	if err := Update(func(s *Settings) error { s.NoVoices = true; return nil }); err != nil { // voices off, taps off
		t.Fatal(err)
	}
	if err := TestVoice(Received, "imac"); err != nil {
		t.Fatal(err)
	}
	_, v := VoiceOf("imac")
	double, _ := Resolve("double", Received)
	want := strings.Join(double.In(v).Args, " ")
	if len(f.ran) != 1 || !strings.HasSuffix(f.ran[0], want) {
		t.Fatalf("%v, want ...%s", f.ran, want)
	}
	if err := Update(func(s *Settings) error { s.Patterns = map[Event]string{Received: Off}; return nil }); err != nil {
		t.Fatal(err)
	}
	if err := TestVoice(Received, "imac"); err == nil {
		t.Error("an event set to off has nothing to tap")
	}
}

func TestSharedNamesTheMachinesThatSoundAlike(t *testing.T) {
	// find a pair that shares a voice among generated names, and one that does not
	var pair [2]string
	byVoice := map[int]string{}
	for i := range 200 {
		n := fmt.Sprintf("m%d", i)
		v, _ := VoiceOf(n)
		if other, ok := byVoice[v]; ok {
			pair = [2]string{other, n}
			break
		}
		byVoice[v] = n
	}
	if pair[0] == "" {
		t.Fatal("nine names of eight voices share one")
	}
	got := Shared([]string{pair[1], "ONE-" + pair[0], pair[0], pair[0] + "/claude.a1", ""})
	if len(got) != 1 || len(got[0]) != 2 || got[0][0] != pair[0] || got[0][1] != pair[1] {
		t.Errorf("%v for %v", got, pair)
	}
	if got := Shared([]string{pair[0]}); len(got) != 0 {
		t.Errorf("one machine sounds like no other: %v", got)
	}
	if got := Shared(nil); len(got) != 0 {
		t.Errorf("%v", got)
	}
}

func TestKnownMachinesAreThoseWhoseKeysArePinned(t *testing.T) {
	setup(t)
	if got := KnownMachines(); len(got) != 0 {
		t.Fatalf("a fresh machine has heard from none: %v", got)
	}
	for _, h := range []string{"mini", "air", "imac"} {
		if err := config.PinMachine(h, "key-"+h, "box-"+h); err != nil {
			t.Fatal(err)
		}
	}
	if got := KnownMachines(); !reflect.DeepEqual(got, []string{"air", "imac", "mini"}) {
		t.Errorf("sorted: %v", got)
	}
}
