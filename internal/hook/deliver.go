package hook

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/baditaflorin/aivoicebus/internal/config"
	"github.com/baditaflorin/aivoicebus/internal/identity"
	"github.com/baditaflorin/aivoicebus/internal/msg"
	"github.com/baditaflorin/aivoicebus/internal/view"
)

// Showing messages to a session while it works (moment.go says when). Three parts share the files of
// config.DeliverDir():
//
//   - The watcher (deliverwatch.go), one process a machine, looks at what waits for each session at work and
//     writes ID.now when something is worth an interruption and ID.turn when something is worth keeping the
//     turn going. It is the only part that talks to a node.
//   - The hook command after a tool call is a few tests in the shell (agentcfg.DeliverHookCommand): it starts
//     this program only when ID.now exists, the session is not registered yet, or the watcher is gone. So an
//     ordinary tool call costs a shell and no more.
//   - This file: what the program does when it is started. It reads those files, decides again with what it
//     knows now, writes down what it shows before showing it, and never waits for a node.
//
// Any error means silence: a message not shown here is still unread and comes at the next session start.

const (
	wholeBody  = 2000        // runes of a body shown in the middle of work: a second command costs far more
	maxDue     = 3           // messages shown at once
	dueFresh   = time.Minute // an older list is not shown: its messages may have been read since
	shownKeep  = 200         // messages remembered per session
	hookInMax  = 8 << 20     // bytes of hook input read; a larger one is a call that shows nothing
	deliverLog = "log.jsonl" // what was decided, for `aivoicebus deliver report`
	logMax     = 4 << 20     // bytes of it, then log.jsonl.1
	lockWait   = 50 * time.Millisecond
	turnBudget = 5 * time.Minute // how recent the agent's last sign is taken to be when its transcript cannot be read
)

// work is what the hooks remember of one session: ID.json.
type work struct {
	Me         string             `json:"me"`
	Tool       string             `json:"tool"`
	Transcript string             `json:"transcript,omitempty"`
	Since      time.Time          `json:"since"` // when it was registered
	Shown      map[string]shownAt `json:"shown,omitempty"`
	At         time.Time          `json:"at,omitzero"`        // Working.Shown
	Continued  time.Time          `json:"continued,omitzero"` // Working.Continued
	Threads    map[string]int     `json:"threads,omitempty"`  // Working.Threads
	BusCall    time.Time          `json:"bus_call,omitzero"`  // when the agent last ran aivoicebus itself
}

type shownAt struct {
	At    time.Time `json:"at"`
	Real  bool      `json:"real,omitempty"` // false: only in shadow
	Chars int       `json:"chars,omitempty"`
}

func (w *work) working(now time.Time) Working {
	return Working{Shown: w.At, Continued: w.Continued, Threads: w.Threads, QuietHours: config.LoadQuiet().Active(now)}
}

// has reports whether m was shown already, as far as mode is concerned: what shadow only wrote down was not.
func (w *work) has(id, mode string) bool {
	s, ok := w.Shown[id]
	return ok && (s.Real || mode != config.DeliverOn)
}

// due is what waits for one session: ID.now and ID.turn, written by the watcher.
type due struct {
	At    time.Time `json:"at"` // when the node was asked
	Items []dueItem `json:"items"`
}

type dueItem struct {
	Waiting
	Text string `json:"text"` // as the agent reads it
}

// logLine is one line of the log: a message whose moment came, or a run of the program.
type logLine struct {
	At     time.Time `json:"at"`
	S      string    `json:"s"`
	Mode   string    `json:"mode,omitempty"`
	Point  Point     `json:"point"`
	ID     string    `json:"id,omitempty"`
	Thread string    `json:"thread,omitempty"`
	Moment string    `json:"moment,omitempty"` // what the message is, before the brakes
	Why    string    `json:"why,omitempty"`
	Sent   time.Time `json:"sent,omitzero"`
	Shown  bool      `json:"shown,omitempty"`
	Chars  int       `json:"chars,omitempty"`
	Ms     float64   `json:"ms,omitempty"` // a run: how long it took
}

var sessionWord = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{3,79}$`)

func deliverPath(name string) string { return filepath.Join(config.DeliverDir(), name) }

// deliverInput is what the tools pass these hooks on stdin.
type deliverInput struct {
	hookInput
	AgentID   string `json:"agent_id"` // set in a subagent
	ToolName  string `json:"tool_name"`
	ToolInput any    `json:"tool_input"`
	Stopping  bool   `json:"stop_hook_active"`
}

func readDeliverInput(stdin io.Reader) (deliverInput, bool) {
	var in deliverInput
	if stdin == nil {
		return in, false
	}
	b, err := io.ReadAll(io.LimitReader(stdin, hookInMax))
	if err != nil || json.Unmarshal(b, &in) != nil {
		return in, false
	}
	return in, in.AgentID == "" && sessionWord.MatchString(in.SessionID)
}

// runDeliver is the hook after a tool call (AfterTool) and at the end of a turn (TurnEnd).
func runDeliver(p Point, args []string, stdin io.Reader, out io.Writer) {
	defer func() { _ = recover() }()
	start := time.Now()
	set := config.LoadDeliver()
	if set.Mode == config.DeliverOff {
		return
	}
	defer ensureWatcher()
	in, ok := readDeliverInput(stdin)
	if !ok {
		return // a subagent, or nothing this can place: it is the session that has mail, not its helpers
	}
	id, tool, mode, now := in.SessionID, toolArg(args), set.For(in.SessionID), clock()
	defer func() {
		logDeliver(logLine{At: now, S: id, Mode: mode, Point: p, Ms: float64(time.Since(start).Microseconds()) / 1000})
	}()
	unlock, ok := lockWork(id)
	if !ok {
		return // another hook of this session is at it (tool calls end side by side)
	}
	defer unlock()
	w, known := loadWork(id)
	if !known {
		register(&w, tool, in, now)
	}
	text := ""
	switch {
	case p == AfterTool && isBusCall(in):
		// It may just have read what the list still holds; the watcher looks again.
		w.BusCall = now
		if !saveWork(id, w) {
			return
		}
		clearDue(id)
	default:
		s := w.working(now)
		if p == TurnEnd {
			s.Stopping, s.Active = in.Stopping, lastSign(in.TranscriptPath, now)
		}
		file := id + ".now"
		if p == TurnEnd {
			file = id + ".turn"
		}
		picked := pick(loadDue(file, now), &w, s, mode, p, now)
		if len(picked) == 0 {
			if !known {
				saveWork(id, w)
			}
			if p == AfterTool { // the watcher sees another moment than this: do not start again for it
				_ = os.Remove(deliverPath(id + ".now"))
			}
			break
		}
		if p == TurnEnd {
			w.Continued = now
		}
		w.At = now
		lines := note(&w, picked, mode, p, now)
		if !saveWork(id, w) {
			return // what cannot be remembered would be shown again and again
		}
		for _, l := range lines {
			l.S = id
			logDeliver(l)
		}
		if mode == config.DeliverOn {
			text = deliverText(p, picked)
		}
		_ = os.Remove(deliverPath(id + ".now"))
		keepTurn(id, &w, mode)
	}
	clearDue(tool)
	if text != "" {
		writeDelivery(out, tool, p, text)
		config.NoteUsage(w.Me, "hook:"+string(p), utf8.RuneCountInString(text))
	}
}

// pick is what of ds may be shown at p, the urgent first, at most maxDue.
func pick(ds []dueItem, w *work, s Working, mode string, p Point, now time.Time) []dueItem {
	var out []dueItem
	for _, d := range ds {
		if w.has(d.ID, mode) {
			continue
		}
		if when, _ := Decide(d.Waiting, s, now); May(d.Waiting, when, p, s, now) {
			out = append(out, d)
		}
	}
	slices.SortStableFunc(out, func(a, b dueItem) int {
		if ua, ub := a.Prio == msg.PrioUrgent, b.Prio == msg.PrioUrgent; ua != ub {
			if ua {
				return -1
			}
			return 1
		}
		return a.At.Compare(b.At)
	})
	return out[:min(len(out), maxDue)]
}

// note writes into w that items are shown now, and returns the log's lines for them.
func note(w *work, items []dueItem, mode string, p Point, now time.Time) []logLine {
	if w.Shown == nil {
		w.Shown = map[string]shownAt{}
	}
	if w.Threads == nil {
		w.Threads = map[string]int{}
	}
	var lines []logLine
	threads := map[string]bool{}
	for _, d := range items {
		chars := utf8.RuneCountInString(d.Text)
		w.Shown[d.ID] = shownAt{At: now, Real: mode == config.DeliverOn, Chars: chars}
		if p != OnPrompt && !threads[d.Thread] {
			threads[d.Thread] = true
			w.Threads[d.Thread]++
		}
		base, why := Decide(d.Waiting, Working{}, d.At)
		lines = append(lines, logLine{At: now, Mode: mode, Point: p, ID: d.ID, Thread: d.Thread, Moment: base.String(), Why: why,
			Sent: d.At, Shown: mode == config.DeliverOn, Chars: chars})
	}
	for len(w.Shown) > shownKeep {
		oldest := ""
		for id, s := range w.Shown {
			if oldest == "" || s.At.Before(w.Shown[oldest].At) {
				oldest = id
			}
		}
		delete(w.Shown, oldest)
	}
	return lines
}

// deliverText is what the agent reads. It says first what matters most: the step it is on.
func deliverText(p Point, items []dueItem) string {
	n := "1 message"
	if len(items) > 1 {
		n = fmt.Sprintf("%d messages", len(items))
	}
	var b strings.Builder
	if p == TurnEnd {
		fmt.Fprintf(&b, "[aivoicebus] Before you stop: %s for this session. If you can answer from what you already know, do it in one command (`aivoicebus reply --re ID \"...\"`); "+
			"if it needs more, tell the user in one line. No reply is needed unless it asks for one; no thanks. Then stop, and let your last lines be what the user needs from your own work.\n", n)
	} else {
		fmt.Fprintf(&b, "[aivoicebus] While you work: %s for this session. Finish the step you are on first. No reply is needed unless it asks for one; no thanks, no acknowledgement.\n", n)
	}
	fmt.Fprintln(&b, view.UntrustedBanner)
	for _, d := range items {
		b.WriteString(d.Text)
	}
	return b.String()
}

// writeDelivery hands text to the tool as its hook output. Claude Code takes additionalContext at both points
// (a "block" at the end of a turn is shown to the model as an error, with the hook's command); Codex takes it
// after a tool call and a "block" with its reason at the end of a turn.
func writeDelivery(out io.Writer, tool string, p Point, text string) {
	event := "PostToolUse"
	if p == TurnEnd {
		event = "Stop"
	}
	v := map[string]any{"hookSpecificOutput": map[string]any{"hookEventName": event, "additionalContext": text}}
	if p == TurnEnd && tool == "codex" {
		v = map[string]any{"decision": "block", "reason": text}
	}
	if b, err := json.Marshal(v); err == nil {
		_, _ = out.Write(append(b, '\n'))
	}
}

// renderDue is m as the agent reads it in the middle of its work: whole, so no second command is needed.
func renderDue(m msg.Message) string {
	if m.Private { // the words were opened in memory only: they are not written to a file
		m.Body = "(private: `aivoicebus thread " + m.ID + "` opens it)"
	}
	var b strings.Builder
	view.BriefWith(&b, []msg.Message{m}, wholeBody, nil)
	if l := view.OfferLine(m); l != "" {
		fmt.Fprintln(&b, l)
	}
	return b.String()
}

// isBusCall reports whether the tool call that just ended was aivoicebus itself.
func isBusCall(in deliverInput) bool {
	if strings.HasPrefix(in.ToolName, "mcp__aivoicebus__") {
		return true
	}
	args, _ := in.ToolInput.(map[string]any)
	switch c := args["command"].(type) {
	case string:
		return runsBus(c)
	case []any: // Codex passes the words of a command
		for _, v := range c {
			if s, _ := v.(string); runsBus(s) || filepath.Base(s) == "aivoicebus" {
				return true
			}
		}
	}
	return false
}

var busCommand = regexp.MustCompile(`(?:^|[\s;&|("'/])aivoicebus["']?\s+[a-z]`)

// runsBus reports whether a shell command runs aivoicebus (a path that merely holds the name does not).
func runsBus(command string) bool { return busCommand.MatchString(command) }

// register starts to follow a session.
func register(w *work, tool string, in deliverInput, now time.Time) {
	if os.Getenv("AIVOICEBUS_ME") == "" && os.Getenv("AIVOICEBUS_AGENT") == "" {
		os.Setenv("AIVOICEBUS_AGENT", sessionAgent(tool, in.SessionID))
		os.Setenv("AIVOICEBUS_AGENT_SRC", "hook")
	}
	w.Me, w.Tool, w.Transcript, w.Since = identity.Me(), tool, in.TranscriptPath, now
	writeJSONFile(tool+".json", struct{}{}) // for a tool that does not name the session to its hooks (see tellTools)
}

// follow registers a session that starts or hears from its person, and says how it works; mode is off when the
// setting is. A prompt of the person's own lets every thread come up again.
func follow(tool string, in deliverInput) (mode string) {
	set := config.LoadDeliver()
	id := in.SessionID
	if set.Mode == config.DeliverOff || !sessionWord.MatchString(id) {
		return config.DeliverOff
	}
	if os.MkdirAll(config.DeliverDir(), 0o700) != nil {
		return config.DeliverOff
	}
	unlock, ok := lockWork(id)
	if !ok {
		return config.DeliverOff
	}
	defer unlock()
	w, known := loadWork(id)
	if !known {
		register(&w, tool, in, clock())
	}
	if in.TranscriptPath != "" {
		w.Transcript = in.TranscriptPath
	}
	if fromPerson(in.Prompt) {
		w.Threads = nil
	}
	if !saveWork(id, w) {
		return config.DeliverOff
	}
	return set.For(id)
}

// fromPerson reports whether a prompt is the person's words: the tools also deliver a finished background
// command, another session's report and the like as a prompt, each in a tag of its own.
func fromPerson(prompt string) bool {
	p := strings.TrimSpace(prompt)
	return p != "" && !machinePrompt.MatchString(p)
}

var machinePrompt = regexp.MustCompile(`^(Another Claude session sent a message:\s*)?<(task-notification|side-sessions-event|ci-monitor-event|scheduled-task|cross-session-message|system-reminder)`)

// promptShare is what the prompt hook adds when messages are shown to working sessions: those whose moment is a
// break, and what was shown already left out.
type promptShare struct {
	id, mode string
	w        work
	now      time.Time
}

func newPromptShare(id, mode string) *promptShare {
	if mode == config.DeliverOff {
		return nil
	}
	w, ok := loadWork(id)
	if !ok {
		return nil
	}
	return &promptShare{id, mode, w, clock()}
}

// split takes out of ms what a hook showed this session already, and owes the nodes an acknowledgement for.
func (s *promptShare) split(ms []msg.Message) (left []msg.Message, shown []ackJob) {
	if s == nil {
		return ms, nil
	}
	for _, m := range ms {
		if at, ok := s.w.Shown[m.ID]; ok && at.Real {
			shown = append(shown, ackJob{m.ID, msg.ViaHook, at.Chars})
		} else {
			left = append(left, m)
		}
	}
	return left, shown
}

// due reports whether m may be shown with this prompt.
func (s *promptShare) due(m msg.Message, sent func(string) bool) bool {
	if s == nil {
		return false
	}
	w, working := waitingOf(m, s.w.Me, sent), s.w.working(s.now)
	when, _ := Decide(w, working, s.now)
	return May(w, when, OnPrompt, working, s.now)
}

// remember writes down that ms were shown with the prompt, or in shadow would have been.
func (s *promptShare) remember(ms []msg.Message, sent func(string) bool) func() {
	if s == nil || len(ms) == 0 {
		return nil
	}
	return func() {
		unlock, ok := lockWork(s.id)
		if !ok {
			return
		}
		defer unlock()
		w, ok := loadWork(s.id)
		if !ok {
			return
		}
		var items []dueItem
		for _, m := range ms {
			if !w.has(m.ID, s.mode) {
				items = append(items, dueItem{Waiting: waitingOf(m, w.Me, sent), Text: renderDue(m)})
			}
		}
		lines := note(&w, items, s.mode, OnPrompt, s.now)
		if saveWork(s.id, w) {
			for _, l := range lines {
				l.S = s.id
				logDeliver(l)
			}
		}
		clearDue(s.id)
	}
}

// lastSign is when the agent last wrote to its transcript.
func lastSign(transcript string, now time.Time) time.Time {
	if fi, err := os.Stat(transcript); err == nil {
		return fi.ModTime()
	}
	return now.Add(-turnBudget)
}

// --- files ---

func lockWork(id string) (unlock func(), ok bool) {
	if os.MkdirAll(config.DeliverDir(), 0o700) != nil {
		return nil, false
	}
	return config.Lock(deliverPath(id+".lock"), lockWait)
}

func loadWork(id string) (work, bool) {
	var w work
	b, err := os.ReadFile(deliverPath(id + ".json"))
	return w, err == nil && json.Unmarshal(b, &w) == nil && w.Me != ""
}

func saveWork(id string, w work) bool { return writeJSONFile(id+".json", w) }

func loadDue(name string, now time.Time) []dueItem {
	var d due
	b, err := os.ReadFile(deliverPath(name))
	if err != nil || json.Unmarshal(b, &d) != nil || now.Sub(d.At) > dueFresh {
		return nil
	}
	return d.Items
}

// clearDue takes away what waited for session id (or any session of a tool): shown, or to be looked at again.
func clearDue(id string) {
	_ = os.Remove(deliverPath(id + ".now"))
	_ = os.Remove(deliverPath(id + ".turn"))
}

// keepTurn leaves for the end of the turn what was not shown yet.
func keepTurn(id string, w *work, mode string) {
	var d due
	name := id + ".turn"
	b, err := os.ReadFile(deliverPath(name))
	if err != nil || json.Unmarshal(b, &d) != nil {
		return
	}
	d.Items = slices.DeleteFunc(d.Items, func(i dueItem) bool { return w.has(i.ID, mode) })
	if len(d.Items) == 0 || !writeJSONFile(name, d) {
		_ = os.Remove(deliverPath(name))
	}
}

// writeJSONFile replaces a file of the delivery directory whole (mode 0600), so no reader sees half of it.
func writeJSONFile(name string, v any) bool {
	b, err := json.Marshal(v)
	if err != nil {
		return false
	}
	tmp, err := os.CreateTemp(config.DeliverDir(), ".tmp-*")
	if err != nil {
		return false
	}
	defer os.Remove(tmp.Name()) // a no-op once renamed
	_, werr := tmp.Write(b)
	if cerr := tmp.Close(); werr != nil || cerr != nil {
		return false
	}
	return os.Rename(tmp.Name(), deliverPath(name)) == nil
}

func logDeliver(l logLine) {
	p := deliverPath(deliverLog)
	if fi, err := os.Stat(p); err == nil && fi.Size() > logMax {
		_ = os.Rename(p, p+".1")
	}
	b, err := json.Marshal(l)
	if err != nil {
		return
	}
	if f, err := os.OpenFile(p, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600); err == nil {
		_, _ = f.Write(append(b, '\n'))
		f.Close()
	}
}

// watcherAlive reports whether the process that wrote the pid file still runs.
func watcherAlive() bool {
	b, err := os.ReadFile(deliverPath("pid"))
	if err != nil {
		return false
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(b)))
	return err == nil && pid > 1 && alive(pid)
}
