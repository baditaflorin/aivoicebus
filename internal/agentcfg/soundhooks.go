package agentcfg

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
)

// The hooks of `aivoicebus sound hooks install`: an agent tool calls the person (a tap on the trackpad)
// when it waits for a permission, a choice or an answer, and when a long turn ends. They are opt-in and
// `setup` never writes them. Each runs `aivoicebus sound hook --tool T --event MOMENT` (internal/sound/agent.go
// decides what is worth a tap; the command prints nothing the agent could read), and each is told apart from
// the session hooks by that " sound hook " in its command (soundHookMarker), so setup and uninstall can
// each take exactly their own.
//
// What each tool has to offer (their official docs and installed builds, 2026-12):
//
//	Claude Code  ~/.claude/settings.json: Notification (a permission, a choice, an idle reminder), Stop (the
//	             turn ended; a subagent's end is SubagentStop, which is not hooked), UserPromptSubmit
//	Codex        ~/.codex/hooks.json: PermissionRequest (about to ask for an approval), Stop, UserPromptSubmit;
//	             each runs only after the person trusts it. Its `notify` setting would also see a turn end,
//	             but it is one program for everything and is taken (Computer Use sets it).
//	Gemini CLI   ~/.gemini/settings.json: Notification (a tool permission), AfterAgent (the turn ended),
//	             BeforeAgent (the prompt)
//	Grok Build   nothing: it has no hook for either moment, so it gets none.

// SoundHookTools lists the tools that take the hooks, in the order they are shown.
var SoundHookTools = []string{"claude", "codex", "gemini"}

// SoundHookTimeout is the hook's backstop, in seconds (Gemini CLI: ×1000): the run itself takes milliseconds.
const SoundHookTimeout = 3

func soundHookCommand(tool, moment string) string {
	return `[ -x "$HOME/.local/bin/aivoicebus" ] && "$HOME/.local/bin/aivoicebus"` + soundHookMarker + `--tool ` + tool + ` --event ` + moment + ` || true`
}

func soundSpec(tool, event, moment string, mult int, name string) hookSpec {
	return hookSpec{event: event, command: soundHookCommand(tool, moment), timeout: SoundHookTimeout * mult, name: name, sound: true}
}

// soundTarget is one tool's hook file and the entries `sound hooks install` keeps in it.
type soundTarget struct {
	tool, dir, file string
	specs           []hookSpec
	trustNote       string
}

var soundTargets = []soundTarget{
	{tool: "claude", dir: ".claude", file: "settings.json", specs: []hookSpec{
		soundSpec("claude", "Notification", "needs", 1, ""),
		soundSpec("claude", "Stop", "done", 1, ""),
		soundSpec("claude", "UserPromptSubmit", "prompt", 1, ""),
	}},
	{tool: "codex", dir: ".codex", file: "hooks.json", specs: []hookSpec{
		soundSpec("codex", "PermissionRequest", "needs", 1, ""),
		soundSpec("codex", "Stop", "done", 1, ""),
		soundSpec("codex", "UserPromptSubmit", "prompt", 1, ""),
	}, trustNote: "Codex runs a new hook only after you trust it: run `aivoicebus trust-codex` once"},
	{tool: "gemini", dir: ".gemini", file: "settings.json", specs: []hookSpec{
		soundSpec("gemini", "Notification", "needs", 1000, "aivoicebus-sound-needs"),
		soundSpec("gemini", "AfterAgent", "done", 1000, "aivoicebus-sound-done"),
		soundSpec("gemini", "BeforeAgent", "prompt", 1000, "aivoicebus-sound-prompt"),
	}},
}

// SoundHookOptions say where and for which tools to install, remove or look.
type SoundHookOptions struct {
	Home   string   // default: the user's home
	Tools  []string // nil means every tool in SoundHookTools
	DryRun bool
}

func (o SoundHookOptions) installer() (*installer, error) {
	if o.Home == "" {
		h, err := os.UserHomeDir()
		if err != nil {
			return nil, err
		}
		o.Home = h
	}
	return &installer{o: Options{Home: o.Home, Tools: o.Tools, DryRun: o.DryRun}, p: Paths{o.Home}}, nil
}

func soundWhat(t soundTarget) string { return t.tool + " sound hooks" }

// InstallSoundHooks puts the hooks into each wanted tool that is installed (its directory under home exists):
// the file is read, the hooks added next to whatever else it holds, a copy made first, and nothing written
// when they are all there already. A file that is not valid JSON is left alone and reported.
func InstallSoundHooks(o SoundHookOptions) ([]Step, error) {
	in, err := o.installer()
	if err != nil {
		return nil, err
	}
	for _, t := range soundTargets {
		if !in.wants(t.tool) {
			continue
		}
		what := soundWhat(t)
		if _, err := os.Stat(in.p.join(t.dir)); err != nil {
			in.add(what, Skipped, "no ~/"+t.dir+" (tool not installed)")
			continue
		}
		path := in.p.join(t.dir, t.file)
		doc, ok := in.jsonDoc(path, what)
		if !ok {
			continue
		}
		changed, err := ensureHooks(doc, t.specs)
		if err != nil {
			in.add(what, Failed, filepath.Base(path)+" left alone: "+err.Error())
			continue
		}
		if !changed {
			in.add(what, OK, path)
			continue
		}
		if in.saveDoc(path, what, doc) {
			detail := path
			if t.trustNote != "" {
				detail += " (" + t.trustNote + ")"
			}
			in.add(what, Changed, detail)
		}
	}
	return in.steps, stepsError(in.steps, "installing the sound hooks finished with failures")
}

// RemoveSoundHooks takes exactly the hooks InstallSoundHooks wrote out of each wanted tool's file, and nothing
// else: every other hook of the person's, and the session hooks of `setup`, stay.
func RemoveSoundHooks(o SoundHookOptions) ([]Step, error) {
	in, err := o.installer()
	if err != nil {
		return nil, err
	}
	for _, t := range soundTargets {
		if !in.wants(t.tool) {
			continue
		}
		what := soundWhat(t)
		path := in.p.join(t.dir, t.file)
		if _, err := os.Stat(path); err != nil {
			in.add(what, Skipped, "no "+path)
			continue
		}
		doc, ok := in.jsonDoc(path, what)
		if !ok {
			continue
		}
		changed, _ := removeHooksWhere(doc, isSoundHook)
		if !changed {
			in.add(what, OK, "none in "+path)
			continue
		}
		if in.saveDoc(path, what, doc) {
			in.add(what, Changed, path)
		}
	}
	return in.steps, stepsError(in.steps, "removing the sound hooks finished with failures")
}

// SoundHookState is what one tool's file says about the hooks.
type SoundHookState struct {
	Tool   string   `json:"tool"`
	Path   string   `json:"path"`
	State  string   `json:"state"`            // current, missing, stale, no-tool or unreadable
	Events []string `json:"events,omitempty"` // the tool's own names of the events hooked
	Detail string   `json:"detail,omitempty"` // what to do about it, when there is something
}

// SoundHooksStatus reports, for each wanted tool, whether its file holds exactly the hooks this binary would
// write ("current"), none ("missing"), or some other form of them ("stale": setup of an older release, a
// hand edit, a missing event: install makes them current). Nothing is written.
func SoundHooksStatus(o SoundHookOptions) []SoundHookState {
	in, err := o.installer()
	if err != nil {
		return nil
	}
	var out []SoundHookState
	for _, t := range soundTargets {
		if !in.wants(t.tool) {
			continue
		}
		st := SoundHookState{Tool: t.tool, Path: in.p.join(t.dir, t.file)}
		if _, err := os.Stat(in.p.join(t.dir)); err != nil {
			st.State = "no-tool"
			out = append(out, st)
			continue
		}
		doc := map[string]any{}
		if raw, err := os.ReadFile(st.Path); err == nil {
			if json.Unmarshal(raw, &doc) != nil || doc == nil {
				st.State, st.Detail = "unreadable", filepath.Base(st.Path)+" is not valid JSON"
				out = append(out, st)
				continue
			}
		} else if !os.IsNotExist(err) {
			st.State, st.Detail = "unreadable", err.Error()
			out = append(out, st)
			continue
		}
		hooks, _ := doc["hooks"].(map[string]any)
		current, missing := 0, 0
		for _, sp := range t.specs {
			found, canonical := 0, 0
			entries, _ := hooks[sp.event].([]any)
			for _, e := range entries {
				for _, h := range hooksOf(e) {
					if sp.owns(h) {
						found++
						if sp.isCanonical(h) {
							canonical++
						}
					}
				}
			}
			switch {
			case found == 0:
				missing++
			case found == 1 && canonical == 1:
				current++
				st.Events = append(st.Events, sp.event)
			}
		}
		switch {
		case current == len(t.specs):
			st.State = "current"
		case missing == len(t.specs):
			st.State = "missing"
		default:
			st.State = "stale"
		}
		if st.State != "missing" && t.tool == "codex" {
			st.Detail = codexSoundTrust(in.p.Home)
		}
		out = append(out, st)
	}
	return out
}

// codexSoundTrust says whether Codex runs the sound hooks yet: it does not until the person trusts them.
func codexSoundTrust(home string) string {
	hs, err := CodexHooks(home)
	if err != nil {
		return err.Error()
	}
	var untrusted []string
	n := 0
	for _, h := range hs {
		if !h.Sound {
			continue
		}
		n++
		if !h.Trusted {
			untrusted = append(untrusted, h.Event)
		}
	}
	switch {
	case n == 0:
		return ""
	case len(untrusted) > 0:
		return "Codex does not run " + strings.Join(untrusted, ", ") + " until you trust them: run `aivoicebus trust-codex` once"
	}
	return "Codex trusts them"
}

func stepsError(steps []Step, msg string) error {
	for _, s := range steps {
		if s.Status == Failed {
			return errors.New(msg)
		}
	}
	return nil
}
