package sound

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/baditaflorin/aivoicebus/internal/config"
)

// Why must say "" exactly when Play makes a tap, whatever the situation: it is the line `after` prints, and a
// line that says "tapped" over a silent Mac, or gives a reason where Play would have tapped, is worse than none.
func TestWhyAgreesWithPlay(t *testing.T) {
	cases := []struct {
		name     string
		prepare  func(t *testing.T, clock *time.Time)
		event    Event
		opts     Options
		wantWhy  string // a part of the reason; "" when it taps
		afterWhy string // what Why says once Play has run (the gap between two taps of one event), "" when unchanged
	}{
		{"off by default", func(t *testing.T, _ *time.Time) {}, Passed, Options{}, "sounds are off", ""},
		{"on", func(t *testing.T, _ *time.Time) { turnOn(t) }, Passed, Options{}, "", "less than a second ago"},
		{"on, the environment says off", func(t *testing.T, _ *time.Time) { turnOn(t); t.Setenv(envName, "0") }, Failed, Options{}, "sounds are off", ""},
		{"off, the environment says on", func(t *testing.T, _ *time.Time) { t.Setenv(envName, "1") }, Failed, Options{}, "", "less than a second ago"},
		{"quiet hours", func(t *testing.T, c *time.Time) {
			turnOn(t)
			if err := config.SaveQuiet(config.Quiet{Until: c.Add(time.Hour)}); err != nil {
				t.Fatal(err)
			}
		}, Passed, Options{}, "quiet hours", ""},
		{"quiet hours, an urgent one", func(t *testing.T, c *time.Time) {
			turnOn(t)
			if err := config.SaveQuiet(config.Quiet{Until: c.Add(time.Hour)}); err != nil {
				t.Fatal(err)
			}
		}, Failed, Options{Urgent: true}, "", "less than a second ago"},
		{"a Focus is on", func(t *testing.T, _ *time.Time) {
			turnOn(t)
			writeFocus(t, [2]string{"A-1", "com.apple.donotdisturb.mode.default"})
		}, Passed, Options{}, "Focus is on", ""},
		{"a Focus is on, and the person ignores it", func(t *testing.T, _ *time.Time) {
			turnOn(t)
			writeFocus(t, [2]string{"A-1", "com.apple.donotdisturb.mode.default"})
			if err := Update(func(s *Settings) error { s.IgnoreFocus = true; return nil }); err != nil {
				t.Fatal(err)
			}
		}, Passed, Options{}, "", "less than a second ago"},
		{"the event is silenced", func(t *testing.T, _ *time.Time) {
			turnOn(t)
			if err := Update(func(s *Settings) error { s.Patterns = map[Event]string{Passed: Off}; return nil }); err != nil {
				t.Fatal(err)
			}
		}, Passed, Options{}, "set to off", ""},
		{"a pattern that is not there", func(t *testing.T, _ *time.Time) {
			turnOn(t)
			if err := Update(func(s *Settings) error { s.Patterns = map[Event]string{Failed: "gone"}; return nil }); err != nil {
				t.Fatal(err)
			}
		}, Failed, Options{}, "no pattern named", ""},
		{"no trackpad helper and no player", func(t *testing.T, _ *time.Time) {
			turnOn(t)
			haveAfplay = func() bool { return false }
			if err := os.Remove(helperPath()); err != nil {
				t.Fatal(err)
			}
		}, Passed, Options{}, "no output can tap", ""},
		{"not a Mac", func(t *testing.T, _ *time.Time) { turnOn(t); goos = "linux" }, Passed, Options{}, "macOS only", ""},
		{"speakers only, with a player", func(t *testing.T, _ *time.Time) {
			turnOn(t)
			if err := Update(func(s *Settings) error { s.Output = OutputSpeaker; return nil }); err != nil {
				t.Fatal(err)
			}
		}, Failed, Options{}, "", "less than a second ago"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f, clock := setup(t)
			tc.prepare(t, clock)
			before := len(f.started)
			why := Why(tc.event, tc.opts)
			if len(f.started) != before {
				t.Fatalf("Why tapped: %v", f.started)
			}
			if tc.wantWhy == "" && why != "" || !strings.Contains(why, tc.wantWhy) {
				t.Fatalf("Why = %q, want it to contain %q", why, tc.wantWhy)
			}
			Play(tc.event, tc.opts)
			if tapped := len(f.started) > before; tapped != (why == "") {
				t.Fatalf("Why = %q but Play tapped = %v (%v)", why, tapped, f.started)
			}
			if tc.afterWhy != "" {
				if got := Why(tc.event, tc.opts); !strings.Contains(got, tc.afterWhy) {
					t.Fatalf("after a tap Why = %q, want it to contain %q", got, tc.afterWhy)
				}
				*clock = clock.Add(2 * minGap)
				if got := Why(tc.event, tc.opts); got != "" {
					t.Fatalf("once the gap has passed Why = %q", got)
				}
			}
		})
	}
}

// passed and failed are this machine's own events: no sender, so no voice, and a pattern of their own that no other
// event shares (the shape test covers the rest).
func TestPassedAndFailedAreTheMachinesOwnAndTapPlain(t *testing.T) {
	f, clock := setup(t)
	turnOn(t)
	for _, e := range []Event{Passed, Failed} {
		if e.Arrives() {
			t.Errorf("%s is not something that arrived", e)
		}
		Play(e, Options{Machine: "mac14-m1pro-mbp"}) // a machine given by mistake must not move the pitch
		*clock = clock.Add(time.Second)
	}
	want := []string{
		helperPath() + " --level 0.80 0.3,6:1500,0.5,12 wait:55 0.3,6:1500,0.5,12 wait:55 0.3,6:2200,0.5,70",
		helperPath() + " --level 0.80 0.3,14:200,0.7,50 wait:130 0.3,14:110,0.7,90",
	}
	if len(f.started) != 2 || !strings.HasSuffix(f.started[0], want[0]) || !strings.HasSuffix(f.started[1], want[1]) {
		t.Fatalf("%v, want ...%v", f.started, want)
	}
	if e, ok := ParseEvent("Passed"); !ok || e != Passed {
		t.Errorf("ParseEvent: %v %v", e, ok)
	}
}
