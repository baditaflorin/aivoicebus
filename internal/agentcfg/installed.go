package agentcfg

import (
	"encoding/json"
	"os"
	"slices"
	"strings"
)

// HookInstalled reports whether the hook named (msg.HookNames) is configured for the user of home. It
// only reads the tool's own file, and says that an aivoicebus entry is there, of any release: whether it
// is current is doctor's question, and whether Codex trusts it is Codex's. An unknown name or a file
// that cannot be read is no. The question hook is three entries (docs/passkey-answers.md), and with one
// missing questions are lost, so claude-question needs all three.
func HookInstalled(home, name string) bool {
	p := Paths{home}
	var path string
	events := []string{"SessionStart"}
	asks := func(h any) bool { return strings.Contains(commandOf(h), " question-hook") }
	// The question hook also sits under SessionStart, and is no session hook.
	ours := func(h any) bool { return isSessionHook(h) && !asks(h) }
	switch name {
	case "claude":
		path = p.Settings()
	case "codex":
		path = p.join(".codex", "hooks.json")
	case "gemini":
		path = p.join(".gemini", "settings.json")
	case "claude-question":
		path, events = p.Settings(), []string{"PreToolUse", "Stop", "SessionStart"}
		ours = func(h any) bool { return isAiVoiceBus(h) && asks(h) }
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
	for _, event := range events {
		entries, _ := doc.Hooks[event].([]any)
		if !slices.ContainsFunc(entries, func(e any) bool { return slices.ContainsFunc(hooksOf(e), ours) }) {
			return false
		}
	}
	return true
}
