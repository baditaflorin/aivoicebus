package agentcfg

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	"github.com/baditaflorin/aivoicebus/internal/config"
)

// The hooks of `aivoicebus deliver shadow|on`: one after every tool call and one at the end of a turn, so a
// message can reach a session while it works (internal/hook, deliver.go). `setup` never adds them; it only
// brings the ones that are there up to date.
//
// The one after a tool call runs hundreds of times an hour, and on a loaded laptop starting this program costs
// more than its whole budget. So the command is a few tests by the shell the tool starts anyway, all of them
// built in, and the program runs only when there is something for it: a message to show, a session not known
// yet, or no watcher. The first test is the setting's file, so turning it off silences sessions that still
// hold the hook. Whatever happens it prints nothing of its own and exits 0.
//
// Claude Code: PostToolUse and Stop in ~/.claude/settings.json; the session is named by CLAUDE_CODE_SESSION_ID.
// Codex: the same two events in ~/.codex/hooks.json, which run once the person trusts them; the session is
// only named on stdin, so the files of the whole tool are looked at first.

// DeliverHookTools lists the tools that take the hooks.
var DeliverHookTools = []string{"claude", "codex"}

// DeliverHookTimeout is the backstop, in seconds: a run waits for nothing but the disk.
const DeliverHookTimeout = 5

const (
	deliverToolEvent = " --event tool"
	deliverTurnEvent = " --event turn"
)

// DeliverHookCommand is what tool runs after a tool call, or at the end of a turn.
func DeliverHookCommand(tool string, turnEnd bool) string {
	session := tool
	if tool == "claude" {
		session = "${CLAUDE_CODE_SESSION_ID:-claude}"
	}
	c := `exec 2>/dev/null; d="$HOME/.config/aivoicebus"; [ -e "$d/deliver" ] && [ -z "$AIVOICEBUS_OFF" ] && [ ! -e .aivoicebus-off ] || exit 0; s="$d/deliver.d/` + session + `"; `
	event := deliverTurnEvent
	if turnEnd {
		c += `[ -e "$s.turn" ] || exit 0; `
	} else {
		event = deliverToolEvent
		c += `[ -e "$s.json" ] && [ ! -e "$s.now" ] && read -r p <"$d/deliver.d/pid" && kill -0 "$p" && exit 0; `
	}
	return c + `"$HOME/.local/bin/aivoicebus" hook --tool ` + tool + event + `; exit 0`
}

func isDeliverHook(h any) bool {
	c := commandOf(h)
	return isAiVoiceBus(h) && (strings.Contains(c, deliverToolEvent) || strings.Contains(c, deliverTurnEvent))
}

type deliverTarget struct{ tool, dir, file, trustNote string }

var deliverTargets = []deliverTarget{
	{tool: "claude", dir: ".claude", file: "settings.json"},
	{tool: "codex", dir: ".codex", file: "hooks.json", trustNote: "Codex runs a new hook only after you trust it: run `aivoicebus trust-codex` once"},
}

func (t deliverTarget) specs() []hookSpec {
	return []hookSpec{
		{event: "PostToolUse", command: DeliverHookCommand(t.tool, false), timeout: DeliverHookTimeout, kind: isDeliverHook},
		{event: "Stop", command: DeliverHookCommand(t.tool, true), timeout: DeliverHookTimeout, kind: isDeliverHook},
	}
}

func (t deliverTarget) what() string { return t.tool + " delivery hooks" }

// InstallDeliverHooks puts the two hooks into each wanted tool that is installed, beside whatever else its
// file holds; the file is copied first, and left alone when it is not valid JSON.
func InstallDeliverHooks(o SoundHookOptions) ([]Step, error) {
	in, err := o.installer()
	if err != nil {
		return nil, err
	}
	for _, t := range deliverTargets {
		if !in.wants(t.tool) {
			continue
		}
		if _, err := os.Stat(in.p.join(t.dir)); err != nil {
			in.add(t.what(), Skipped, "no ~/"+t.dir+" (tool not installed)")
			continue
		}
		in.ensureDeliver(t)
	}
	return in.steps, stepsError(in.steps, "installing the delivery hooks finished with failures")
}

func (in *installer) ensureDeliver(t deliverTarget) {
	path := in.p.join(t.dir, t.file)
	doc, ok := in.jsonDoc(path, t.what())
	if !ok {
		return
	}
	changed, err := ensureHooks(doc, t.specs())
	switch {
	case err != nil:
		in.add(t.what(), Failed, filepath.Base(path)+" left alone: "+err.Error())
	case !changed:
		in.add(t.what(), OK, path)
	case in.saveDoc(path, t.what(), doc):
		if t.trustNote != "" {
			path += " (" + t.trustNote + ")"
		}
		in.add(t.what(), Changed, path)
	}
}

// RemoveDeliverHooks takes exactly those hooks out of each wanted tool's file.
func RemoveDeliverHooks(o SoundHookOptions) ([]Step, error) {
	in, err := o.installer()
	if err != nil {
		return nil, err
	}
	for _, t := range deliverTargets {
		path := in.p.join(t.dir, t.file)
		if _, err := os.Stat(path); err != nil || !in.wants(t.tool) {
			continue
		}
		doc, ok := in.jsonDoc(path, t.what())
		if !ok {
			continue
		}
		if changed, _ := removeHooksWhere(doc, isDeliverHook); !changed {
			in.add(t.what(), OK, "none in "+path)
		} else if in.saveDoc(path, t.what(), doc) {
			in.add(t.what(), Changed, path)
		}
	}
	return in.steps, stepsError(in.steps, "removing the delivery hooks finished with failures")
}

// DeliverHooksStatus says, by tool, whether its file holds the hooks: "current", "stale" or "missing".
func DeliverHooksStatus(home string) map[string]string {
	out := map[string]string{}
	p := Paths{home}
	for _, t := range deliverTargets {
		var doc map[string]any
		raw, err := os.ReadFile(p.join(t.dir, t.file))
		if err != nil || json.Unmarshal(raw, &doc) != nil {
			out[t.tool] = "missing"
			continue
		}
		out[t.tool] = specsStatus(doc, t.specs())
	}
	return out
}

// deliverHooks is setup's part: hooks of an older release are replaced, none are added.
func (in *installer) deliverHooks() {
	if config.LoadDeliverFrom(in.p.ConfigDir()).Mode == config.DeliverOff {
		return
	}
	for _, t := range deliverTargets {
		if in.wants(t.tool) && DeliverHooksStatus(in.p.Home)[t.tool] == "stale" {
			in.ensureDeliver(t)
		}
	}
}
