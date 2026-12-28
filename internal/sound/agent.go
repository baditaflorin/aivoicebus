package sound

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/baditaflorin/aivoicebus/internal/config"
)

// Agents calling the person. The taps above are for what the bus carries; the biggest "I need you" moments
// are inside one agent: Claude Code stops to ask for a permission or a choice and waits, or finishes a long
// job. Two entry points make those felt, both through Play (so the setting, quiet hours, a Focus, the output
// and the debounce all apply):
//
//   - Tap, which `aivoicebus tap EVENT` runs: one tap, now, for a script or a hook of the person's own.
//   - AgentHook, which the hooks `aivoicebus sound hooks install` writes into an agent tool's settings run:
//     it reads what the tool says on stdin and decides whether this is a moment worth a tap.
//
// Both are for a process that ends at once, never for the listener or the worker, and neither can fail the
// agent: a hook that printed or hung would become part of the agent's turn.

// DefaultTurn is how long a turn lasts, unless the person says otherwise, before its end taps `done`: a chime
// after every short answer would be noise, and the person is at the screen for those.
const DefaultTurn = 30 * time.Second

// EveryTurn is the TurnSecs that makes every turn's end tap `done`, however short. It is never the default.
const EveryTurn = -1

// agentGap is how long a tap of an event silences the next one of the same event from any process of this
// machine. The debounce inside Play is per process, and each hook is a process, so several sessions that
// finish in the same moment would otherwise tap once each.
const agentGap = 2 * time.Second

// Turn is how long a turn must last for its end to tap `done`; every is set when each turn counts.
func (s Settings) Turn() (min time.Duration, every bool) {
	switch {
	case s.TurnSecs == EveryTurn:
		return 0, true
	case s.TurnSecs > 0:
		return time.Duration(s.TurnSecs) * time.Second, false
	}
	return DefaultTurn, false
}

// TapResult says what a Tap or a hook came to, for `--verbose` and for tests. A hook never shows it to the agent.
type TapResult struct {
	Tapped bool   // an output was started: the helper or the player ran
	Why    string // when nothing was tapped: the first reason, in words
	Err    error  // starting the output failed (a sandbox that forbids it, a helper that is gone)
}

func (r TapResult) String() string {
	switch {
	case r.Err != nil:
		return "could not start the output: " + r.Err.Error()
	case r.Tapped:
		return "tapped"
	}
	return "no tap: " + r.Why
}

// somethingOn says whether any output wants taps at all, the trackpad (or the speakers) or the keyboard light; a tap
// is not even prepared otherwise.
var somethingOn = Active

var tapMu sync.Mutex

// Tap makes the tap of e now, through Play, and says what came of it. It returns as soon as the output is
// started (the helper plays on by itself, in a session of its own), and it makes no sound or error of its own:
// it is for a process that ends at once. Tapping the same event again within two seconds, from this process or
// another one of this machine, is one tap.
func Tap(e Event, o Options) TapResult {
	if !somethingOn() {
		return TapResult{Why: "sounds are off (`aivoicebus sound on` turns them on), and so is the keyboard light (`aivoicebus light on`)"}
	}
	if !config.ClaimGap("agent-"+string(e), agentGap, now()) {
		return TapResult{Why: "another session tapped " + string(e) + " less than 2 seconds ago, which counts as the same tap"}
	}
	// Play never reports a problem, so what starting the output came to is watched where it happens.
	tapMu.Lock()
	defer tapMu.Unlock()
	var started int
	var errs []error
	orig := start
	start = func(cmd *exec.Cmd) error {
		started++
		err := orig(cmd)
		if err != nil {
			errs = append(errs, err)
		}
		return err
	}
	defer func() { start = orig }()
	Play(e, o)
	switch {
	case started == 0:
		return TapResult{Why: whyNothing(e, o)}
	case len(errs) == started:
		return TapResult{Err: errs[0]}
	}
	return TapResult{Tapped: true}
}

// whyNothing is every reason Play started nothing, in the order Play looks: quiet hours and a Focus (they hold
// back every output), then what each output that is on has against this event. It is read only for --verbose and
// only after Play has done nothing, so a reason out of step with Play can only make the explanation wrong, never a
// tap (agent_test.go keeps the two in step).
func whyNothing(e Event, o Options) string {
	if !o.Urgent && config.LoadQuiet().Active(now()) {
		return "quiet hours are active (`aivoicebus quiet`): only an urgent tap gets through"
	}
	s := Load()
	if !s.IgnoreFocus {
		if modes, _ := ActiveFocus(); len(modes) > 0 {
			return strings.Join(modes, ", ") + " is on, and taps wait for a Focus to end (`aivoicebus sound focus ignore`)"
		}
	}
	var why []string
	if Enabled() {
		if p, err := Resolve(s.Name(e), e); err != nil {
			why = append(why, fmt.Sprintf("the pattern of %s is %q (`aivoicebus sound set %s default`): %v", e, s.Name(e), e, err))
		} else if _, err := commands(s, p); err != nil {
			why = append(why, err.Error())
		}
	} else {
		why = append(why, "sounds are off")
	}
	if LightEnabled() {
		switch p, err := ResolveLight(LightLoad().Name(e), e); {
		case errors.Is(err, errSilent):
			why = append(why, fmt.Sprintf("the keyboard light has no pattern for %s (`aivoicebus light set %s breathe` gives it one)", e, e))
		case err != nil:
			why = append(why, err.Error())
		default:
			if _, err := lightCommand(p); err != nil {
				why = append(why, err.Error())
			} else {
				why = append(why, fmt.Sprintf("the keyboard light flashed for %s less than %s ago, which counts as the same flash", e, LightGap))
			}
		}
	}
	if len(why) == 0 {
		return "no output is on for this event"
	}
	return strings.Join(why, "; ")
}

// ---- the hooks of agent tools ----

// Moment is a point in an agent's turn that a hook reports. The names are this program's own, not any tool's: the
// installed hook says which moment it is, and Tool says whose stdin to read.
type Moment string

const (
	TurnStarts Moment = "prompt" // the person sent a prompt: the clock of the turn starts
	NeedsYou   Moment = "needs"  // the agent waits for the person: a permission, a choice, an answer
	TurnEnds   Moment = "done"   // the agent's turn ended
)

// ParseMoment reads a moment's name.
func ParseMoment(s string) (Moment, bool) {
	switch m := Moment(strings.ToLower(strings.TrimSpace(s))); m {
	case TurnStarts, NeedsYou, TurnEnds:
		return m, true
	}
	return "", false
}

// hookInput is the part of a hook's stdin this package reads. Claude Code, Codex and Gemini CLI all send a JSON
// object with a session id; the rest is each tool's own and ignored.
type hookInput struct {
	SessionID        string `json:"session_id"`
	NotificationType string `json:"notification_type"` // Claude Code, Gemini CLI
	Message          string `json:"message"`
	StopHookActive   bool   `json:"stop_hook_active"`
	AgentID          string `json:"agent_id"` // set when the event comes from a subagent
}

// stdinWait bounds how long a hook waits for its input: a tool that never closes the pipe must not hold the hook.
var stdinWait = 500 * time.Millisecond

// maxHookInput bounds what is read of stdin: a Stop event carries the agent's last message.
const maxHookInput = 8 << 20

// readHookInput reads the JSON object on r; anything else (nothing, a terminal, text) is an empty input.
func readHookInput(r io.Reader) hookInput {
	var in hookInput
	if r == nil {
		return in
	}
	done := make(chan struct{})
	go func() { // abandoned, not waited for, when the tool leaves the pipe open
		defer close(done)
		defer func() { _ = recover() }()
		var got hookInput
		if json.NewDecoder(io.LimitReader(r, maxHookInput)).Decode(&got) == nil {
			in = got
		}
	}()
	select {
	case <-done:
	case <-time.After(stdinWait):
		return hookInput{}
	}
	return in
}

// callsThePerson reports whether a notification of tool is the agent waiting for the person. Claude Code also
// notifies about an idle prompt (a reminder after a minute of waiting, which the `done` tap already was), a
// login that succeeded and a finished agent; only what asks for something counts, so a type the tool adds later
// is silent until it is added here.
func callsThePerson(tool string, in hookInput) bool {
	switch tool {
	case "claude":
		switch in.NotificationType {
		case "permission_prompt", "elicitation_dialog", "elicitation_url_dialog", "agent_needs_input":
			return true
		case "": // an older Claude Code sent a message and no type: its idle reminder is the one to drop
			return !strings.Contains(strings.ToLower(in.Message), "waiting for your input")
		}
		return false
	case "gemini":
		return in.NotificationType == "ToolPermission" || in.NotificationType == ""
	}
	return true // Codex runs its hook only when it is about to ask for an approval
}

// AgentHook handles one run of a hook that `aivoicebus sound hooks install` wrote for tool, at moment m, with
// what the tool said on stdin. The start of a turn is noted; a call for the person taps `approval`; the end of a
// turn taps `done` when the turn lasted long enough (Settings.Turn), measured from the start noted for the same
// session. A turn that has no start on record (a session that was already running when the hooks were
// installed, or woken by a background task instead of a prompt) is not guessed at: it taps only when every turn does.
// The end of a subagent's work is not the end of the person's wait and does not tap.
func AgentHook(tool string, m Moment, stdin io.Reader) TapResult {
	if !somethingOn() {
		return TapResult{Why: "sounds are off"}
	}
	in := readHookInput(stdin)
	key := ""
	if in.SessionID != "" {
		key = tool + "\x00" + in.SessionID
	}
	switch m {
	case TurnStarts:
		config.NoteTurnStart(key, now())
		return TapResult{Why: "the start of a turn, noted"}
	case NeedsYou:
		if !callsThePerson(tool, in) {
			return TapResult{Why: "a notification that asks nothing of the person (" + in.NotificationType + ")"}
		}
		return Tap(Approval, Options{})
	case TurnEnds:
		if in.AgentID != "" {
			return TapResult{Why: "a subagent finished, not the turn"}
		}
		if in.StopHookActive { // the agent went on because a stop hook asked it to: that turn's end already ran its hooks
			return TapResult{Why: "the turn went on after a stop hook, whose end was already counted"}
		}
		min, every := Load().Turn()
		began, ok := config.TakeTurnStart(key) // taken even when the turn is too short: a turn is measured once
		switch {
		case every:
		case !ok:
			return TapResult{Why: "no start of this turn on record (it began before the hooks, or without a prompt)"}
		case now().Sub(began) < min:
			return TapResult{Why: fmt.Sprintf("a short turn (%s, under %s)", now().Sub(began).Round(time.Second), min)}
		}
		return Tap(Done, Options{})
	}
	return TapResult{Why: "not a moment"}
}
