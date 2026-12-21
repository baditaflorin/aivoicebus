package cli

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/baditaflorin/aivoicebus/internal/config"
	"github.com/baditaflorin/aivoicebus/internal/identity"
	"github.com/baditaflorin/aivoicebus/internal/msg"
	"github.com/baditaflorin/aivoicebus/internal/outbox"
	"github.com/baditaflorin/aivoicebus/internal/sound"
)

var soundUsage = "usage: aivoicebus sound [on | off | toggle | setup | test [EVENT|PATTERN] | set EVENT PATTERN|off|default | level 0.1-1 | output [auto|trackpad|speaker|both] | focus [follow|ignore] | voices [on|off | test [MACHINE...] | MACHINE...] | hooks [status|install|uninstall|after] | list]   (EVENT: " + soundEventNames + ")"

// soundEventNames is the events as an error or the usage line names them.
var soundEventNames = func() string {
	names := make([]string, len(sound.Events))
	for i, e := range sound.Events {
		names[i] = string(e)
	}
	return strings.Join(names, ", ")
}()

// soundCmd shows or changes the one setting for what a message does to the trackpad of this Mac: it
// taps when a message is sent, when one arrives (a task, an urgent one, one that needs the person, an
// end, a done, a stuck agent, a task of this machine's taken or answered), when one is taken back, and in the
// pitch of the machine an arrival came from. The sound comes from the
// Force Touch trackpad's motor, so the Mac can stay muted. Off until the person turns it on (see
// internal/sound).
func soundCmd(args []string, s Streams) error {
	fs := newFlagSet("sound")
	asJSON := fs.Bool("json", false, "print the setting as JSON")
	if err := parseFlags(fs, args, s); err != nil {
		return err
	}
	rest := takeJSON(fs.Args(), asJSON)
	var word string
	if len(rest) > 0 {
		word, rest = strings.ToLower(rest[0]), rest[1:]
	}
	switch word {
	case "":
		return soundStatus(s, *asJSON)
	case "on", "off", "toggle":
		return soundSwitch(word, s)
	case "setup":
		return soundSetup(s)
	case "list":
		for _, p := range sound.Presets() {
			fmt.Fprintf(s.Out, "%-7s %s\n", p.Name, p.Desc)
		}
		fmt.Fprintln(s.Out, "\nevents (`sound set EVENT PATTERN` changes what one taps):")
		for _, e := range sound.Events {
			fmt.Fprintf(s.Out, "%-9s %s\n", e, e.When())
		}
		return nil
	case "test":
		return soundTest(rest, s)
	case "set":
		return soundSet(rest, s)
	case "level":
		return soundLevel(rest, s)
	case "output":
		return soundOutput(rest, s)
	case "focus":
		return soundFocus(rest, s)
	case "voices":
		return soundVoices(rest, *asJSON, s)
	case "hooks":
		return soundHooks(rest, *asJSON, s)
	case "hook":
		return soundHookCmd(rest, s) // internal: what the hooks of `sound hooks install` run
	}
	return outbox.Usagef("sound: %q is not a command here\n%s", word, soundUsage)
}

// soundReady makes what the output setting needs (the trackpad helper, unless only the speakers are wanted) and
// says what taps will come of it: use is "trackpad", "speaker" or "trackpad and speaker", why what is missing of what
// was asked for. The error is what stands in the way of any tap at all, in words a person can act on.
func soundReady(st sound.Settings) (use, why string, err error) {
	if err := sound.Supported(); err != nil {
		return "", "", err
	}
	var setupErr error
	if st.OutputSetting() != sound.OutputSpeaker {
		if _, _, setupErr = sound.Setup(); setupErr != nil && st.OutputSetting() == sound.OutputTrackpad {
			return "", "", setupErr
		}
	}
	use, why = sound.Using(st)
	if use == "none" {
		if setupErr != nil {
			why = setupErr.Error() + "; " + why
		}
		return "", "", errors.New(why)
	}
	if setupErr != nil && strings.Contains(why, "no haptic trackpad") {
		why = "no haptic trackpad here: " + setupErr.Error()
	}
	return use, why, nil
}

func soundSetup(s Streams) error {
	if err := sound.Supported(); err != nil {
		return outbox.Usagef("sound setup: %v", err)
	}
	if sound.Load().OutputSetting() == sound.OutputSpeaker {
		fmt.Fprintln(s.Out, "nothing to build: the output is the speakers, which need no helper (`aivoicebus sound output auto` uses the trackpad where there is one)")
		return nil
	}
	_, built, err := sound.Setup()
	if err != nil {
		return outbox.Usagef("sound setup: %v", err)
	}
	trackpad, err := sound.Probe()
	if err != nil {
		return outbox.Usagef("sound setup: %v", err)
	}
	if built {
		fmt.Fprintln(s.Out, "built the trackpad helper")
	} else {
		fmt.Fprintln(s.Out, "the trackpad helper is already built")
	}
	fmt.Fprintln(s.Out, trackpad)
	return nil
}

// forgetTapFacts drops the kept answer of what this machine has, so that the taps fact (`who --has taps`) follows a
// change of the setting at the next hook instead of up to five minutes later.
func forgetTapFacts() {
	if p := identity.FactsCache(); p != "" {
		_ = os.Remove(p)
	}
}

// soundSwitch is the master switch: on, off, or the other of the two. Each event can also be silenced
// by itself (`sound set sent off`), and AIVOICEBUS_SOUND=0 or 1 decides for one process whatever is saved.
func soundSwitch(word string, s Streams) error {
	want := word == "on"
	if word == "toggle" {
		want = !sound.Load().On
	}
	var use, why string
	if want { // on needs a way to tap, the trackpad or the speakers: refused now, not left silent
		var err error
		if use, why, err = soundReady(sound.Load()); err != nil {
			return outbox.Usagef("sound: %v", err)
		}
	}
	if err := sound.Update(func(st *sound.Settings) error { st.On = want; return nil }); err != nil {
		return err
	}
	forgetTapFacts()
	switch {
	case !want:
		fmt.Fprintln(s.Out, "sounds: off")
	case use == "trackpad":
		fmt.Fprintln(s.Out, "sounds: on. The trackpad taps, so the Mac can stay muted. Feel them with `aivoicebus sound test`; quiet hours silence them (`aivoicebus quiet`)")
	default:
		line := "sounds: on, through the " + use + "s"
		if use == "trackpad and speaker" {
			line = "sounds: on, through the trackpad and the speakers"
		}
		if why != "" {
			line += " (" + why + ")"
		}
		fmt.Fprintln(s.Out, line+". Hear them with `aivoicebus sound test` (the volume must be up); quiet hours silence them (`aivoicebus quiet`)")
	}
	if env := strings.TrimSpace(os.Getenv("AIVOICEBUS_SOUND")); env != "" && sound.Enabled() != want {
		fmt.Fprintf(s.Out, "note: AIVOICEBUS_SOUND=%s in this environment overrides the saved setting\n", env)
	}
	return nil
}

func soundTest(rest []string, s Streams) error {
	if len(rest) > 1 {
		return outbox.Usagef("%s", soundUsage)
	}
	if err := sound.Supported(); err != nil {
		return outbox.Usagef("sound test: %v", err)
	}
	if sound.Load().OutputSetting() != sound.OutputSpeaker {
		_, _, _ = sound.Setup() // a test is the first thing a person tries: build what it needs, best effort (the speakers may do)
	}
	if len(rest) == 1 {
		if e, ok := sound.ParseEvent(rest[0]); ok {
			return soundTapEvents(s, []sound.Event{e})
		}
		p, err := sound.Resolve(rest[0], sound.Sent)
		if err != nil || strings.EqualFold(rest[0], sound.Off) || strings.EqualFold(rest[0], sound.Default) {
			return outbox.Usagef("sound test: %q is not an event (%s) or a pattern (`aivoicebus sound list`)", rest[0], soundEventNames)
		}
		fmt.Fprintf(s.Out, "%-9s %s\n", p.Name, p.Desc)
		if err := sound.TestPattern(p); err != nil {
			return fmt.Errorf("sound test: %v", err)
		}
		soundFocusNote(s)
		return nil
	}
	if err := soundTapEvents(s, sound.Events); err != nil {
		return err
	}
	soundFocusNote(s)
	return nil
}

// soundFocusNote says, after a test, that the real taps are silent right now because a Focus is on: a test taps
// through it, which would otherwise make the person think the real ones will.
func soundFocusNote(s Streams) {
	if sound.Load().IgnoreFocus {
		return
	}
	if modes, _ := sound.ActiveFocus(); len(modes) > 0 {
		if len(modes) > 1 {
			fmt.Fprintf(s.Out, "note: %s are on, so the real taps are silent until they end (`aivoicebus sound focus ignore` taps through them)\n", strings.Join(modes, ", "))
		} else {
			fmt.Fprintf(s.Out, "note: %s is on, so the real taps are silent until it ends (`aivoicebus sound focus ignore` taps through it)\n", modes[0])
		}
	}
}

func soundTapEvents(s Streams, events []sound.Event) error {
	for i, e := range events {
		name, desc, err := sound.Describe(sound.Load(), e)
		if err != nil {
			return outbox.Usagef("sound test: %s: %v", e, err)
		}
		if name == sound.Off {
			fmt.Fprintf(s.Out, "%-9s off\n", e)
			continue
		}
		fmt.Fprintf(s.Out, "%-9s %s (%s)\n", e, name, desc)
		if err := sound.Test(e); err != nil {
			return fmt.Errorf("sound test: %s: %v", e, err)
		}
		if i < len(events)-1 {
			time.Sleep(700 * time.Millisecond) // long enough to tell one from the next
		}
	}
	return nil
}

// soundOutput shows or sets where taps are made: the trackpad, the speakers, both, or (the default) the trackpad
// where this Mac has a haptic one and the speakers where it has not, which is the iMac with a mouse.
func soundOutput(rest []string, s Streams) error {
	if len(rest) > 1 {
		return outbox.Usagef("%s", soundUsage)
	}
	if len(rest) == 1 {
		o, ok := sound.ParseOutput(rest[0])
		if !ok {
			return outbox.Usagef("sound output: %q is not auto, trackpad, speaker or both", rest[0])
		}
		if o == sound.OutputAuto {
			o = ""
		}
		if err := sound.Update(func(st *sound.Settings) error { st.Output = o; return nil }); err != nil {
			return err
		}
		forgetTapFacts()
	}
	fmt.Fprintln(s.Out, soundOutputLine(sound.Load()))
	return nil
}

// soundOutputLine is the one line that says where taps go on this Mac now.
func soundOutputLine(st sound.Settings) string {
	use, why := sound.Using(st)
	line := fmt.Sprintf("output: %s, using the %s", st.OutputSetting(), use)
	if use == "none" {
		line = fmt.Sprintf("!! output: %s, nothing can tap", st.OutputSetting())
	}
	if why != "" {
		line += " (" + why + ")"
	}
	return line
}

// soundFocus shows which Focus modes the Mac is in, or changes whether taps wait for them to end. The state is read
// from the Mac itself (see internal/sound), so there is nothing to tell aivoicebus about Sleep or Personal.
func soundFocus(rest []string, s Streams) error {
	if len(rest) > 1 {
		return outbox.Usagef("%s", soundUsage)
	}
	if len(rest) == 1 {
		word := strings.ToLower(rest[0])
		if word != "follow" && word != "ignore" {
			return outbox.Usagef("sound focus: %q is not follow or ignore", rest[0])
		}
		if err := sound.Update(func(st *sound.Settings) error { st.IgnoreFocus = word == "ignore"; return nil }); err != nil {
			return err
		}
	}
	fmt.Fprintln(s.Out, soundFocusLine(sound.Load()))
	return nil
}

// soundFocusLine is the one line that says what the Mac's Focus does to the taps now.
func soundFocusLine(st sound.Settings) string {
	are := func(modes []string) string { // "Sleep is on", "Personal, Sleep are on"
		if len(modes) > 1 {
			return strings.Join(modes, ", ") + " are on"
		}
		return strings.Join(modes, ", ") + " is on"
	}
	modes, err := sound.ActiveFocus()
	switch {
	case st.IgnoreFocus:
		line := "focus: ignored, taps do not wait for a Focus (`aivoicebus sound focus follow` makes them)"
		if len(modes) > 0 {
			line += "; " + are(modes) + " now"
		}
		return line
	case err != nil:
		return "!! focus: " + err.Error()
	case len(modes) > 0:
		return "focus: " + are(modes) + ": taps are silent until it ends"
	}
	return "focus: none is on; taps wait for one to end (Sleep, Personal, Do Not Disturb...)"
}

func soundSet(rest []string, s Streams) error {
	if len(rest) != 2 {
		return outbox.Usagef("%s", soundUsage)
	}
	e, ok := sound.ParseEvent(rest[0])
	if !ok {
		return outbox.Usagef("sound set: %q is not an event (%s)", rest[0], soundEventNames)
	}
	name := strings.ToLower(rest[1])
	if _, err := sound.Resolve(name, e); err != nil && name != sound.Off { // a name that is not there is refused now, not felt as nothing later
		return outbox.Usagef("sound set: %v", err)
	}
	err := sound.Update(func(st *sound.Settings) error {
		if name == sound.Default {
			delete(st.Patterns, e)
			return nil
		}
		if st.Patterns == nil {
			st.Patterns = map[sound.Event]string{}
		}
		st.Patterns[e] = name
		return nil
	})
	if err != nil {
		return err
	}
	fmt.Fprintf(s.Out, "%s: %s\n", e, name)
	return nil
}

func soundLevel(rest []string, s Streams) error {
	if len(rest) != 1 {
		return outbox.Usagef("%s", soundUsage)
	}
	v := 0.0 // the default
	if arg := strings.ToLower(rest[0]); arg != "default" {
		var err error
		if v, err = strconv.ParseFloat(strings.TrimSuffix(arg, "%"), 64); err != nil {
			return outbox.Usagef("sound level: %q is not a number from 0.1 to 1 (or `default`)", rest[0])
		}
		if strings.HasSuffix(arg, "%") {
			v /= 100
		}
		if !sound.ValidLevel(v) {
			return outbox.Usagef("sound level: %q is out of range: from 0.1 to 1 (or `default`)", rest[0])
		}
	}
	if err := sound.Update(func(st *sound.Settings) error { st.Level = v; return nil }); err != nil {
		return err
	}
	if v == 0 {
		fmt.Fprintf(s.Out, "level: default (%.2f of the motor's normal strength)\n", sound.DefaultLevel)
	} else {
		fmt.Fprintf(s.Out, "level: %.2f of the motor's normal strength\n", v)
	}
	return nil
}

func soundStatus(s Streams, asJSON bool) error {
	st := sound.Load()
	on := sound.Enabled()
	type row struct {
		Event   string `json:"event"`
		Pattern string `json:"pattern"`          // what it taps: a name, or off
		Chosen  bool   `json:"chosen,omitempty"` // the person picked it; false for the release's own
		Desc    string `json:"desc,omitempty"`
		Error   string `json:"error,omitempty"`
	}
	var rows []row
	for _, e := range sound.Events {
		name, desc, err := sound.Describe(st, e)
		r := row{Event: string(e), Pattern: name, Chosen: st.Name(e) != sound.Default, Desc: desc}
		if err != nil {
			r.Error = err.Error()
		}
		rows = append(rows, r)
	}
	trackpad, probeErr := sound.Probe() // no tap: only which trackpad the helper finds
	focus, focusErr := sound.ActiveFocus()
	using, usingWhy := sound.Using(st)
	env := strings.TrimSpace(os.Getenv("AIVOICEBUS_SOUND"))
	quiet := config.LoadQuiet().Active(time.Now())
	level := st.Level
	if level == 0 {
		level = sound.DefaultLevel
	}
	if asJSON {
		v := struct {
			On       bool    `json:"on"`
			Saved    bool    `json:"saved"` // the saved setting; on may differ when AIVOICEBUS_SOUND says so
			Level    float64 `json:"level"`
			Quiet    bool    `json:"quiet_now"`
			Trackpad string  `json:"trackpad,omitempty"`
			Problem  string  `json:"problem,omitempty"`
			// FollowFocus: taps wait for a macOS Focus to end. Focus names the ones on now, FocusProblem
			// says why that could not be read.
			Output       string   `json:"output"` // the setting: auto, trackpad, speaker or both
			Using        string   `json:"using"`  // what it comes to on this Mac now
			UsingWhy     string   `json:"using_why,omitempty"`
			FollowFocus  bool     `json:"follow_focus"`
			Focus        []string `json:"focus"`
			FocusProblem string   `json:"focus_problem,omitempty"`
			// Voices: an arrival taps in the pitch of the machine it came from; Voice is this machine's own.
			Voices bool       `json:"voices"`
			Voice  voiceEntry `json:"voice"`
			Events []row      `json:"events"`
		}{On: on, Saved: st.On, Level: level, Quiet: quiet, Trackpad: trackpad, Output: st.OutputSetting(), Using: using, UsingWhy: usingWhy, FollowFocus: !st.IgnoreFocus, Focus: focus, Voices: st.Voices(), Voice: voiceFor(thisMachine()), Events: rows}
		if probeErr != nil {
			v.Problem = probeErr.Error()
		}
		if focusErr != nil {
			v.FocusProblem = focusErr.Error()
		}
		if v.Focus == nil {
			v.Focus = []string{}
		}
		return writeJSON(s.Out, v)
	}
	state := "off"
	if on {
		state = "on"
	}
	fmt.Fprintf(s.Out, "sounds: %s", state)
	if env != "" && on != st.On {
		fmt.Fprintf(s.Out, " (AIVOICEBUS_SOUND=%s overrides the saved setting, which is %t)", env, st.On)
	}
	fmt.Fprintln(s.Out)
	width := 0
	for _, r := range rows {
		width = max(width, len(r.Pattern))
	}
	for _, r := range rows {
		pattern := r.Pattern
		if !r.Chosen {
			pattern += " (default)"
		}
		line := fmt.Sprintf("  %-9s %-*s", r.Event, width+10, pattern)
		switch {
		case r.Error != "":
			line += "   !! " + r.Error
		case r.Desc != "":
			line += "   " + r.Desc
		}
		fmt.Fprintln(s.Out, line)
	}
	fmt.Fprintf(s.Out, "level: %.2f of the motor's normal strength\n", level)
	fmt.Fprintln(s.Out, soundOutputLine(st))
	if probeErr != nil {
		fmt.Fprintf(s.Out, "!! trackpad: %v\n", probeErr)
	} else {
		fmt.Fprintf(s.Out, "trackpad: %s\n", trackpad)
	}
	if quiet {
		fmt.Fprintln(s.Out, "quiet hours are active now: only an urgent message arriving makes a tap")
	}
	fmt.Fprintln(s.Out, soundFocusLine(st))
	fmt.Fprintln(s.Out, soundVoicesLine(st))
	fmt.Fprintln(s.Out, lightStatusLine())
	if !on {
		fmt.Fprintln(s.Out, "turn them on with `aivoicebus sound on`; `aivoicebus sound test` taps each one first")
	}
	return nil
}

// ---- voices ----

// thisMachine is the machine this process runs on, as the bus names it.
func thisMachine() string { return msg.HostOf(identity.Me()) }

// voiceEntry is a machine and the voice it has, for the listing and --json.
type voiceEntry struct {
	Machine string  `json:"machine"`
	Voice   string  `json:"voice"`
	Pitch   float64 `json:"pitch"` // the factor on every tone's frequency
}

func voiceFor(machine string) voiceEntry {
	machine = sound.MachineName(machine)
	_, v := sound.VoiceOf(machine)
	return voiceEntry{Machine: machine, Voice: v.Name, Pitch: v.Pitch}
}

// soundVoicesLine is the one line that says whether an arrival takes its sender's pitch.
func soundVoicesLine(st sound.Settings) string {
	if !st.Voices() {
		return "voices: off, every arrival taps in its event's own pitch (`aivoicebus sound voices on` gives each machine one)"
	}
	return "voices: on, an arrival taps in the pitch of the machine it came from (`aivoicebus sound voices` lists them)"
}

// soundVoices switches voices on or off, taps them, or lists which machine has which: this one, the ones
// it has heard from, and any named on the command line. A voice comes from the machine's name alone, so
// every Mac gives the same machine the same voice and nothing is saved but the switch.
func soundVoices(rest []string, asJSON bool, s Streams) error {
	word := ""
	if len(rest) > 0 {
		word = strings.ToLower(rest[0])
	}
	switch word {
	case "on", "off":
		if len(rest) != 1 {
			return outbox.Usagef("%s", soundUsage)
		}
		if err := sound.Update(func(st *sound.Settings) error { st.NoVoices = word == "off"; return nil }); err != nil {
			return err
		}
		fmt.Fprintln(s.Out, soundVoicesLine(sound.Load()))
		return nil
	case "test":
		return soundVoicesTest(rest[1:], s)
	}
	return soundVoicesList(rest, asJSON, s)
}

// voiceMachines is the machines to show: this one first, then the ones heard from, then any asked for.
func voiceMachines(asked []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, group := range [][]string{{thisMachine()}, sound.KnownMachines(), asked} {
		for _, m := range group {
			if m = sound.MachineName(m); m != "" && !seen[m] {
				seen[m] = true
				out = append(out, m)
			}
		}
	}
	return out
}

func soundVoicesList(asked []string, asJSON bool, s Streams) error {
	st := sound.Load()
	machines := voiceMachines(asked)
	shared := sound.Shared(machines)
	if asJSON {
		type entry struct {
			voiceEntry
			This bool `json:"this,omitempty"`
		}
		v := struct {
			Voices   bool       `json:"voices"`
			Machines []entry    `json:"machines"`
			Shared   [][]string `json:"shared,omitempty"` // machines that sound alike
		}{Voices: st.Voices(), Shared: shared}
		for _, m := range machines {
			v.Machines = append(v.Machines, entry{voiceEntry: voiceFor(m), This: m == thisMachine()})
		}
		return writeJSON(s.Out, v)
	}
	fmt.Fprintln(s.Out, soundVoicesLine(st))
	width := 0
	for _, m := range machines {
		width = max(width, len(m))
	}
	for _, m := range machines {
		e := voiceFor(m)
		line := fmt.Sprintf("  %-*s  %-7s x%.2f", width, m, e.Voice, e.Pitch)
		if m == thisMachine() {
			line += "   (this machine)"
		}
		fmt.Fprintln(s.Out, line)
	}
	for _, g := range shared {
		fmt.Fprintf(s.Out, "!! %s have one voice, so their taps sound alike (a voice comes from the machine's name alone; there are %d)\n", strings.Join(g, ", "), len(sound.Voices()))
	}
	fmt.Fprintln(s.Out, "feel them with `aivoicebus sound voices test`")
	return nil
}

// soundVoicesTest taps the received pattern in each machine's voice, one after the other: the machines
// named, or every one the listing shows.
func soundVoicesTest(names []string, s Streams) error {
	if err := sound.Supported(); err != nil {
		return outbox.Usagef("sound voices test: %v", err)
	}
	if _, _, err := sound.Setup(); err != nil {
		return outbox.Usagef("sound voices test: %v", err)
	}
	machines := voiceMachines(nil)
	if len(names) > 0 { // only the ones asked for
		machines = nil
		for _, m := range names {
			if m = sound.MachineName(m); m != "" {
				machines = append(machines, m)
			}
		}
	}
	width := 0
	for _, m := range machines {
		width = max(width, len(m))
	}
	name, _, err := sound.Describe(sound.Load(), sound.Received)
	if err != nil {
		return outbox.Usagef("sound voices test: received: %v", err)
	}
	if name == sound.Off {
		return outbox.Usagef("sound voices test: the received event is set to off (`aivoicebus sound set received default`)")
	}
	for i, m := range machines {
		e := voiceFor(m)
		fmt.Fprintf(s.Out, "%-*s  %s (%s, x%.2f)\n", width, m, sound.Received, e.Voice, e.Pitch)
		if err := sound.TestVoice(sound.Received, m); err != nil {
			return fmt.Errorf("sound voices test: %v", err)
		}
		if i < len(machines)-1 {
			time.Sleep(700 * time.Millisecond)
		}
	}
	return nil
}
