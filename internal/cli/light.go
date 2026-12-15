package cli

import (
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/baditaflorin/aivoicebus/internal/config"
	"github.com/baditaflorin/aivoicebus/internal/outbox"
	"github.com/baditaflorin/aivoicebus/internal/sound"
)

// lightProbe asks the helper which keyboard it finds and how it is: a seam for the tests, which have no keyboard.
var lightProbe = sound.LightProbe

var lightUsage = "usage: aivoicebus light [status | on | off | toggle | setup | test [EVENT [MACHINE]|PATTERN] | set EVENT PATTERN|off|default | signature [on|off|list|test|set MACHINE LETTER|reset MACHINE] | list]   (EVENT: " + soundEventNames + ")"

// lightCmd shows or changes the keyboard light: the backlight of this Mac's keyboard flashes when something needs
// the person (an approval, a question for them, a stuck agent, an urgent message, a task nobody took). It is
// another output of the same events the trackpad taps for (`aivoicebus sound`), kept apart because it is a switch
// of its own: some people want the flash and not the tap, and the other way round. Off until the person turns it
// on (see internal/sound/light.go).
func lightCmd(args []string, s Streams) error {
	fs := newFlagSet("light")
	asJSON := fs.Bool("json", false, "print the setting as JSON")
	if err := parseFlags(fs, args, s); err != nil {
		return err
	}
	rest := takeJSON(fs.Args(), asJSON)
	var word string
	if len(rest) > 0 {
		word, rest = strings.ToLower(rest[0]), rest[1:]
	}
	if word != "" && word != "status" && word != "list" && word != "signature" && *asJSON {
		return outbox.Usagef("light: --json is for the status")
	}
	switch word {
	case "", "status":
		if len(rest) != 0 {
			return outbox.Usagef("%s", lightUsage)
		}
		return lightStatus(s, *asJSON)
	case "on", "off", "toggle":
		if len(rest) != 0 {
			return outbox.Usagef("%s", lightUsage)
		}
		return lightSwitch(word, s)
	case "setup":
		return lightSetup(s)
	case "list":
		fmt.Fprintln(s.Out, "light patterns (`light set EVENT PATTERN` changes what one flashes):")
		for _, p := range sound.LightPresets() {
			fmt.Fprintf(s.Out, "%-8s %s\n", p.Name, p.Desc)
		}
		fmt.Fprintln(s.Out, "\nevents (the same ones `sound list` shows; the ones that need you flash by default):")
		for _, e := range sound.Events {
			def := sound.LightDefault(e)
			if def == "" {
				def = "off"
			}
			if sound.LightRefusal(e) != "" {
				def = "never"
			}
			fmt.Fprintf(s.Out, "%-9s %-8s %s\n", e, def, e.When())
		}
		return nil
	case "signature", "sign":
		return lightSignature(rest, *asJSON, s)
	case "test":
		return lightTest(rest, s)
	case "set":
		return lightSet(rest, s)
	}
	return outbox.Usagef("light: %q is not a command here\n%s", word, lightUsage)
}

// lightReady makes the helper and asks it for the keyboard: the line it prints says which. The error is what stands
// in the way of any flash, in words a person can act on.
func lightReady() (string, error) {
	if err := sound.LightSupported(); err != nil {
		return "", err
	}
	if _, _, err := sound.LightSetup(); err != nil {
		return "", err
	}
	return sound.LightProbe()
}

func lightSetup(s Streams) error {
	if err := sound.LightSupported(); err != nil {
		return outbox.Usagef("light setup: %v", err)
	}
	_, built, err := sound.LightSetup()
	if err != nil {
		return outbox.Usagef("light setup: %v", err)
	}
	kb, err := sound.LightProbe()
	if err != nil {
		return outbox.Usagef("light setup: %v", err)
	}
	if built {
		fmt.Fprintln(s.Out, "built the keyboard light helper")
	} else {
		fmt.Fprintln(s.Out, "the keyboard light helper is already built")
	}
	fmt.Fprintln(s.Out, kb)
	return nil
}

// lightSwitch is the master switch: on, off, or the other of the two. Each event can also be silenced by itself
// (`light set approval off`), and AIVOICEBUS_LIGHT=0 or 1 decides for one process whatever is saved.
func lightSwitch(word string, s Streams) error {
	want := word == "on"
	if word == "toggle" {
		want = !sound.LightLoad().On
	}
	if want { // on needs a keyboard to flash: refused now, not left dark
		if _, err := lightReady(); err != nil {
			return outbox.Usagef("light: %v", err)
		}
	}
	if err := sound.LightUpdate(func(st *sound.LightSettings) error { st.On = want; return nil }); err != nil {
		return err
	}
	if !want {
		fmt.Fprintln(s.Out, "light: off")
	} else {
		fmt.Fprintln(s.Out, "light: on. The keyboard backlight flashes when something needs you ("+lightNeeds()+"). See them with `aivoicebus light test`; quiet hours and a Focus keep it dark (`aivoicebus quiet`, `aivoicebus sound focus`)")
	}
	if env := strings.TrimSpace(os.Getenv("AIVOICEBUS_LIGHT")); env != "" && sound.LightEnabled() != want {
		fmt.Fprintf(s.Out, "note: AIVOICEBUS_LIGHT=%s in this environment overrides the saved setting\n", env)
	}
	return nil
}

// lightNeeds names the events that flash by default.
func lightNeeds() string {
	var names []string
	for _, e := range sound.Events {
		if sound.LightDefault(e) != "" {
			names = append(names, string(e))
		}
	}
	return strings.Join(names, ", ")
}

func lightTest(rest []string, s Streams) error {
	if len(rest) > 2 {
		return outbox.Usagef("%s", lightUsage)
	}
	var event sound.Event
	var pattern sound.LightPattern
	var from string // the machine a test message "comes from": its letter is flashed after the pattern
	if len(rest) == 2 {
		if _, ok := sound.ParseEvent(rest[0]); !ok {
			return outbox.Usagef("light test: %q is not an event (%s): only an event can come from a machine", rest[0], soundEventNames)
		}
		if from = sound.MachineName(rest[1]); from == "" {
			return outbox.Usagef("%s", lightUsage)
		}
		if sound.LightLoad().Letter(from) == "" {
			return outbox.Usagef("light test: %q has no letter in its name (`aivoicebus light signature set %s LETTER`)", rest[1], from)
		}
	}
	if len(rest) >= 1 { // what is asked for is checked before anything is built
		if e, ok := sound.ParseEvent(rest[0]); ok {
			if why := sound.LightRefusal(e); why != "" {
				return outbox.Usagef("light test: %s", why)
			}
			event = e
		} else {
			p, err := sound.ResolveLight(rest[0], sound.Sent)
			if err != nil || strings.EqualFold(rest[0], sound.Off) || strings.EqualFold(rest[0], sound.Default) {
				return outbox.Usagef("light test: %q is not an event (%s) or a pattern (`aivoicebus light list`)", rest[0], soundEventNames)
			}
			pattern = p
		}
	}
	// what was asked for is valid; whether this machine can flash is asked last, so that a refusal that holds on every
	// platform (`local` has no faint) is the one a person reads, not "macOS only"
	if err := sound.LightSupported(); err != nil {
		return outbox.Usagef("light test: %v", err)
	}
	_, _, _ = sound.LightSetup() // a test is the first thing a person tries: build what it needs, best effort (the flash says what is missing)
	switch {
	case event != "":
		if err := lightFlashEvents(s, []sound.Event{event}, from); err != nil {
			return err
		}
		lightTestDone(s)
		return nil
	case pattern.Name != "":
		fmt.Fprintf(s.Out, "%-8s %s\n", pattern.Name, pattern.Desc)
		if err := sound.LightTestPattern(pattern); err != nil {
			return fmt.Errorf("light test: %v", err)
		}
		lightTestDone(s)
		return nil
	}
	var flashing []sound.Event // every event that has a pattern
	for _, e := range sound.Events {
		if name, _, _ := sound.DescribeLight(sound.LightLoad(), e); name != sound.Off {
			flashing = append(flashing, e)
		}
	}
	if len(flashing) == 0 {
		fmt.Fprintln(s.Out, "every event is off: `aivoicebus light set EVENT PATTERN` gives one a pattern, `aivoicebus light list` shows them")
		return nil
	}
	if err := lightFlashEvents(s, flashing, ""); err != nil {
		return err
	}
	lightTestDone(s)
	return nil
}

func lightFlashEvents(s Streams, events []sound.Event, from string) error {
	for i, e := range events {
		name, desc, err := sound.DescribeLight(sound.LightLoad(), e)
		if err != nil {
			return outbox.Usagef("light test: %s: %v", e, err)
		}
		if name == sound.Off {
			fmt.Fprintf(s.Out, "%-9s off\n", e)
			continue
		}
		if from != "" && sound.LightLoad().Signs() {
			fmt.Fprintf(s.Out, "%-9s %s (%s), then the letter of %s: %s\n", e, name, desc, from, letterShown(sound.LightLoad(), from))
		} else {
			fmt.Fprintf(s.Out, "%-9s %s (%s)\n", e, name, desc)
			if from != "" {
				fmt.Fprintf(s.Out, "%-9s signatures are off, so no letter follows (`aivoicebus light signature on`)\n", "")
			}
		}
		if err := sound.LightTestFrom(e, from); err != nil {
			return fmt.Errorf("light test: %s: %v", e, err)
		}
		if i < len(events)-1 {
			time.Sleep(900 * time.Millisecond) // long enough to tell one from the next
		}
	}
	return nil
}

// lightTestDone is what a test that flashed says at the end: how the flash went when that is not the plain case, and
// whether a Focus keeps the real ones dark.
func lightTestDone(s Streams) {
	if o, ok := sound.LightLastFlash(); ok && time.Since(o.At) < time.Minute && o.Result == sound.LightShownAuto {
		fmt.Fprintf(s.Out, "note: %s; the real flashes do the same, and always put auto-brightness back\n", o.Describe())
	}
	lightFocusNote(s)
}

// lightFocusNote says, after a test, that the real flashes are dark right now because a Focus is on: a test flashes
// through it, which would otherwise make the person think the real ones will.
func lightFocusNote(s Streams) {
	if sound.Load().IgnoreFocus {
		return
	}
	if modes, _ := sound.ActiveFocus(); len(modes) > 0 {
		verb := "is"
		if len(modes) > 1 {
			verb = "are"
		}
		fmt.Fprintf(s.Out, "note: %s %s on, so the real flashes are dark until it ends (`aivoicebus sound focus ignore` flashes through it)\n", strings.Join(modes, ", "), verb)
	}
}

func lightSet(rest []string, s Streams) error {
	if len(rest) != 2 {
		return outbox.Usagef("%s", lightUsage)
	}
	e, ok := sound.ParseEvent(rest[0])
	if !ok {
		return outbox.Usagef("light set: %q is not an event (%s)", rest[0], soundEventNames)
	}
	name := strings.ToLower(rest[1])
	if why := sound.LightRefusal(e); why != "" && name != sound.Off && name != sound.Default {
		return outbox.Usagef("light set: %s", why)
	}
	if _, err := sound.ResolveLight(name, e); err != nil && name != sound.Off && name != sound.Default { // a name that is not there is refused now, not left dark later
		return outbox.Usagef("light set: %v", err)
	}
	err := sound.LightUpdate(func(st *sound.LightSettings) error {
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
	shown, _, _ := sound.DescribeLight(sound.LightLoad(), e)
	fmt.Fprintf(s.Out, "%s: %s\n", e, shown)
	return nil
}

// lightFocusLine is the one line that says what the Mac's Focus does to the flashes now.
func lightFocusLine(ignore bool) string {
	modes, err := sound.ActiveFocus()
	are := func() string {
		if len(modes) > 1 {
			return strings.Join(modes, ", ") + " are on"
		}
		return strings.Join(modes, ", ") + " is on"
	}
	switch {
	case ignore:
		line := "focus: ignored, flashes do not wait for a Focus (`aivoicebus sound focus follow` makes them)"
		if len(modes) > 0 {
			line += "; " + are() + " now"
		}
		return line
	case err != nil:
		return "!! focus: " + err.Error()
	case len(modes) > 0:
		return "focus: " + are() + ": flashes are dark until it ends"
	}
	return "focus: none is on; flashes wait for one to end (Sleep, Personal, Do Not Disturb...)"
}

func lightStatus(s Streams, asJSON bool) error {
	st := sound.LightLoad()
	on := sound.LightEnabled()
	type row struct {
		Event   string `json:"event"`
		Pattern string `json:"pattern"`          // what it flashes: a name, or off
		Chosen  bool   `json:"chosen,omitempty"` // the person picked it; false for the release's own
		Desc    string `json:"desc,omitempty"`
		Error   string `json:"error,omitempty"`
		Never   bool   `json:"never,omitempty"` // an event that cannot flash (sound.LightRefusal), whatever is saved
	}
	type flash struct {
		At        string  `json:"at"`
		Result    string  `json:"result"` // shown, shown-auto-off, ignored or unchecked
		Level     float64 `json:"level"`  // what the keyboard held when it began
		Auto      int     `json:"auto"`   // auto-brightness then: 1 on, 0 off, -1 not said
		Saturated int     `json:"saturated"`
		Problem   bool    `json:"problem,omitempty"` // it did not show
		Says      string  `json:"says"`
	}
	var rows []row
	for _, e := range sound.Events {
		name, desc, err := sound.DescribeLight(st, e)
		r := row{Event: string(e), Pattern: name, Chosen: st.Name(e) != sound.Default, Desc: desc}
		if err != nil {
			r.Error = err.Error()
		}
		if why := sound.LightRefusal(e); why != "" {
			r.Pattern, r.Chosen, r.Desc, r.Never = sound.Off, false, "never flashes: "+why, true
		}
		rows = append(rows, r)
	}
	keyboard, probeErr := lightProbe() // no flash: only which keyboard the helper finds
	held := ""
	if probeErr == nil {
		held = sound.LightHeld(keyboard)
	}
	last, haveLast := sound.LightLastFlash()
	focus, focusErr := sound.ActiveFocus()
	quiet := config.LoadQuiet().Active(time.Now())
	ignore := sound.Load().IgnoreFocus
	env := strings.TrimSpace(os.Getenv("AIVOICEBUS_LIGHT"))
	if asJSON {
		v := struct {
			On           bool     `json:"on"`
			Saved        bool     `json:"saved"` // the saved setting; on may differ when AIVOICEBUS_LIGHT says so
			Keyboard     string   `json:"keyboard,omitempty"`
			Problem      string   `json:"problem,omitempty"` // why there is nothing to flash here
			Quiet        bool     `json:"quiet_now"`
			FollowFocus  bool     `json:"follow_focus"`
			Focus        []string `json:"focus"`
			FocusProblem string   `json:"focus_problem,omitempty"`
			Signature    bool     `json:"signature"`            // a flash from another machine ends with its letter in Morse
			Letter       string   `json:"letter,omitempty"`     // this machine's own letter
			Held         string   `json:"held,omitempty"`       // what to expect while auto-brightness holds the keyboard at 0
			LastFlash    *flash   `json:"last_flash,omitempty"` // how the last flash on this Mac went, as the helper wrote it down
			Events       []row    `json:"events"`
		}{On: on, Saved: st.On, Keyboard: keyboard, Quiet: quiet, FollowFocus: !ignore, Focus: focus, Signature: st.Signs(), Letter: st.Letter(thisMachine()), Events: rows}
		v.Held = held
		if haveLast {
			v.LastFlash = &flash{At: last.At.Format(time.RFC3339), Result: last.Result, Level: last.Level, Auto: last.Auto, Saturated: last.Saturated, Problem: last.Problem(), Says: last.Describe()}
		}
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
	fmt.Fprintf(s.Out, "light: %s", state)
	if env != "" && on != st.On {
		fmt.Fprintf(s.Out, " (AIVOICEBUS_LIGHT=%s overrides the saved setting, which is %t)", env, st.On)
	}
	fmt.Fprintln(s.Out)
	width := 0
	for _, r := range rows {
		width = max(width, len(r.Pattern))
	}
	for _, r := range rows {
		pattern := r.Pattern
		if !r.Chosen && !r.Never {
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
	if probeErr != nil {
		fmt.Fprintf(s.Out, "!! keyboard: %v\n", probeErr)
	} else {
		fmt.Fprintf(s.Out, "keyboard: %s\n", keyboard)
	}
	if held != "" {
		fmt.Fprintf(s.Out, "note: %s\n", held)
	}
	if haveLast {
		at := last.At.Local().Format("15:04:05")
		if time.Since(last.At) > 20*time.Hour {
			at = last.At.Local().Format("Jan 2 15:04")
		}
		mark := ""
		if last.Problem() {
			mark = "!! "
		}
		fmt.Fprintf(s.Out, "%slast flash: %s %s\n", mark, at, last.Describe())
	}
	if quiet {
		fmt.Fprintln(s.Out, "quiet hours are active now: only an urgent message arriving makes a flash")
	}
	fmt.Fprintln(s.Out, lightFocusLine(ignore))
	fmt.Fprintln(s.Out, lightSignatureLine(st))
	if !on {
		fmt.Fprintln(s.Out, "turn it on with `aivoicebus light on`; `aivoicebus light test` flashes each one first")
	}
	return nil
}

// lightStatusLine is the one line `aivoicebus sound` shows for the light: whether it is on, and where to look.
func lightStatusLine() string {
	if sound.LightEnabled() {
		return "light: on, the keyboard backlight flashes for what needs you (`aivoicebus light`)"
	}
	return "light: off (`aivoicebus light on` flashes the keyboard backlight when something needs you)"
}
