package agentcfg

import (
	"encoding/json"
	"os"
	"strings"
)

// HookInstalled reports whether the hook named (msg.HookNames) is configured for the user of home. It
// only reads the tool's own file, and says that an aivoicebus entry is there, of any release: whether it
// is current is doctor's question, and whether Codex trusts it is Codex's. An unknown name or a file
// that cannot be read is no.
func HookInstalled(home, name string) bool {
	p := Paths{home}
	var path, event string
	ours := isSessionHook
	switch name {
	case "claude":
		path, event = p.Settings(), "SessionStart"
	case "codex":
		path, event = p.join(".codex", "hooks.json"), "SessionStart"
	case "gemini":
		path, event = p.join(".gemini", "settings.json"), "SessionStart"
	case "claude-question":
		path, event = p.Settings(), "PreToolUse"
		ours = func(h any) bool { return isAiVoiceBus(h) && strings.Contains(commandOf(h), " question-hook") }
	default:
		return false
	}
	raw, err := os.ReadFile(path)
	if err != nil || home == "" {
		return false
	}
	var doc struct {
		Hooks map[string]any `json:"hooks"`
	}
	if json.Unmarshal(raw, &doc) != nil {
		return false
	}
	entries, _ := doc.Hooks[event].([]any)
	for _, e := range entries {
		for _, h := range hooksOf(e) {
			if ours(h) {
				return true
			}
		}
	}
	return false
}
