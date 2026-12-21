package sound

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Where a tap is made. A Mac with a Force Touch trackpad taps it (and can stay muted); a Mac with none (an iMac
// with a mouse, a Mac mini) has no motor, and some people want to hear the bus on the speakers anyway. The
// speaker output plays the macOS system sound that stands for the pattern, with `afplay`, which every Mac has and
// which needs no developer tools: the same events, the same quiet hours and Focus rules, a different organ.
const (
	OutputAuto     = "auto"     // the trackpad when this Mac has one that works, else the speakers (the default)
	OutputTrackpad = "trackpad" // only the trackpad: nothing when there is none
	OutputSpeaker  = "speaker"  // only the speakers
	OutputBoth     = "both"     // the trackpad and the speakers
)

// Outputs lists the settings of `sound output`.
var Outputs = []string{OutputAuto, OutputTrackpad, OutputSpeaker, OutputBoth}

// ParseOutput reads an output name.
func ParseOutput(s string) (string, bool) {
	for _, o := range Outputs {
		if o == strings.ToLower(strings.TrimSpace(s)) {
			return o, true
		}
	}
	return "", false
}

// OutputSetting is the output the person chose, auto when none was made.
func (s Settings) OutputSetting() string { return s.output() }

// output is the setting, auto when none was made.
func (s Settings) output() string {
	if o, ok := ParseOutput(s.Output); ok {
		return o
	}
	return OutputAuto
}

// Which system sound stands for each pattern on the speakers: short and distinct, so two patterns that feel
// different on the trackpad also sound different. They are macOS's own, in /System/Library/Sounds.
var speakerSounds = map[string]string{
	"tick": "Pop", "tock": "Tink", "double": "Glass", "rise": "Hero", "fall": "Funk", "thud": "Basso", "buzz": "Sosumi",
	"knock": "Morse", "settle": "Purr", "chime": "Ping", "rattle": "Frog",
	// pat is a tick made fainter, so it is the tick's sound: Pop is the quietest of macOS's own (measured: the lowest RMS of the
	// fourteen), and the event it is for plays it at a third of the saved volume (Event.Strength).
	"pat":   "Pop",
	"cheer": "Bottle", "clunk": "Blow",
	// macOS has fourteen sounds and there are more patterns than that: latch is the light two-click one and shares tock's Tink.
	"latch": "Tink", "arc": "Submarine",
}

// SpeakerSound names the system sound that stands for pattern name on the speakers ("" when there is none).
func SpeakerSound(name string) string { return speakerSounds[name] }

// Seams for tests: where the system sounds are, and whether the player is there.
var (
	systemSounds = "/System/Library/Sounds"
	haveAfplay   = func() bool { _, err := exec.LookPath("afplay"); return err == nil }
)

// speakerCommand is afplay's command line for p under s, or why there is none.
func speakerCommand(s Settings, p Pattern) (*exec.Cmd, error) {
	if !haveAfplay() {
		return nil, errors.New("speaker: there is no `afplay` on this system")
	}
	name := speakerSounds[p.Name]
	if name == "" {
		return nil, fmt.Errorf("speaker: no system sound stands for the pattern %q", p.Name)
	}
	file := filepath.Join(systemSounds, name+".aiff")
	if fi, err := os.Stat(file); err != nil || !fi.Mode().IsRegular() {
		return nil, fmt.Errorf("speaker: the system sound %s is not at %s", name, file)
	}
	return exec.Command("afplay", "-v", strconv.FormatFloat(s.level(), 'f', 2, 64), file), nil
}

// The trackpad's answer is asked of the helper (a few milliseconds) and kept for a minute by a process that
// stays up (the worker, the MCP server, a listener), so a Magic Trackpad plugged in later is found within a minute.
var (
	probeMu  sync.Mutex
	probeAt  time.Time
	probeOK  bool
	probeWhy string
)

// trackpadUsable says whether the helper is built and finds a trackpad with a haptic motor, and if not why not.
func trackpadUsable() (bool, string) {
	probeMu.Lock()
	defer probeMu.Unlock()
	if !probeAt.IsZero() && now().Sub(probeAt) < time.Minute {
		return probeOK, probeWhy
	}
	_, err := Probe()
	probeAt, probeOK, probeWhy = now(), err == nil, ""
	if err != nil {
		probeWhy = err.Error()
	}
	return probeOK, probeWhy
}

// Using says what the output setting comes to on this Mac now: "trackpad", "speaker", "trackpad and speaker" or
// "none", with the reason when a part of what was asked for is missing (the trackpad that is not there, a
// player that is not there). It asks the helper, so it is for status lines and `sound on`, not for a hot path.
func Using(s Settings) (use, why string) {
	if err := Supported(); err != nil {
		return "none", err.Error()
	}
	tp, tpWhy := trackpadUsable()
	_, spErr := speakerCommand(s, presets[0])
	sp := spErr == nil
	switch s.output() {
	case OutputTrackpad:
		if tp {
			return "trackpad", ""
		}
		return "none", "trackpad: " + tpWhy
	case OutputSpeaker:
		if sp {
			return "speaker", ""
		}
		return "none", spErr.Error()
	case OutputBoth:
		switch {
		case tp && sp:
			return "trackpad and speaker", ""
		case tp:
			return "trackpad", spErr.Error()
		case sp:
			return "speaker", "trackpad: " + tpWhy
		}
		return "none", "trackpad: " + tpWhy + "; " + spErr.Error()
	}
	switch { // auto
	case tp:
		return "trackpad", ""
	case sp:
		return "speaker", "no haptic trackpad here (" + tpWhy + ")"
	}
	return "none", "trackpad: " + tpWhy + "; " + spErr.Error()
}

// commands are the processes that make the tap for p under s: the helper, afplay or both, as the setting and
// this Mac allow. The error says why there is none.
func commands(s Settings, p Pattern) ([]*exec.Cmd, error) {
	if err := Supported(); err != nil {
		return nil, err
	}
	var cmds []*exec.Cmd
	var problems []string
	add := func(c *exec.Cmd, err error) {
		if err != nil {
			problems = append(problems, err.Error())
		} else {
			cmds = append(cmds, c)
		}
	}
	switch s.output() {
	case OutputTrackpad:
		add(command(s, p))
	case OutputSpeaker:
		add(speakerCommand(s, p))
	case OutputBoth:
		add(command(s, p))
		add(speakerCommand(s, p))
	default: // auto
		if ok, why := trackpadUsable(); ok {
			add(command(s, p))
		} else {
			problems = append(problems, "trackpad: "+why)
			add(speakerCommand(s, p))
		}
	}
	if len(cmds) == 0 {
		return nil, errors.New(strings.Join(problems, "; "))
	}
	return cmds, nil
}
