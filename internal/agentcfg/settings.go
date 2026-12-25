package agentcfg

import (
	"errors"
	"strings"
)

func commandOf(h any) string {
	m, _ := h.(map[string]any)
	s, _ := m["command"].(string)
	return s
}

func hooksOf(entry any) []any {
	m, _ := entry.(map[string]any)
	hs, _ := m["hooks"].([]any)
	return hs
}

// hookSpec is one Claude Code hook event aivoicebus installs an entry for.
type hookSpec struct {
	event       string
	matcher     string // the entry's matcher; "" for an entry without one
	command     string
	timeout     int              // in the unit the tool reads (seconds for Claude and Codex, milliseconds for Gemini)
	asyncRewake bool             // the hook runs on after its event and may wake the session (Claude Code)
	name        string           // a handler name, for tools that show one (Gemini CLI); "" for none
	sound       bool             // an entry of `aivoicebus sound hooks install` (soundhooks.go), not of the session hooks
	kind        func(h any) bool // when set, says which hooks are of this spec's kind (deliverhooks.go, questionhooks.go)
}

// hookSpecs: a session start reads and shows the inbox; a prompt submit is a silent,
// very short check that speaks only if something urgent arrived while the agent worked.
var hookSpecs = []hookSpec{
	{event: "SessionStart", command: HookCommand, timeout: HookTimeout},
	{event: "UserPromptSubmit", command: PromptHookCommand, timeout: PromptHookTimeout},
}

func (sp hookSpec) isCanonical(h any) bool {
	m, _ := h.(map[string]any)
	async, _ := m["asyncRewake"].(bool)
	return m["type"] == "command" && commandOf(h) == sp.command && secondsOf(m["timeout"]) == sp.timeout && async == sp.asyncRewake
}

// count says how many hooks in an event's entries are of this spec's kind, and how many of those are exactly
// the one it writes, under its matcher.
func (sp hookSpec) count(entries []any) (found, canonical int) {
	for _, e := range entries {
		em, _ := e.(map[string]any)
		matched := sp.matcher == "" || em["matcher"] == sp.matcher
		for _, h := range hooksOf(e) {
			if sp.owns(h) {
				found++
				if matched && sp.isCanonical(h) {
					canonical++
				}
			}
		}
	}
	return found, canonical
}

// secondsOf reads a timeout as JSON decoding gives it (float64) or as this package
// writes it (int), so a document is judged the same before and after a round trip.
func secondsOf(v any) int {
	switch n := v.(type) {
	case float64:
		return int(n)
	case int:
		return n
	}
	return 0
}

func isAiVoiceBus(h any) bool { return strings.Contains(commandOf(h), "aivoicebus") }

// soundHookMarker is in the command of every hook `aivoicebus sound hooks install` writes, and in none of the
// session hooks'. It is what tells the two apart, because both run the same binary and sit under the same
// events (UserPromptSubmit holds one of each): setup keeps exactly one session hook per event and must not
// take the person's opt-in taps for a stale copy of it, and `sound hooks uninstall` must not take the session
// hooks. `aivoicebus uninstall` removes both, as it removes everything of ours.
const soundHookMarker = " sound hook "

func isSoundHook(h any) bool {
	return isAiVoiceBus(h) && strings.Contains(commandOf(h), soundHookMarker)
}

func isSessionHook(h any) bool {
	return isAiVoiceBus(h) && !isSoundHook(h) && !isDeliverHook(h) && !isQuestionHook(h)
}

// owns reports whether h is a hook of the kind this spec installs.
func (sp hookSpec) owns(h any) bool {
	if sp.kind != nil {
		return sp.kind(h)
	}
	if sp.sound {
		return isSoundHook(h)
	}
	return isSessionHook(h)
}

// ensureHook makes doc contain exactly one aivoicebus entry, the canonical one, for
// each event in hookSpecs, and leaves every other hook and setting alone. Old
// forms (the original installer's, a wrapper script) are replaced, not
// duplicated. It reports whether doc changed.
func ensureHook(doc map[string]any) (bool, error) { return ensureHooks(doc, hookSpecs) }

// ensureHooks is ensureHook for any tool's hook file and entries.
func ensureHooks(doc map[string]any, specs []hookSpec) (bool, error) {
	var hooks map[string]any
	switch v := doc["hooks"].(type) {
	case nil:
		hooks = map[string]any{}
	case map[string]any:
		hooks = v
	default:
		return false, errors.New(`"hooks" is not an object`)
	}
	changed := false
	for _, sp := range specs {
		c, err := sp.ensure(hooks)
		if err != nil {
			return false, err
		}
		changed = changed || c
	}
	if changed {
		doc["hooks"] = hooks
	}
	return changed, nil
}

func (sp hookSpec) ensure(hooks map[string]any) (bool, error) {
	var entries []any
	switch v := hooks[sp.event].(type) {
	case nil:
	case []any:
		entries = v
	default:
		return false, errors.New(`"hooks.` + sp.event + `" is not a list`)
	}

	if found, canonical := sp.count(entries); found == 1 && canonical == 1 {
		return false, nil
	}

	var kept []any
	for _, e := range entries {
		em, ok := e.(map[string]any)
		hs := hooksOf(e)
		if !ok || hs == nil {
			kept = append(kept, e)
			continue
		}
		var rest []any
		for _, h := range hs {
			if !sp.owns(h) {
				rest = append(rest, h)
			}
		}
		switch {
		case len(rest) == len(hs): // nothing of ours in this entry
			kept = append(kept, e)
		case len(rest) > 0: // other hooks share the entry: keep them
			em["hooks"] = rest
			kept = append(kept, em)
		} // else the entry held only aivoicebus hooks: drop it
	}
	h := map[string]any{"type": "command", "command": sp.command, "timeout": sp.timeout}
	if sp.name != "" {
		h["name"] = sp.name
	}
	if sp.asyncRewake {
		h["asyncRewake"] = true
	}
	entry := map[string]any{"hooks": []any{h}}
	if sp.matcher != "" {
		entry["matcher"] = sp.matcher
	}
	kept = append(kept, entry)
	hooks[sp.event] = kept
	return true, nil
}

// hookStatus describes the aivoicebus hooks in doc: "current" when every event has
// exactly the canonical entry, "missing" when there is none at all, else "stale".
func hookStatus(doc map[string]any) string { return specsStatus(doc, hookSpecs) }

// specsStatus is hookStatus for any entries.
func specsStatus(doc map[string]any, specs []hookSpec) string {
	hooks, _ := doc["hooks"].(map[string]any)
	current, missing := 0, 0
	for _, sp := range specs {
		entries, _ := hooks[sp.event].([]any)
		switch found, canonical := sp.count(entries); {
		case found == 0:
			missing++
		case found == 1 && canonical == 1:
			current++
		}
	}
	switch {
	case current == len(specs):
		return "current"
	case missing == len(specs):
		return "missing"
	default:
		return "stale"
	}
}
