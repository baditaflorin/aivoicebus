// Package sound makes the trackpad of the Mac the person is working on tap, in a pattern of its own,
// when a message is sent, arrives, is taken back or needs them there (`aivoicebus sound`), and tells
// which machine an arrival came from by its pitch (see voice.go).
//
// The sound comes from the Force Touch trackpad's haptic motor, not from the speakers: the glass moves
// fast enough to be heard and felt, so it works with the Mac muted. The motor is reached through a
// private macOS framework that a static Go binary cannot call, so a tiny helper (helper/haptic.c, embedded
// here) is built once on the Mac with its own compiler and run for each tap.
//
// It is off until the person on the machine turns it on, and it never speaks for anyone else: the
// patterns are fixed tables of numbers, and nothing a sender wrote reaches the helper's command line.
// Playing never fails the caller: a hook or a send must not stop because there is no trackpad, so Play
// says nothing about what went wrong (Test, which a person runs to try it, does).
package sound

import (
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/baditaflorin/aivoicebus/internal/config"
)

// Event is something that happened to a message on this machine.
type Event string

const (
	Sent      Event = "sent"      // a message of this machine went to the nodes
	Received  Event = "received"  // a message arrived for a session of this machine and was not felt before
	Retracted Event = "retracted" // a message of this machine was taken back

	// What arrives is felt by what it is, not only that it came: the first of these that fits a message is its
	// event (the client decides, see client/sound.go), so the person can tell a task from a stuck agent
	// without looking.
	Task      Event = "task"      // a task arrived for a session of this machine (offered to it, or sent to it)
	Urgent    Event = "urgent"    // a message of urgent priority arrived (a task keeps its own event: tasks are urgent by default)
	Escalated Event = "escalated" // a task nobody took now waits for the person
	Approval  Event = "approval"  // an approval, an [ask-human] question or a task only the person can do waits for them
	Ended     Event = "ended"     // a conversation was ended ([end])
	Stuck     Event = "stuck"     // an agent says it is stuck
	Done      Event = "done"      // a conversation reached done

	// Local is the chatter of the sessions of one machine among themselves: a much fainter, shorter tick than the
	// rest, tapped when a session of this Mac writes to another one and when such a message arrives (the client
	// decides, see client/sound.go). It is what lets agents talk on a laptop all day without the person feeling
	// every word, while what matters to them keeps its own event at its own strength.
	Local Event = "local"
	// The end of a job the person started and looked away from (`aivoicebus after`): this machine's own, so no
	// sender's voice and never `done` or `stuck`, which are what other sessions say and which the person may
	// silence or hear in a pitch of their own.
	Passed Event = "passed" // a command or a pull request's checks run by `after` ended well
	Failed Event = "failed" // ... ended badly: a non-zero exit, a signal, a command that did not start, a failed check
	// What comes back to the sender: the person who delegated something feels it move, not only the one who
	// receives it. The client decides these too (client/sound_mine.go), from what this machine remembers sending.
	Claimed  Event = "claimed"  // a session took a task or offer this machine sent
	Answered Event = "answered" // an answer or a reply to a message this machine sent arrived
)

// Events lists every event, in the order a person feels them in `sound test`.
var Events = []Event{Sent, Received, Retracted, Task, Urgent, Escalated, Approval, Ended, Stuck, Done, Local, Passed, Failed, Claimed, Answered}

// whens says when each event taps, for `sound list`.
var whens = map[Event]string{
	Sent:      "a message of this machine went out",
	Received:  "a message arrived for a session here (nothing below fits it)",
	Retracted: "a message of this machine was taken back",
	Task:      "a task arrived for a session here",
	Urgent:    "an urgent message arrived (a task is urgent by default and has its own event)",
	Escalated: "a task nobody took now waits for you",
	Approval:  "an approval, a question for you ([ask-human]) or a task only you can do waits for you",
	Ended:     "a conversation was ended ([end])",
	Stuck:     "an agent says it is stuck",
	Done:      "a conversation reached done",
	Local:     "sessions of this Mac write to each other: a send to this Mac alone, or mail from another session here (very faint)",
	Passed:    "a command or a pull request's checks run with `after` ended well",
	Failed:    "a command run with `after` failed or did not start, or a pull request's checks did",
	Claimed:   "a session took a task this machine sent",
	Answered:  "a reply or an answer to a message this machine sent arrived",
}

// When says in a few words when e taps.
func (e Event) When() string { return whens[e] }

// Arrives reports whether e is something that came from another session, so it carries its sender's voice. Local
// is both: tapped for a send it has no voice (nothing came), for an arrival it has this machine's own.
func (e Event) Arrives() bool { return e != Sent && e != Retracted && e != Passed && e != Failed }

// Some events are meant to be fainter or sparser than the rest. These tables are where that is said, per event,
// so no pattern, no caller and no test hides a number of its own: an event that is not listed taps at the saved
// level and is coalesced within minGap.
var (
	// strengths is the share of the saved level an event taps at (the trackpad helper's --level, the speaker's
	// afplay volume). Local is about a third of it, so a tick of busy agents is felt as a tick and never as a message.
	strengths = map[Event]float64{Local: 0.35}
	// gaps is how long after a tap of an event the next one of the same event is dropped. Busy local chatter has
	// a longer one, so a conversation sounds like a soft patter and not a buzz; another event is never held back by it.
	gaps = map[Event]time.Duration{Local: 1500 * time.Millisecond}
)

// Strength is the share of the saved level e taps at: 1 for most events.
func (e Event) Strength() float64 {
	if k, ok := strengths[e]; ok {
		return k
	}
	return 1
}

// Gap is how long a tap of e silences the next one of e.
func (e Event) Gap() time.Duration {
	if g, ok := gaps[e]; ok {
		return g
	}
	return minGap
}

// ParseEvent reads an event name.
func ParseEvent(s string) (Event, bool) {
	for _, e := range Events {
		if string(e) == strings.ToLower(strings.TrimSpace(s)) {
			return e, true
		}
	}
	return "", false
}

// Names a setting may hold besides a pattern's name.
const (
	Off     = "off"     // nothing for this event
	Default = "default" // the pattern this release picks for it
)

const (
	settingsFile = "sound"            // in the config directory
	envName      = "AIVOICEBUS_SOUND" // 0/off or 1/on for this process, over the saved setting
	minGap       = 400 * time.Millisecond

	// MinLevel and MaxLevel bound how hard the motor is driven, as a share of its normal maximum.
	MinLevel     = 0.1
	MaxLevel     = 1.0
	DefaultLevel = 0.8
)

// Settings is what the person chose, saved in ~/.config/aivoicebus/sound.
type Settings struct {
	On       bool             `json:"on"`
	Patterns map[Event]string `json:"patterns,omitempty"` // per event: a pattern's name, Off or Default
	Level    float64          `json:"level,omitempty"`    // MinLevel..MaxLevel; 0 is DefaultLevel
	// Output is where taps are made: OutputAuto (the default), OutputTrackpad, OutputSpeaker or OutputBoth.
	Output string `json:"output,omitempty"`
	// IgnoreFocus turns off the stillness while a macOS Focus (Sleep, Personal, Do Not Disturb...) is on; by
	// default taps wait for the Focus to end, whatever the hour and however urgent the message.
	IgnoreFocus bool `json:"ignore_focus,omitempty"`
	// NoVoices turns off the pitch each sending machine has (voice.go); the zero value is voices on.
	NoVoices bool `json:"no_voices,omitempty"`

	// strength is the share of the level one tap is made at (Event.Strength): set by Play and Test for the event
	// they tap, never saved; 0 is all of it.
	strength float64

	// TurnSecs is how long, in seconds, an agent's turn must last for its end to tap `done` (agent.go): 0 is
	// DefaultTurn, EveryTurn is every turn, however short.
	TurnSecs int `json:"turn_secs,omitempty"`
}

// Voices reports whether an arrival is tapped in its sender's voice.
func (s Settings) Voices() bool { return !s.NoVoices }

// Pattern is a short run of taps. Args are the helper's arguments (see haptic.c): bursts of a soft thump
// plus sine tones (hz, strength, ms), and waits between them. The motor is audible from about 100 Hz to
// 4 kHz and is built for taps, not for sound, so a pattern stays under a third of a second.
type Pattern struct {
	Name string
	Desc string
	Args []string
}

var presets = []Pattern{
	{"tick", "one short, light tap", []string{"0.3,6:2200,0.5,12"}},
	{"tock", "one lower, rounder tap", []string{"0.4,8:700,0.6,18"}},
	{"double", "two quick taps, the second higher", []string{"0.3,6:1400,0.5,14", "wait:90", "0.3,6:1900,0.5,14"}},
	{"rise", "three taps stepping up", []string{"0.3,6:900,0.5,14", "wait:70", "0.3,6:1500,0.5,14", "wait:70", "0.3,6:2200,0.5,16"}},
	{"fall", "a tap that drops, then a low thump", []string{"0.3,10:520,0.4,40:260,0.3,40", "wait:60", "0.3,10:180,0.6,70"}},
	{"thud", "one heavy, low thump", []string{"0.3,14:130,0.7,60"}},
	{"buzz", "two short low buzzes", []string{"0.2,10:150,0.7,100", "wait:50", "0.2,10:150,0.7,100"}},
	{"knock", "two firm taps on one note", []string{"0.4,8:600,0.6,14", "wait:110", "0.4,8:600,0.6,14"}},
	{"settle", "two quick taps, the second lower", []string{"0.3,6:1900,0.5,14", "wait:90", "0.3,6:1000,0.5,18"}},
	{"chime", "a light tap, then a higher, longer ring", []string{"0.3,6:1500,0.5,14", "wait:80", "0.2,6:2200,0.5,40"}},
	{"rattle", "three quick low taps on one note", []string{"0.3,8:380,0.5,12", "wait:50", "0.3,8:380,0.5,12", "wait:50", "0.3,8:380,0.5,12"}},
	// The shortest and highest thing the motor does on its own: 8 ms (a tick is 12), the table's highest tone, a soft thump
	// under it. The event it is for (Local) also taps it at a third of the saved level.
	{"pat", "one very short, faint, high tick", []string{"0.2,3:2200,0.4,8"}},
	{"cheer", "two quick taps on one note, then a high, longer ring", []string{"0.3,6:1500,0.5,12", "wait:55", "0.3,6:1500,0.5,12", "wait:55", "0.3,6:2200,0.5,70"}},
	{"clunk", "a heavy low thump, a pause, then a lower, longer one", []string{"0.3,14:200,0.7,50", "wait:130", "0.3,14:110,0.7,90"}},
	{"latch", "two light, high clicks close together on one note", []string{"0.3,6:1800,0.5,10", "wait:45", "0.3,6:1800,0.5,10"}},
	{"arc", "three taps that rise and come back", []string{"0.3,6:1300,0.5,14", "wait:70", "0.3,6:2000,0.5,14", "wait:70", "0.3,6:1300,0.5,16"}},
}

// Which pattern an event has when the person chose none: a light tap out, two rising taps in, and a
// drop for taking it back; then, for what arrives, a rhythm or contour of its own for each (three steps up
// for a task, a double buzz for urgent, one heavy thump for a task nobody took, a knock for the person,
// two falling taps for an end, a chime for done, a rattle for stuck, and for what comes back to a sender two
// light clicks for a task taken and an arc for an answer), so each is told apart by feel. They
// differ in rhythm and shape, never only in pitch: a sender's voice moves the pitch (voice.go).
var defaults = map[Event]string{
	Sent: "tick", Received: "double", Retracted: "fall",
	Task: "rise", Urgent: "buzz", Escalated: "thud", Approval: "knock", Ended: "settle", Stuck: "rattle", Done: "chime",
	Local: "pat", Passed: "cheer", Failed: "clunk", Claimed: "latch", Answered: "arc",
}

// Presets lists the patterns a setting can name.
func Presets() []Pattern { return append([]Pattern(nil), presets...) }

// Name is the pattern chosen for e, Default when none was (the setting as typed).
func (s Settings) Name(e Event) string {
	if n := s.Patterns[e]; n != "" {
		return n
	}
	return Default
}

// level is the strength to play at: the saved level, times the strength of the event being tapped.
func (s Settings) level() float64 {
	l := DefaultLevel
	if s.Level >= MinLevel && s.Level <= MaxLevel {
		l = s.Level
	}
	if s.strength > 0 {
		l *= s.strength
	}
	return l
}

// forEvent is s for a tap of e: the same setting at e's own strength.
func (s Settings) forEvent(e Event) Settings {
	s.strength = e.Strength()
	return s
}

// ValidLevel reports whether v is a setting `sound level` takes.
func ValidLevel(v float64) bool { return v >= MinLevel && v <= MaxLevel }

var errSilent = errors.New("no pattern is set for this event")

// Resolve turns a setting into the pattern to play: Default is e's own, a name is looked up (case does
// not matter). Off is errSilent.
func Resolve(name string, e Event) (Pattern, error) {
	switch name = strings.ToLower(strings.TrimSpace(name)); name {
	case Off:
		return Pattern{}, errSilent
	case "", Default:
		name = defaults[e]
	}
	for _, p := range presets {
		if p.Name == name {
			return p, nil
		}
	}
	names := make([]string, len(presets))
	for i, p := range presets {
		names[i] = p.Name
	}
	sort.Strings(names)
	return Pattern{}, fmt.Errorf("no pattern named %q (%s, or off)", name, strings.Join(names, ", "))
}

// Load reads the saved settings; anything missing, unreadable or malformed means off.
func Load() Settings {
	var s Settings
	if d := config.Dir(); d != "" {
		if text, err := config.ReadSmall(filepath.Join(d, settingsFile)); err == nil && json.Unmarshal([]byte(strings.TrimSpace(text)), &s) != nil {
			s = Settings{}
		}
	}
	return s
}

// Update changes the saved settings under the config directory's lock. edit may refuse the change.
func Update(edit func(*Settings) error) error {
	return config.UpdateSmall(settingsFile, func(old string) (string, error) {
		var s Settings
		if strings.TrimSpace(old) != "" && json.Unmarshal([]byte(strings.TrimSpace(old)), &s) != nil {
			s = Settings{} // a malformed file is replaced, as Load reads it as off
		}
		if err := edit(&s); err != nil {
			return "", err
		}
		b, err := json.Marshal(s)
		if err != nil {
			return "", err
		}
		return string(b) + "\n", nil
	})
}

// Enabled reports whether taps are on for this process: AIVOICEBUS_SOUND when it says so, else the saved
// setting. A machine nobody turned them on for (a node, a worker, CI) stays still.
func Enabled() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(envName))) {
	case "0", "off", "false", "no":
		return false
	case "1", "on", "true", "yes":
		return true
	}
	return Load().On
}

// Supported says whether taps can be made on this system.
func Supported() error {
	if goos != "darwin" {
		return fmt.Errorf("the trackpad can be tapped on macOS only (this is %s)", goos)
	}
	return nil
}

// Seams for tests: the platform, the clock, how the helper is started, run and built.
var (
	goos  = runtime.GOOS
	now   = time.Now
	start = func(cmd *exec.Cmd) error {
		detach(cmd)
		if err := cmd.Start(); err != nil {
			return err
		}
		go cmd.Wait() // the tap ends by itself; waiting only keeps a long-lived caller (the worker, the MCP server) free of zombies
		return nil
	}
	run = func(cmd *exec.Cmd) ([]byte, error) { return cmd.CombinedOutput() }
	// haveTools says whether the Mac has a developer toolchain: asking `cc` without one makes macOS open
	// an installer dialog, so this is asked first.
	haveTools = func() error { return exec.Command("xcode-select", "-p").Run() }
	compile   = func(src, out string) ([]byte, error) {
		return exec.Command("cc", "-O2", "-o", out, src, "-framework", "CoreFoundation").CombinedOutput()
	}
)

var (
	gapMu  sync.Mutex
	played = map[Event]time.Time{}
)

// Options says more about a tap than which event it is.
type Options struct {
	// Urgent is set when the message is urgent: quiet hours let it through (a Focus still does not).
	Urgent bool
	// Machine is the machine the message came from (the host part of its sender), whose voice the tap
	// takes when voices are on. "" for a tap that is no one's, or a message from the system.
	Machine string
}

// Play taps the trackpad for e, in the background, when taps are on. Quiet hours (`aivoicebus quiet`)
// silence it, except for urgent, which is what they let through for messages too. A macOS Focus that is on
// (Sleep, Personal, Do Not Disturb, ...) silences it whatever the message: the person asked not to be
// disturbed, and unlike quiet hours that is said by the Mac itself, so nothing needs setting up. Several of
// one event within a fraction of a second are one tap. An arrival from a machine takes that machine's
// voice unless the person turned voices off. The keyboard light (`aivoicebus light`) is asked for the same event
// under the same rules, whether or not taps are on. It never reports a problem: see Test.
func Play(e Event, o Options) {
	taps, light := Enabled(), LightEnabled()
	if (!taps && !light) || (!o.Urgent && config.LoadQuiet().Active(now())) {
		return
	}
	s := Load()
	if !s.IgnoreFocus {
		if modes, _ := ActiveFocus(); len(modes) > 0 { // a state that cannot be read counts as none: `aivoicebus sound` says so
			return
		}
	}
	if light { // the keyboard light is another output of the same event, under the same quiet hours and Focus (light.go)
		playLight(e, o.Machine)
	}
	if !taps {
		return
	}
	gapMu.Lock()
	t := now()
	if last, ok := played[e]; ok && t.Sub(last) < e.Gap() {
		gapMu.Unlock()
		return
	}
	if e.Gap() > minGap && !claimShared(e, t) { // a long gap is kept by every process of this Mac, not only this one
		gapMu.Unlock()
		return
	}
	played[e] = t
	gapMu.Unlock()
	s = s.forEvent(e)
	if p, err := Resolve(s.Name(e), e); err == nil {
		if o.Machine != "" && s.Voices() && e.Arrives() {
			_, v := VoiceOf(o.Machine)
			p = p.In(v)
		}
		if cmds, err := commands(s, p); err == nil {
			for _, cmd := range cmds {
				_ = start(cmd)
			}
		}
	}
}

// claimShared is the gap of an event that has a long one, kept across the processes of this Mac: the hooks, the
// commands and the listener are each a process of their own, and without it each of them would tap for its own
// message within the same second. The time of the last tap is one number in a small file; false means another
// process tapped e less than e.Gap() ago. It is best effort like the rest of Play: a file that cannot be read or
// written lets the tap through, and two processes that look at the same moment may both tap.
func claimShared(e Event, t time.Time) bool {
	d := config.Dir()
	if d == "" {
		return true
	}
	path := filepath.Join(d, "sound-"+string(e))
	if text, err := config.ReadSmall(path); err == nil {
		if ns, err := strconv.ParseInt(strings.TrimSpace(text), 10, 64); err == nil {
			if since := t.Sub(time.Unix(0, ns)); since >= 0 && since < e.Gap() {
				return false
			}
		}
	}
	if os.MkdirAll(d, 0o700) != nil {
		return true
	}
	f, err := os.CreateTemp(d, ".sound-"+string(e)+"-*") // mode 0600, a name of its own for two processes at once
	if err != nil {
		return true
	}
	_, werr := f.WriteString(strconv.FormatInt(t.UnixNano(), 10) + "\n")
	if cerr := f.Close(); werr != nil || cerr != nil || os.Rename(f.Name(), path) != nil {
		_ = os.Remove(f.Name())
	}
	return true
}

// Test taps the pattern the person chose for e now, whether or not taps are on and whatever the hour, and
// waits for it to end. The error says what is missing: no helper built, no trackpad, a pattern that is gone.
func Test(e Event) error {
	s := Load()
	p, err := Resolve(s.Name(e), e)
	if err != nil {
		return err
	}
	return tapNow(s.forEvent(e), p)
}

// TestVoice taps the pattern the person chose for e in the voice of machine now, whether or not voices are
// on: it is what `sound voices test` asks for.
func TestVoice(e Event, machine string) error {
	s := Load()
	p, err := Resolve(s.Name(e), e)
	if err != nil {
		return err
	}
	_, v := VoiceOf(machine)
	return tapNow(s.forEvent(e), p.In(v))
}

// TestPattern taps p now, at the saved level, through whatever the output setting comes to, and waits for it to end.
func TestPattern(p Pattern) error { return tapNow(Load(), p) }

// tapNow taps p now under s and waits for it to end.
func tapNow(s Settings, p Pattern) error {
	cmds, err := commands(s, p)
	if err != nil {
		return err
	}
	var first error
	failed := 0
	for _, cmd := range cmds {
		out, err := run(cmd)
		if err == nil {
			continue
		}
		failed++
		if first != nil {
			continue
		}
		msg := strings.TrimSpace(string(out))
		switch {
		case msg != "" && filepath.Base(cmd.Path) == "afplay":
			first = fmt.Errorf("the speaker player failed: %s", msg)
		case msg != "":
			first = errors.New(strings.TrimPrefix(msg, helperName+": "))
		case filepath.Base(cmd.Path) == "afplay":
			first = fmt.Errorf("the speaker player failed: %v", err)
		default:
			first = fmt.Errorf("the trackpad helper failed: %v", err)
		}
	}
	if failed == len(cmds) { // one that works is a tap; "both" with one half missing is not an error
		return first
	}
	return nil
}

// command is the helper's command line for p under s, or the reason there is none.
func command(s Settings, p Pattern) (*exec.Cmd, error) {
	if err := Supported(); err != nil {
		return nil, err
	}
	path, err := helperReady()
	if err != nil {
		return nil, err
	}
	// the helper takes nothing under MinLevel: a faint event on the lowest saved level taps at that, the least it can
	args := append([]string{"--level", strconv.FormatFloat(max(s.level(), MinLevel), 'f', 2, 64)}, p.Args...)
	return exec.Command(path, args...), nil
}

// ---- the helper ----

//go:embed helper/haptic.c
var helperSource []byte

const helperName = "aivoicebus-haptic"

// HelperFile is where the helper of this release lives under the config directory dir: the name carries a hash of
// its source, so a release with a changed helper builds its own and never runs an old one. A machine's facts look
// for it there (stat only), which is why it is a function of the directory.
func HelperFile(dir string) string {
	sum := sha256.Sum256(helperSource)
	return filepath.Join(dir, "bin", helperName+"-"+hex.EncodeToString(sum[:4]))
}

// helperPath is where the helper for this release lives.
func helperPath() string {
	d := config.Dir()
	if d == "" {
		return ""
	}
	return HelperFile(d)
}

// helperReady returns the helper's path when it is built and is the person's own, not writable by others.
func helperReady() (string, error) {
	p := helperPath()
	if p == "" {
		return "", errors.New("no home directory to keep the helper in")
	}
	fi, err := os.Lstat(p)
	switch {
	case err != nil:
		return "", errors.New("the trackpad helper is not built yet: run `aivoicebus sound setup`")
	case !fi.Mode().IsRegular() || fi.Mode().Perm()&0o022 != 0 || fi.Mode().Perm()&0o100 == 0:
		return "", fmt.Errorf("%s is not a private executable file; remove it and run `aivoicebus sound setup`", p)
	}
	return p, nil
}

// Setup builds the helper from its embedded source unless this release's is there, and says which. It
// needs the Mac's developer tools (Xcode or `xcode-select --install`) once; nothing is downloaded.
func Setup() (path string, built bool, err error) {
	if err := Supported(); err != nil {
		return "", false, err
	}
	if p, err := helperReady(); err == nil {
		return p, false, nil
	}
	target := helperPath()
	if target == "" {
		return "", false, errors.New("no home directory to keep the helper in")
	}
	if haveTools() != nil {
		return "", false, errors.New("building the trackpad helper needs the Mac's developer tools (Xcode, or run `xcode-select --install`); nothing else is needed")
	}
	dir := filepath.Dir(target)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", false, err
	}
	src, err := os.CreateTemp(dir, ".haptic-*.c")
	if err != nil {
		return "", false, err
	}
	defer os.Remove(src.Name())
	if _, err := src.Write(helperSource); err != nil {
		src.Close()
		return "", false, err
	}
	if err := src.Close(); err != nil {
		return "", false, err
	}
	tmp := target + ".build"
	defer os.Remove(tmp)
	if out, err := compile(src.Name(), tmp); err != nil {
		return "", false, fmt.Errorf("the compiler failed: %s", strings.TrimSpace(string(out)))
	}
	if err := os.Chmod(tmp, 0o700); err != nil {
		return "", false, err
	}
	if err := os.Rename(tmp, target); err != nil {
		return "", false, err
	}
	if old, _ := filepath.Glob(filepath.Join(dir, helperName+"-*")); len(old) > 0 { // helpers of earlier releases
		for _, o := range old {
			if o != target {
				_ = os.Remove(o)
			}
		}
	}
	return target, true, nil
}

// Probe asks the helper which trackpad it finds, without tapping it: "" and an error when there is none.
func Probe() (string, error) {
	if err := Supported(); err != nil {
		return "", err
	}
	path, err := helperReady()
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second) // a helper that hangs must not hold a hook
	defer cancel()
	out, err := run(exec.CommandContext(ctx, path, "--probe"))
	msg := strings.TrimSpace(string(out))
	if err != nil {
		return "", errors.New(strings.TrimPrefix(msg, helperName+": "))
	}
	return msg, nil
}

// Describe is what e does under s: name is the pattern it taps (a default is named too, so the person sees
// which), or Off, and desc says what that feels like, "" for Off. err says why a setting plays nothing (a
// pattern that is not there); name is then as it was typed. It is a lookup in the tables, so it answers the
// same on every system: whether this one can tap at all is Supported and Probe.
func Describe(s Settings, e Event) (name, desc string, err error) {
	name = s.Name(e)
	p, err := Resolve(name, e)
	if errors.Is(err, errSilent) {
		return Off, "", nil
	}
	if err != nil {
		return name, "", err
	}
	desc = p.Desc
	if k := e.Strength(); k != 1 {
		desc += fmt.Sprintf(", at %.0f%% of the level", k*100)
	}
	return p.Name, desc, nil
}
