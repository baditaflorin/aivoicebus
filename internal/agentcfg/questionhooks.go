package agentcfg

import (
	"strings"

	"github.com/baditaflorin/aivoicebus/internal/person"
)

// The hooks that let the person answer an agent's question on their web page (`aivoicebus question-hook`,
// docs/passkey-answers.md). `setup` installs them only where a passkey is enrolled: without one the Stop hook
// still writes to the page, to say that this machine has none. `uninstall` removes them with every other hook
// of aivoicebus's. All three are needed: with PreToolUse alone no question a turn ended with reaches the page.

// questionHookMarker is in the command of every question hook, in the one setup writes and in one a person added
// by hand, and in no other hook of aivoicebus's.
const questionHookMarker = " question-hook "

// QuestionHookCommand is the entry. Two things in it matter. `exec`: the program records its parent as the
// agent to wake and stops waiting when that parent changes, so no shell may stay between them. And no
// `|| true`: the Stop and SessionStart hooks wake their session by exiting with status 2.
const QuestionHookCommand = `[ -x "$HOME/.local/bin/aivoicebus" ] || exit 0; exec "$HOME/.local/bin/aivoicebus"` + questionHookMarker + `--tool claude`

// QuestionHookTimeout is longer than the longest hold; a hook cut off by it leaves the question to the app.
const QuestionHookTimeout = 30000

// questionHookMatcher is the tools whose call asks the person something.
const questionHookMatcher = "AskUserQuestion|mcp__ccd_turn__wrap_up"

const questionHooksName = "claude question hooks"

func isQuestionHook(h any) bool {
	return isAiVoiceBus(h) && strings.Contains(commandOf(h), questionHookMarker)
}

func questionSpec(event, matcher string, asyncRewake bool) hookSpec {
	return hookSpec{event: event, matcher: matcher, command: QuestionHookCommand, timeout: QuestionHookTimeout, asyncRewake: asyncRewake, kind: isQuestionHook}
}

var questionHookSpecs = []hookSpec{
	questionSpec("PreToolUse", questionHookMatcher, false),
	questionSpec("Stop", "", true),
	questionSpec("SessionStart", "resume", true),
}

// passkeyEnrolled says whether a web page may answer questions of this machine's sessions.
func passkeyEnrolled(p Paths) (bool, error) {
	ks, err := person.PasskeysIn(p.ConfigDir())
	return len(ks) > 0, err
}

// questionHookCheck is doctor's finding, only where a passkey is enrolled: a warning, since messages still
// arrive without these hooks.
func questionHookCheck(p Paths, doc map[string]any) (Check, bool) {
	on, err := passkeyEnrolled(p)
	if err != nil {
		return Check{questionHooksName, LevelWarn, "cannot read the passkey list: " + err.Error()}, true
	}
	if !on {
		return Check{}, false
	}
	hooks, _ := doc["hooks"].(map[string]any)
	var missing, other []string
	for _, sp := range questionHookSpecs {
		entries, _ := hooks[sp.event].([]any)
		switch found, canonical := sp.count(entries); {
		case found == 0:
			missing = append(missing, sp.event)
		case found != 1 || canonical != 1:
			other = append(other, sp.event)
		}
	}
	var wrong []string
	if len(missing) > 0 {
		wrong = append(wrong, "missing on "+strings.Join(missing, ", "))
	}
	if len(other) > 0 {
		wrong = append(wrong, "not as setup writes it on "+strings.Join(other, ", "))
	}
	if len(wrong) == 0 {
		return Check{questionHooksName, LevelOK, "a passkey is enrolled, and the hooks offer questions to its page"}, true
	}
	return Check{questionHooksName, LevelWarn, "a passkey is enrolled, but the hook is " + strings.Join(wrong, " and ") + ": not every question reaches its page; `aivoicebus doctor --fix` puts the hooks right"}, true
}
