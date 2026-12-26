package cli

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/baditaflorin/aivoicebus/internal/agentcfg"
	"github.com/baditaflorin/aivoicebus/internal/hook"
	"github.com/baditaflorin/aivoicebus/internal/outbox"
	"github.com/baditaflorin/aivoicebus/internal/sound"
)

// Agents calling the person (internal/sound/agent.go): `tap` is the one tap, for a script or a hook of the
// person's own; `sound hooks` writes the hooks that make an agent tool call the person by itself; `sound hook`
// is what those hooks run.

const tapUsage = "usage: aivoicebus tap [--verbose] [--urgent] EVENT   (EVENT: sent, received, task, urgent, approval, done... see `aivoicebus sound list`)"

// tapCmd makes the tap of one event, through the same path as every tap (the setting, quiet hours, a Focus,
// the output, the debounce). It is built to sit in a hook or a script: it prints nothing, always exits 0 (a
// Mac with sounds off, no helper, no trackpad, a sandbox that cannot start it, an event this release does not
// know: none of that is the caller's failure), and returns as soon as the output is started, which then plays
// on by itself. --verbose says on stdout what came of it; --urgent lets it through quiet hours.
func tapCmd(args []string, s Streams) error {
	var verbose, urgent bool
	var event string
	for _, a := range args {
		switch a {
		case "-h", "-help", "--help":
			fmt.Fprintln(s.Out, tapUsage)
			return nil
		case "-v", "--verbose", "-verbose":
			verbose = true
		case "--urgent", "-urgent":
			urgent = true
		default:
			if event == "" && !strings.HasPrefix(a, "-") {
				event = a
			}
		}
	}
	e, ok := sound.ParseEvent(event)
	if !ok {
		if verbose {
			fmt.Fprintf(s.Out, "tap: %q is not an event (%s)\n", event, soundEventNames)
		}
		return nil
	}
	r := sound.Tap(e, sound.Options{Urgent: urgent})
	if verbose {
		fmt.Fprintf(s.Out, "tap %s: %s\n", e, r)
	}
	return nil
}

// soundHookCmd is what the hooks written by `sound hooks install` run: `sound hook --tool T --event MOMENT`, with
// the tool's JSON on stdin. A hook's output can become the agent's context and its failure can stop the agent's
// turn, so this prints nothing the agent could read and never fails. Codex and Gemini CLI read a hook's
// stdout as JSON only, so for them it prints an object with no fields, which says nothing; --verbose says what
// it decided, on stderr.
func soundHookCmd(args []string, s Streams) error {
	var tool, moment string
	var verbose bool
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--tool":
			if i+1 < len(args) {
				tool, i = strings.ToLower(args[i+1]), i+1
			}
		case "--event":
			if i+1 < len(args) {
				moment, i = args[i+1], i+1
			}
		case "-v", "--verbose":
			verbose = true
		}
	}
	if tool == "codex" || tool == "gemini" {
		defer fmt.Fprintln(s.Out, "{}")
	}
	defer func() { _ = recover() }() // a bug in here is never the agent's problem
	m, ok := sound.ParseMoment(moment)
	if !ok {
		return nil
	}
	if _, err := os.Stat(hook.OptOutFile); os.Getenv("AIVOICEBUS_OFF") != "" || err == nil { // a worker's run, or a project that opted out
		return nil
	}
	r := sound.AgentHook(tool, m, stdinOrNil(s.In))
	if verbose {
		fmt.Fprintf(s.Err, "sound hook %s %s: %s\n", tool, m, r)
	}
	return nil
}

// ---- sound hooks ----

const soundHooksUsage = "usage: aivoicebus sound hooks [status | install [--tools claude,codex,gemini] [--after 30s|every] [--dry-run] | uninstall [--tools ...] [--dry-run] | after DURATION|every|default]"

func soundHooks(rest []string, asJSON bool, s Streams) error {
	word := "status"
	if len(rest) > 0 && !strings.HasPrefix(rest[0], "-") {
		word, rest = strings.ToLower(rest[0]), rest[1:]
	}
	switch word {
	case "status":
		return soundHooksStatus(rest, asJSON, s)
	case "install", "uninstall":
		return soundHooksChange(word == "install", rest, asJSON, s)
	case "after":
		return soundHooksAfter(rest, s)
	}
	return outbox.Usagef("sound hooks: %q is not a command here\n%s", word, soundHooksUsage)
}

// soundHookTools reads --tools: "" is every tool that takes the hooks.
func soundHookTools(csv string) ([]string, error) {
	var out []string
	for _, t := range strings.Split(csv, ",") {
		if t = strings.ToLower(strings.TrimSpace(t)); t == "" {
			continue
		}
		known := false
		for _, k := range agentcfg.SoundHookTools {
			known = known || k == t
		}
		if !known {
			if t == "grok" {
				return nil, outbox.Usagef("sound hooks: Grok Build has no hook for a permission prompt or the end of a turn, so there is nothing to install for it (%s)", strings.Join(agentcfg.SoundHookTools, ", "))
			}
			return nil, outbox.Usagef("sound hooks: %q is not a tool with these hooks (%s)", t, strings.Join(agentcfg.SoundHookTools, ", "))
		}
		out = append(out, t)
	}
	return out, nil
}

func soundHooksChange(install bool, rest []string, asJSON bool, s Streams) error {
	fs := newFlagSet("sound hooks")
	tools := fs.String("tools", "", "tools to change: "+strings.Join(agentcfg.SoundHookTools, ",")+" (default: every one that is installed)")
	dry := fs.Bool("dry-run", false, "show what would change; write nothing")
	after := fs.String("after", "", "install: how long a turn must last before its end taps (30s by default), or every to tap every turn")
	asJSONFlag := fs.Bool("json", asJSON, "print the steps as JSON")
	if err := parseFlags(fs, rest, s); err != nil {
		return err
	}
	if fs.NArg() != 0 || (!install && *after != "") {
		return outbox.Usagef("%s", soundHooksUsage)
	}
	list, err := soundHookTools(*tools)
	if err != nil {
		return err
	}
	var turn *int
	if *after != "" {
		v, err := parseTurn(*after)
		if err != nil {
			return outbox.Usagef("sound hooks: %v", err)
		}
		turn = &v
	}
	o := agentcfg.SoundHookOptions{Tools: list, DryRun: *dry}
	var steps []agentcfg.Step
	if install {
		steps, err = agentcfg.InstallSoundHooks(o)
	} else {
		steps, err = agentcfg.RemoveSoundHooks(o)
	}
	if *asJSONFlag {
		if werr := writeSteps(s.Out, steps); werr != nil {
			return werr
		}
		return err
	}
	printSteps(s.Out, steps, *dry)
	if err != nil {
		return err
	}
	if turn != nil && !*dry {
		if err := sound.Update(func(st *sound.Settings) error { st.TurnSecs = *turn; return nil }); err != nil {
			return err
		}
	}
	if *dry {
		return nil
	}
	if install {
		soundHooksAdvice(s)
	} else if anyChanged(steps) {
		fmt.Fprintln(s.Out, "removed: only the hooks `sound hooks install` wrote; the session hooks of `setup` and every other hook stay")
	}
	return nil
}

// soundHooksAdvice is what the person needs to know right after installing: what the hooks do now, and what stops them.
func soundHooksAdvice(s Streams) {
	st := sound.Load()
	min, every := st.Turn()
	fmt.Fprintln(s.Out, "\nThe agent now taps `approval` when it waits for you (a permission, a choice) and `done` when a turn that lasted "+turnWords(min, every)+" ends.")
	fmt.Fprintln(s.Out, "Change the time with `aivoicebus sound hooks after 2m` (or `every`); remove the hooks with `aivoicebus sound hooks uninstall`.")
	if !sound.Active() {
		fmt.Fprintln(s.Out, "!! sounds are off, so the hooks do nothing yet: `aivoicebus sound on` (the keyboard light is off too: `aivoicebus light on`)")
	}
}

func turnWords(min time.Duration, every bool) string {
	if every {
		return "any time (every turn)"
	}
	return "at least " + min.String()
}

// parseTurn reads how long a turn must last: a duration (45s, 2m), plain seconds, every, or default.
func parseTurn(arg string) (int, error) {
	switch a := strings.ToLower(strings.TrimSpace(arg)); a {
	case "every", "always", "all":
		return sound.EveryTurn, nil
	case "default", "":
		return 0, nil
	default:
		d, err := time.ParseDuration(a)
		if err != nil {
			secs, serr := strconv.Atoi(a)
			if serr != nil {
				return 0, fmt.Errorf("%q is not a time: a number of seconds or a time such as 45s or 2m, or `every` or `default` (`aivoicebus sound hooks after 2m`)", arg)
			}
			d = time.Duration(secs) * time.Second
		}
		if d < time.Second || d > 24*time.Hour {
			return 0, fmt.Errorf("%q is out of range: from 1s to 24h, or `every` (`aivoicebus sound hooks after 2m`)", arg)
		}
		return int((d + time.Second - 1) / time.Second), nil
	}
}

func soundHooksAfter(rest []string, s Streams) error {
	if len(rest) > 1 {
		return outbox.Usagef("%s", soundHooksUsage)
	}
	if len(rest) == 1 {
		v, err := parseTurn(rest[0])
		if err != nil {
			return outbox.Usagef("sound hooks after: %v", err)
		}
		if err := sound.Update(func(st *sound.Settings) error { st.TurnSecs = v; return nil }); err != nil {
			return err
		}
	}
	fmt.Fprintln(s.Out, soundTurnLine(sound.Load()))
	return nil
}

func soundTurnLine(st sound.Settings) string {
	min, every := st.Turn()
	if every {
		return "turns: every turn's end taps `done`, however short (`aivoicebus sound hooks after default` goes back to 30s)"
	}
	line := "turns: the end of a turn taps `done` when it lasted at least " + min.String()
	if st.TurnSecs == 0 {
		line += " (the default; `aivoicebus sound hooks after 2m` changes it, `every` taps every turn)"
	}
	return line
}

func soundHooksStatus(rest []string, asJSON bool, s Streams) error {
	fs := newFlagSet("sound hooks status")
	asJSONFlag := fs.Bool("json", asJSON, "print the status as JSON")
	if err := parseFlags(fs, rest, s); err != nil {
		return err
	}
	states := agentcfg.SoundHooksStatus(agentcfg.SoundHookOptions{})
	st := sound.Load()
	min, every := st.Turn()
	if *asJSONFlag {
		return writeJSON(s.Out, struct {
			Tools     []agentcfg.SoundHookState `json:"tools"`
			Sounds    bool                      `json:"sounds"`
			Light     bool                      `json:"light"`      // the keyboard light is on: the hooks flash it as well
			TurnSecs  int                       `json:"turn_secs"`  // the end of a turn taps when it lasted this long
			EveryTurn bool                      `json:"every_turn"` // ... or whatever its length
		}{states, sound.Enabled(), sound.LightEnabled(), int(min / time.Second), every})
	}
	for _, h := range states {
		switch h.State {
		case "no-tool":
			fmt.Fprintf(s.Out, "%-7s not installed\n", h.Tool)
		case "current":
			fmt.Fprintf(s.Out, "%-7s on: %s in %s\n", h.Tool, strings.Join(h.Events, ", "), h.Path)
		case "missing":
			fmt.Fprintf(s.Out, "%-7s off (`aivoicebus sound hooks install`)\n", h.Tool)
		default:
			fmt.Fprintf(s.Out, "%-7s %s: `aivoicebus sound hooks install` makes it current (%s)\n", h.Tool, h.State, h.Path)
		}
		if h.Detail != "" {
			fmt.Fprintf(s.Out, "        %s\n", h.Detail)
		}
	}
	fmt.Fprintln(s.Out, "grok    no hook for these moments, so none")
	fmt.Fprintln(s.Out, soundTurnLine(st))
	if !sound.Active() {
		fmt.Fprintln(s.Out, "!! sounds are off, so the hooks do nothing: `aivoicebus sound on` (the keyboard light is off too: `aivoicebus light on`)")
	}
	return nil
}
