package listen

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/baditaflorin/aivoicebus/internal/config"
	"github.com/baditaflorin/aivoicebus/internal/msg"
)

// These go through the real sound.Play, which is what the listener asks for its tap, with a stand-in for the
// trackpad helper that logs what it is asked: they check that the listener respects everything Play respects
// (the setting, quiet hours, a macOS Focus) without a fake in between. Only a Mac can tap, so only a Mac runs them.

// helperCalls waits for the stand-in to have been started n times (it runs detached, a moment after Play).
func helperCalls(t *testing.T, log string, n int) []string {
	t.Helper()
	var lines []string
	for range 200 {
		b, _ := os.ReadFile(log)
		lines = nil
		for _, l := range strings.Split(strings.TrimSpace(string(b)), "\n") {
			if l != "" && l != "--probe" { // under the default output the player first asks the helper whether a trackpad works
				lines = append(lines, l)
			}
		}
		if len(lines) >= n {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	return lines
}

type realRig struct {
	*rig
	log string
}

func newRealRig(t *testing.T) *realRig {
	t.Helper()
	r := newRig(t)
	t.Setenv("AIVOICEBUS_SOUND", "1")
	src, err := os.ReadFile(filepath.Join("..", "sound", "helper", "haptic.c"))
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(src)
	dir := filepath.Join(config.Dir(), "bin")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	log := filepath.Join(t.TempDir(), "taps.log")
	script := "#!/bin/sh\necho \"$@\" >> '" + log + "'\n"
	if err := os.WriteFile(filepath.Join(dir, "aivoicebus-haptic-"+hex.EncodeToString(sum[:4])), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	r.l = New("imac", func() (Source, error) { return r.src, nil }) // the real Enabled, Tap and Heard
	r.l.Now = func() time.Time { return r.now }
	r.l.Rand = func() float64 { return 0.5 }
	return &realRig{rig: r, log: log}
}

// pause keeps two taps of one event further apart than the sound package's own 0.4 s rule, which is not what is tested here.
func pause() { time.Sleep(450 * time.Millisecond) }

func TestTheRealTapIsTheReceivedPatternAndRespectsTheSetting(t *testing.T) {
	r := newRealRig(t)
	r.deliver("imac/human", r.mail("m1", "air/claude.a1", time.Second))
	r.step()
	calls := helperCalls(t, r.log, 1)
	if len(calls) != 1 || !strings.Contains(calls[0], "1400,0.5,14") || !strings.Contains(calls[0], "1900,0.5,14") {
		t.Fatalf("the received pattern (two quick taps, the second higher) once: %q", calls)
	}

	// taps off for this process: nothing is asked of the mesh, and nothing taps
	t.Setenv("AIVOICEBUS_SOUND", "0")
	pause()
	peeks := r.src.calls["peek"]
	r.deliver("imac/human", r.mail("m2", "air/claude.a1", time.Second))
	r.bump()
	r.step()
	if r.src.calls["peek"] != peeks || len(helperCalls(t, r.log, 2)) != 1 {
		t.Fatalf("off is off: %v", r.src.calls)
	}
}

func TestTheRealTapIsSilentInQuietHoursExceptForAnUrgentMessage(t *testing.T) {
	r := newRealRig(t)
	now := time.Now()
	from, to := now.Add(-time.Hour), now.Add(time.Hour)
	q := config.Quiet{From: from.Hour()*60 + from.Minute(), To: to.Hour()*60 + to.Minute()}
	if q.From == q.To || !q.Active(now) {
		t.Skip("no quiet window around now on this clock")
	}
	if err := config.SaveQuiet(q); err != nil {
		t.Fatal(err)
	}

	r.deliver("imac/human", r.mail("m1", "air/claude.a1", time.Second))
	r.step()
	if calls := helperCalls(t, r.log, 1); len(calls) != 0 {
		t.Fatalf("quiet hours silence a message: %q", calls)
	}
	if !config.Told("sound-received", "m1") {
		t.Fatal("and it is counted as heard, so it does not tap when they end")
	}

	pause()
	urgent := r.mail("m2", "air/claude.a1", time.Second)
	urgent.Prio = msg.PrioUrgent
	r.deliver("imac/human", urgent)
	r.bump()
	r.step()
	if calls := helperCalls(t, r.log, 1); len(calls) != 1 {
		t.Fatalf("an urgent one still taps: %q", calls)
	}
}

func TestTheRealTapIsSilentWhileAFocusIsOnEvenForAnUrgentMessage(t *testing.T) {
	r := newRealRig(t)
	focus := filepath.Join(os.Getenv("HOME"), "Library", "DoNotDisturb", "DB", "Assertions.json")
	if err := os.MkdirAll(filepath.Dir(focus), 0o755); err != nil {
		t.Fatal(err)
	}
	on, _ := json.Marshal(map[string]any{"data": []any{map[string]any{"storeAssertionRecords": []any{map[string]any{
		"assertionUUID": "U1", "assertionDetails": map[string]any{"assertionDetailsModeIdentifier": "com.apple.sleep.sleep-mode"}}}}}})
	if err := os.WriteFile(focus, on, 0o644); err != nil {
		t.Fatal(err)
	}

	urgent := r.mail("m1", "air/claude.a1", time.Second)
	urgent.Prio = msg.PrioUrgent
	r.deliver("imac/human", urgent)
	r.step()
	if calls := helperCalls(t, r.log, 1); len(calls) != 0 {
		t.Fatalf("a Focus silences everything: %q", calls)
	}
	if !config.Told("sound-received", "m1") {
		t.Fatal("what arrived during a Focus does not tap when it ends")
	}

	// the Focus ends: the next message taps
	if err := os.Remove(focus); err != nil {
		t.Fatal(err)
	}
	pause()
	r.deliver("imac/human", r.mail("m2", "air/claude.a1", time.Second))
	r.bump()
	r.step()
	if calls := helperCalls(t, r.log, 1); len(calls) != 1 {
		t.Fatalf("%q", calls)
	}
}
