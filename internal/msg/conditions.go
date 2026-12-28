package msg

import (
	"regexp"
	"strings"
)

// The vocabulary of tool: and hook: conditions (wants.go). A condition comes from a peer, so it is data:
// it may only name an entry here (or, for a tool, one the person of the reading machine added to their
// own list), and the reading machine decides what, if anything, is run for that name.

// HookNames are the aivoicebus hooks a hook: condition may ask about: the session-start hook of Claude
// Code, Codex or Gemini CLI, and Claude Code's question hook (docs/passkey-answers.md).
var HookNames = []string{"claude", "codex", "gemini", "claude-question"}

// ToolCommands are the tools a tool: condition may ask about on any machine, each with the arguments that
// make it print its version. Every one is a command that only prints. A machine's person adds names in
// ~/.config/aivoicebus/tools (run as `NAME --version`); nothing a peer writes adds to either list.
var ToolCommands = map[string][]string{
	"claude": {"--version"}, "codex": {"--version"}, "docker": {"--version"}, "fleet-ctx": {"--version"},
	"gemini": {"--version"}, "gh": {"--version"}, "git": {"--version"}, "go": {"version"}, "jq": {"--version"},
	"node": {"--version"}, "npm": {"--version"}, "python3": {"--version"}, "rg": {"--version"}, "uv": {"--version"},
}

// ToolAiVoiceBus and ToolFleetGuard are tools whose version is known without running anything: this
// program's own release, and the VERSION file fleet-guard writes (as the has fact reads it).
const (
	ToolAiVoiceBus = "aivoicebus"
	ToolFleetGuard = FactFleetGuard
)

// CheckableTool reports whether name is checkable on every machine.
func CheckableTool(name string) bool {
	_, ok := ToolCommands[name]
	return ok || name == ToolAiVoiceBus || name == ToolFleetGuard
}

var (
	toolNameRe    = regexp.MustCompile(`^[a-z0-9][a-z0-9._+-]{0,39}$`)
	toolVersionRe = regexp.MustCompile(`^[0-9]{1,8}(\.[0-9]{1,8}){0,3}$`)
)

// ValidToolName reports whether name can be a tool's: one word, no path.
func ValidToolName(name string) bool { return toolNameRe.MatchString(name) }

// toolArg splits NAME>=VERSION; a leading v of the version is dropped.
func toolArg(arg string) (name, v string, ok bool) {
	name, v, ok = strings.Cut(arg, ">=")
	v = strings.TrimPrefix(v, "v")
	if !ok || !ValidToolName(name) || !toolVersionRe.MatchString(v) {
		return "", "", false
	}
	return name, v, true
}

// ToolArg is the name and the least version of a tool condition.
func (c Cond) ToolArg() (name, v string) {
	name, v, _ = strings.Cut(c.Arg, ">=")
	return name, v
}
