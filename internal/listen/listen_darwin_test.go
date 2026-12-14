package listen

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/baditaflorin/aivoicebus/internal/config"
	"github.com/baditaflorin/aivoicebus/internal/msg"
	"github.com/baditaflorin/aivoicebus/internal/sound"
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
	// the received pattern (two quick taps, the second higher: 1400 Hz and 1900 Hz) once, in the voice of
	// the machine it came from: air's is warm, x0.80
	if len(calls) != 1 || !strings.Contains(calls[0], "1120,0.5,14") || !strings.Contains(calls[0], "1520,0.5,14") {
		t.Fatalf("the received pattern in air's voice once: %q", calls)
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

// What a listener taps for is what a session's read would: the event of the mail (a task is `task`, not
// `received`) and the voice of the machine it came from, through the real sound.Play. The pitches are the
// literal ones: mac14-m1pro-mbp's voice is keen (x1.80), imac-m1-imac's is bright (x1.30), and a voice moves
// every tone of the pattern and leaves its rhythm alone.
func TestARealTapForAnArrivalSeenByTheListenerIsItsEventsPatternInItsSendersVoice(t *testing.T) {
	r := newRealRig(t)
	r.src.roster = []msg.RosterEntry{{Me: "imac/claude.a1", Seen: r.now}}

	r.deliver("imac/human", r.mail("m1", "mac14-m1pro-mbp/claude.b2", time.Second))
	r.step()
	calls := helperCalls(t, r.log, 1)
	if len(calls) != 1 || !strings.Contains(calls[0], "2520,0.5,14 wait:90 0.3,6:3420,0.5,14") { // double: 1400, 1900
		t.Fatalf("plain mail from a keen machine is the received pattern at x1.80: %q", calls)
	}

	pause()
	task := msg.Message{ID: "t1", From: "imac-m1-imac/claude.c3", To: "imac/claude.a1", Kind: msg.KindTask, Prio: msg.PrioUrgent, Body: "do it", At: r.now.Add(-time.Second)}
	r.deliver("imac/claude.a1", task)
	r.bump()
	r.step()
	calls = helperCalls(t, r.log, 2)
	if len(calls) != 2 || !strings.Contains(calls[1], "1170,0.5,14 wait:70 0.3,6:1950,0.5,14 wait:70 0.3,6:2860,0.5,16") { // rise: 900, 1500, 2200
		t.Fatalf("a task (urgent by default) from a bright machine is `rise`, not the urgent buzz, at x1.30: %q", calls)
	}

	pause()
	ask := r.mail("m2", "imac-m1-imac/claude.c3", time.Second)
	ask.Body = msg.AskPrefix + "which one?"
	r.deliver("imac/human", ask)
	r.bump()
	r.step()
	calls = helperCalls(t, r.log, 3)
	if len(calls) != 3 || !strings.Contains(calls[2], "780,0.6,14 wait:110 0.4,8:780,0.6,14") { // knock: 600, 600
		t.Fatalf("a question for the person is the approval knock at x1.30: %q", calls)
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

// Two sessions of this Mac talk and nobody reads: the listener taps `local` through the real sound.Play and the real
// client.TapArrivals: the faint tick (a third of the saved level, 0.28 of 0.80), in this machine's own voice, and
// what matters to the person keeps its own event at the full level even from a session of this Mac.
func TestARealTapForMailBetweenSessionsOfThisMacIsTheFaintLocalTickAndAnApprovalIsNot(t *testing.T) {
	r := newRealRig(t)
	r.src.roster = []msg.RosterEntry{{Me: "imac/claude.a1", Seen: r.now}, {Me: "imac/claude.b2", Seen: r.now}}
	_, own := sound.VoiceOf("imac")
	hz := strconv.FormatFloat(math.Round(2200*own.Pitch), 'f', 0, 64)

	chat := msg.Message{ID: "c1", From: "imac/claude.b2", To: "imac/claude.a1", Body: "can you look at this?", At: r.now.Add(-time.Second)}
	r.deliver("imac/claude.a1", chat)
	r.step()
	calls := helperCalls(t, r.log, 1)
	if len(calls) != 1 || calls[0] != "--level 0.28 0.2,3:"+hz+",0.4,8" {
		t.Fatalf("one faint tick (pat) in this Mac's own voice at a third of the level: %q (want --level 0.28 0.2,3:%s,0.4,8)", calls, hz)
	}

	// an approval from the same session is the knock, at the saved level (the person has to act on it)
	pause()
	ask := r.mail("a1", "imac/claude.b2", time.Second)
	ask.Body = msg.AskPrefix + "merge it?"
	r.deliver("imac/human", ask)
	r.bump()
	r.step()
	calls = helperCalls(t, r.log, 2)
	if len(calls) != 2 || !strings.HasPrefix(calls[1], "--level 0.80 0.4,8:") || !strings.Contains(calls[1], "wait:110") {
		t.Fatalf("an approval from a local session is the approval knock at the full level: %q", calls)
	}

	// a plain message from that session to the person is addressed to them: received, at the full level, not chatter
	pause()
	r.deliver("imac/human", r.mail("p1", "imac/claude.b2", time.Second))
	r.bump()
	r.step()
	calls = helperCalls(t, r.log, 3)
	if len(calls) != 3 || !strings.HasPrefix(calls[2], "--level 0.80 0.3,6:") || !strings.Contains(calls[2], "wait:90") {
		t.Fatalf("what an agent tells the person is not chatter: %q", calls)
	}
}

// A conversation in which a message arrives every second is a soft patter, not a buzz: a local tap holds the next one
// of its own kind back for about 1.5 s (a plain event, 0.4 s), while any other event goes through at once.
func TestARealBusyLocalConversationIsASoftPatter(t *testing.T) {
	r := newRealRig(t)
	r.src.roster = []msg.RosterEntry{{Me: "imac/claude.a1", Seen: r.now}}
	n := 0
	chat := func() {
		n++
		r.deliver("imac/claude.a1", msg.Message{ID: "c" + strconv.Itoa(n), From: "imac/claude.b2", To: "imac/claude.a1", Body: "x", At: r.now.Add(-time.Second)})
		r.bump()
		r.step()
	}
	chat()
	time.Sleep(450 * time.Millisecond) // past a plain event's gap, not past local's
	chat()
	if calls := helperCalls(t, r.log, 2); len(calls) != 1 {
		t.Fatalf("the second one, 0.45 s later, is held back: %q", calls)
	}
	ask := r.mail("a1", "imac/claude.b2", time.Second) // while what needs the person goes through at once
	ask.Body = msg.AskPrefix + "merge it?"
	r.deliver("imac/human", ask)
	r.bump()
	r.step()
	if calls := helperCalls(t, r.log, 2); len(calls) != 2 || !strings.Contains(calls[1], "wait:110") {
		t.Fatalf("an approval in the middle of the patter is felt at once: %q", calls)
	}
	time.Sleep(sound.Local.Gap()) // and after the gap the patter goes on
	chat()
	if calls := helperCalls(t, r.log, 3); len(calls) != 3 {
		t.Fatalf("%q", calls)
	}
}
