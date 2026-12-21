package sound

import (
	"strings"
	"testing"
	"time"

	"github.com/baditaflorin/aivoicebus/internal/config"
)

// What comes back to a sender (a task taken, an answer) is two events of its own: each has a pattern nobody else
// has, takes its sender's voice like every arrival, can be set or silenced, and is silenced by what silences the rest.

func TestWhatComesBackToASenderHasItsOwnEventsPatternsAndVoice(t *testing.T) {
	f, clock := setup(t)
	turnOn(t)
	tap := func(e Event, o Options) string {
		t.Helper()
		before := len(f.started)
		Play(e, o)
		*clock = clock.Add(time.Second)
		if len(f.started) != before+1 {
			t.Fatalf("%s: no tap: %v", e, f.started)
		}
		_, args, _ := strings.Cut(f.started[before], "--level 0.80 ")
		return args
	}
	if e, ok := ParseEvent(" Claimed "); !ok || e != Claimed {
		t.Fatalf("claimed is an event a person can name: %v %v", e, ok)
	}
	if e, ok := ParseEvent("answered"); !ok || e != Answered {
		t.Fatalf("answered is an event a person can name: %v %v", e, ok)
	}
	for e, want := range map[Event]string{Claimed: "latch", Answered: "arc"} {
		if p, err := Resolve(Default, e); err != nil || p.Name != want {
			t.Errorf("%s defaults to %s: %v %v", e, want, p, err)
		}
		if !e.Arrives() || e.When() == "" {
			t.Errorf("%s comes from another session, so it has its sender's voice, and says when it taps", e)
		}
	}
	// the patterns are of their own: no other event taps the same
	plain := map[Event]string{}
	for _, e := range Events {
		plain[e] = tap(e, Options{})
	}
	for _, e := range []Event{Claimed, Answered} {
		for other, args := range plain {
			if other != e && args == plain[e] {
				t.Errorf("%s taps what %s taps", e, other)
			}
		}
	}
	if !strings.Contains(plain[Claimed], "wait:45") || strings.Count(plain[Claimed], "1800") != 2 {
		t.Errorf("claimed is two light clicks on one note: %s", plain[Claimed])
	}
	if strings.Count(plain[Answered], "wait:70") != 2 || !strings.Contains(plain[Answered], "2000") {
		t.Errorf("answered is three taps that rise and come back: %s", plain[Answered])
	}

	// the voice is the machine that took it or answered: a pitch, with the rhythm kept
	a, b := "imac", "mac14-m1pro-mbp"
	if va, _ := VoiceOf(a); va == func() int { n, _ := VoiceOf(b); return n }() {
		t.Fatalf("%s and %s would share a voice, so this test could not tell them apart", a, b)
	}
	for _, e := range []Event{Claimed, Answered} {
		fromA, fromB := tap(e, Options{Machine: a}), tap(e, Options{Machine: b})
		if fromA == plain[e] || fromA == fromB {
			t.Errorf("%s: a voice per machine: plain %q, %s %q, %s %q", e, plain[e], a, fromA, b, fromB)
		}
		if strings.Count(fromA, "wait:") != strings.Count(plain[e], "wait:") {
			t.Errorf("%s: a voice moves the pitch and leaves the rhythm: %q", e, fromA)
		}
	}

	// settable, silenced, put back
	if err := Update(func(s *Settings) error {
		s.Patterns = map[Event]string{Claimed: "thud", Answered: Off}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	before := len(f.started)
	Play(Answered, Options{Machine: a})
	*clock = clock.Add(time.Second)
	Play(Claimed, Options{Machine: a})
	if len(f.started) != before+1 || !strings.Contains(f.started[before], "0.3,14:") || !strings.Contains(f.started[before], ",0.7,60") {
		t.Fatalf("answered is silenced, claimed is the pattern chosen: %v", f.started[before:])
	}
}

func TestWhatComesBackIsSilencedByQuietHoursAndAFocusLikeTheRest(t *testing.T) {
	f, clock := setup(t)
	turnOn(t)
	if err := config.SaveQuiet(config.Quiet{Until: clock.Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	Play(Claimed, Options{Machine: "imac"})
	Play(Answered, Options{Machine: "imac"})
	if len(f.started) != 0 {
		t.Fatalf("quiet hours: %v", f.started)
	}
	*clock = clock.Add(2 * time.Hour)
	writeFocus(t, [2]string{"A", "com.apple.donotdisturb.mode.default"})
	Play(Claimed, Options{Machine: "imac"})
	Play(Answered, Options{Machine: "imac"})
	if len(f.started) != 0 {
		t.Fatalf("a Focus: %v", f.started)
	}
	if err := Update(func(s *Settings) error { s.IgnoreFocus = true; return nil }); err != nil {
		t.Fatal(err)
	}
	Play(Claimed, Options{Machine: "imac"})
	*clock = clock.Add(time.Second)
	Play(Answered, Options{Machine: "imac"})
	if len(f.started) != 2 {
		t.Fatalf("with the Focus ignored they tap again: %v", f.started)
	}
	// and on the speakers each has a system sound of its own
	if SpeakerSound("latch") != "Tink" || SpeakerSound("arc") != "Submarine" {
		t.Errorf("speaker sounds: %q %q", SpeakerSound("latch"), SpeakerSound("arc"))
	}
}
