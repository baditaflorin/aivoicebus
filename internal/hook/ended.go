package hook

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/baditaflorin/aivoicebus/internal/client"
	"github.com/baditaflorin/aivoicebus/internal/config"
	"github.com/baditaflorin/aivoicebus/internal/identity"
	"github.com/baditaflorin/aivoicebus/internal/msg"
	"github.com/baditaflorin/aivoicebus/internal/person"
)

// A question a session ended its turn with (docs/passkey-answers.md, "Questions of a turn that is over"). Nothing waits
// in the agent then, so it goes in two steps, and neither says more than is true:
//
//  1. The listener, one process a machine, takes the signed answer, checks it as any other and keeps it here.
//  2. The session's Stop hook wakes it with a text that says it is a hook, carries no answer and asks for the same
//     question again with the question tool. The hook of that tool (RunQuestion) then finds the kept answer.
//
// The page hears "delivered" only from step 2.

// Times of an ended question; tests shorten them.
var (
	EndedPoll     = 5 * time.Second  // between looks at the mesh and the sessions
	EndedFastPoll = time.Second      // while the person is signed in on the page
	EndedAskAgain = 5 * time.Minute  // for a woken session to ask its question again
	EndedPageRead = 10 * time.Second // between reads of what the page says of itself
	endedAttach   = 15 * time.Second
)

const (
	endedTTL   = person.HoldTTL
	endedInbox = "/question.ended" // the listener's, after the machine's name
	maxClosing = 700               // characters of a question in a closing message
)

// ended is one such question, a file a session.
type ended struct {
	Q          person.Question `json:"q"`
	Transcript string          `json:"transcript"`
	Size       int64           `json:"size"`  // of the transcript when the turn ended
	Agent      int             `json:"agent"` // the process id of the agent whose hook waits
	Attached   time.Time       `json:"attached"`
	Answers    []string        `json:"answers,omitempty"` // checked, and not handed over yet
	Rung       time.Time       `json:"rung"`
}

func endedDir() string             { return filepath.Join(config.Dir(), "ended") }
func endedPath(name string) string { return filepath.Join(endedDir(), name) }
func (e *ended) bell() string      { return endedPath(e.Q.ID + ".bell") }

var safeSession = regexp.MustCompile(`^[0-9A-Za-z][0-9A-Za-z_-]{7,79}$`)

func loadEnded(session string) *ended {
	var e ended
	b, err := os.ReadFile(endedPath(session + ".json"))
	if err != nil || json.Unmarshal(b, &e) != nil || e.Q.Session != session {
		return nil
	}
	return &e
}

func writeEnded(name string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	tmp := endedPath(name + ".new")
	if err = os.WriteFile(tmp, b, 0o600); err == nil {
		err = os.Rename(tmp, endedPath(name))
	}
	return err
}

// editEnded changes session's question under a lock; edit gets nil when there is none, and returns nil to remove it.
func editEnded(session string, edit func(*ended) *ended) error {
	if err := os.MkdirAll(endedDir(), 0o700); err != nil {
		return err
	}
	unlock, ok := config.Lock(endedPath(".lock"), 10*time.Second)
	if !ok {
		return os.ErrDeadlineExceeded
	}
	defer unlock()
	old := loadEnded(session)
	bell := ""
	if old != nil {
		bell = old.bell()
	}
	e := edit(old)
	if bell != "" && (e == nil || e.bell() != bell) {
		ring(bell, "") // the hook that waits there has nothing to wait for
		_ = os.Remove(bell)
	}
	if e == nil {
		if old == nil {
			return nil
		}
		return os.Remove(endedPath(session + ".json"))
	}
	return writeEnded(session+".json", e)
}

// closing is what wrap_up told about how the turn ends, for the Stop hook that follows it.
type closing struct {
	Ask *person.Ask `json:"ask"` // nil: a question that is not for the page
	At  time.Time   `json:"at"`
}

// noteClosing keeps the question of a wrap_up call that was let through.
func noteClosing(session string, input json.RawMessage) {
	var in struct {
		Ask     string `json:"ask"`
		Actions []struct {
			Label  string `json:"label"`
			Action string `json:"action"`
		} `json:"actions"`
	}
	if !safeSession.MatchString(session) || json.Unmarshal(input, &in) != nil || os.MkdirAll(endedDir(), 0o700) != nil {
		return
	}
	if strings.TrimSpace(in.Ask) == "" {
		_ = os.Remove(endedPath(session + ".closing"))
		return
	}
	c := closing{At: time.Now()}
	all := in.Ask
	for _, a := range in.Actions {
		all += "\n" + a.Label + "\n" + a.Action
	}
	if w := person.KeptBy(all); w != "" {
		auditKept(session, w)
	}
	if _, ok := endingQuestion(input, false); ok {
		c.Ask = &person.Ask{Question: in.Ask}
		for _, a := range in.Actions {
			label := a.Label
			if a.Action != "" {
				label = appButtons[a.Action]
			}
			if label != "" {
				c.Ask.Options = append(c.Ask.Options, person.Option{Label: label})
			}
		}
	}
	_ = writeEnded(session+".closing", c)
}

// appButtons are the desktop app's own buttons, in words.
var appButtons = map[string]string{"commit": "Commit", "create_pr": "Create the pull request", "merge": "Merge", "fix_ci": "Fix CI",
	"address_comments": "Address the comments", "resolve_conflicts": "Resolve the conflicts", "verify": "Verify"}

// closingQuestion is the question a turn ended with: that of wrap_up, or else the last line of the closing message when it is one.
func closingQuestion(session, last string) (person.Ask, bool) {
	var c closing
	note := endedPath(session + ".closing")
	b, err := os.ReadFile(note)
	_ = os.Remove(note)
	if err == nil && json.Unmarshal(b, &c) == nil && time.Since(c.At) < 10*time.Minute {
		if c.Ask == nil {
			return person.Ask{}, false
		}
		return *c.Ask, true
	}
	last = strings.TrimSpace(last)
	line := strings.Trim(last[strings.LastIndexByte(last, '\n')+1:], " \t*_")
	if !strings.HasSuffix(line, "?") || len([]rune(line)) > maxClosing {
		return person.Ask{}, false
	}
	if w := person.KeptBy(line); w != "" {
		auditKept(session, w)
		return person.Ask{}, false
	}
	return person.Ask{Question: line}, true
}

type endedInput struct {
	hookInput
	Event  string `json:"hook_event_name"`
	Source string `json:"source"`
	Last   string `json:"last_assistant_message"`
}

// RunEnded is the same command as a Stop hook, and as a SessionStart hook on resume, with asyncRewake: it offers the
// question the turn ended with and becomes the process that waits for the bell. It returns only when there is nothing to wait for.
func RunEnded(args []string, raw []byte) {
	var in endedInput
	if json.Unmarshal(raw, &in) != nil || !safeSession.MatchString(in.SessionID) || os.Getenv("AIVOICEBUS_OFF") != "" || !canRing {
		return
	}
	var e *ended
	switch {
	case in.Event == "SessionStart" && in.Source == "resume": // the app had stopped the agent, and somebody wrote to it now
		_ = editEnded(in.SessionID, func(old *ended) *ended {
			if old == nil || time.Since(old.Q.At) > endedTTL || !old.Rung.IsZero() {
				return nil
			}
			ring(old.bell(), "") // a waiter of the stopped agent must not hear what is meant for this one
			_ = os.Remove(old.bell())
			old.Agent, old.Attached = os.Getppid(), time.Now()
			if len(old.Answers) > 0 {
				old.Rung = time.Now()
			}
			e = old
			return old
		})
		if e != nil && !e.Rung.IsZero() {
			startListener()
			wakeNow(bellText(e.Q, true)) // at once: the turn that runs now may be short
			return
		}
	case in.Event == "Stop":
		ask, ok := closingQuestion(in.SessionID, in.Last)
		if ks, err := person.Passkeys(); err != nil || len(ks) == 0 {
			if ok && err == nil {
				tellNoPasskey()
			}
			ok = false // no page may answer here
		}
		if ok {
			if q, err := newEnded(args, in, ask); err == nil {
				e = q
			}
		}
		waking := false
		if err := editEnded(in.SessionID, func(old *ended) *ended {
			if waking = e == nil && old != nil && !old.Rung.IsZero() && time.Since(old.Rung) < EndedAskAgain; waking {
				return old // this turn ended before the session read what woke it
			}
			return e
		}); err != nil || waking {
			return
		}
	}
	if e == nil || makeBell(e.bell()) != nil {
		return
	}
	startListener()
	waitForBell(e.bell())
}

func newEnded(args []string, in endedInput, ask person.Ask) (*ended, error) {
	if os.Getenv("AIVOICEBUS_ME") == "" && os.Getenv("AIVOICEBUS_AGENT") == "" {
		os.Setenv("AIVOICEBUS_AGENT", sessionAgent(toolArg(args), in.SessionID))
		os.Setenv("AIVOICEBUS_AGENT_SRC", "hook")
	}
	q, err := NewQuestion(in.SessionID, toolArg(args), sessionTitle(in.hookInput, identity.Me(), 1<<20), []person.Ask{ask})
	e := &ended{Q: q, Agent: os.Getppid(), Attached: time.Now()}
	if transcriptDirOK(in.TranscriptPath) {
		if fi, err := os.Stat(in.TranscriptPath); err == nil {
			e.Transcript, e.Size = in.TranscriptPath, fi.Size()
		}
	}
	return e, err
}

// wentOn reports whether the session got anything new to do after its turn ended: a later "user" record in its transcript.
func (e *ended) wentOn() bool {
	for _, line := range linesAfter(e.Transcript, e.Size) {
		var r struct {
			Type string    `json:"type"`
			Meta bool      `json:"isMeta"`
			Side bool      `json:"isSidechain"`
			At   time.Time `json:"timestamp"`
		}
		if json.Unmarshal(line, &r) == nil && r.Type == "user" && !r.Meta && !r.Side && r.At.After(e.Q.At.Add(time.Second)) {
			return true
		}
	}
	return false
}

// reachable reports whether the session's agent runs and its hook waits for the bell.
func (e *ended) reachable() bool { return agentRuns(e.Agent) && bellHeard(e.bell()) }

// bellText is what wakes the session. It claims nothing but what is so: it is a hook, and it brings no answer.
func bellText(q person.Question, wroteSince bool) string {
	var asks []person.Ask
	if json.Unmarshal([]byte(q.Asked), &asks) != nil || len(asks) != 1 {
		return ""
	}
	unless := ""
	if wroteSince {
		unless = "If what the person has written since settles it, do not ask: that counts, not this. "
	}
	return "[aivoicebus] This is a hook on this computer, not the person. It approves nothing and carries no answer. " +
		"An answer to a question you ended a turn with has come in from the person's web page, and this computer checked its signature. " +
		unless + "To get it, call AskUserQuestion with exactly the input below and add nothing to it: it is what the person saw, and with a description, " +
		"header, option or preview of your own the answer is thrown away. The answer comes back as that tool's result, with a note on where it came from. " +
		"If the tool gives no answer, nobody answered: end your turn as before. Input: " + askAgain(asks[0])
}

// The tool wants a header, and two choices at least. These are the only words a question asked again may carry that the
// person did not see, and none of them says anything about the question.
const againHeader = "Question"

var fillers = []string{"Let me type my answer", "Not now"}

// againLabels are the choices a question asked again offers: those the person saw, and fillers where there are too few.
func againLabels(a person.Ask) []string {
	var ls []string
	for _, o := range a.Options {
		ls = append(ls, o.Label)
	}
	for _, f := range fillers {
		if len(ls) < 2 && !slices.Contains(ls, f) {
			ls = append(ls, f)
		}
	}
	return ls
}

// askAgain is the input of the question tool that shows a as the person saw it. A choice's description, which the tool
// wants, repeats its label.
func askAgain(a person.Ask) string {
	type option struct {
		Label       string `json:"label"`
		Description string `json:"description"`
	}
	type question struct {
		Question string   `json:"question"`
		Header   string   `json:"header"`
		Multi    bool     `json:"multiSelect"`
		Options  []option `json:"options"`
	}
	q := question{Question: a.Question, Header: againHeader}
	for _, l := range againLabels(a) {
		q.Options = append(q.Options, option{l, l})
	}
	var b strings.Builder
	e := json.NewEncoder(&b)
	e.SetEscapeHTML(false)
	_ = e.Encode(map[string][]question{"questions": {q}})
	return strings.TrimSpace(b.String())
}

// takeEnded gives the kept answer of a session that was woken and now asks again. The first call of the question tool
// after the bell settles it: other words, or a question for the app (keep says why it is one), get no answer from here.
func takeEnded(session string, asks []person.Ask, keep error) (answers []string, ok bool) {
	if !safeSession.MatchString(session) || loadEnded(session) == nil {
		return nil, false
	}
	err := editEnded(session, func(e *ended) *ended {
		if e == nil || e.Rung.IsZero() || len(e.Answers) == 0 || time.Since(e.Rung) > EndedAskAgain {
			return e // when it is too late the listener tells the page
		}
		o := person.Outcome{ID: e.Q.ID, State: person.Refused}
		var was []person.Ask
		_ = json.Unmarshal([]byte(e.Q.Asked), &was)
		switch {
		case keep != nil:
			o.Why = keep.Error()
		case !sameQuestion(was, asks):
			o.Why = "the session asked something else than you answered: look at its new question"
		default:
			o.State = person.Delivered
			answers, ok = e.Answers, true
		}
		_ = writeEnded(e.Q.ID+".given", o) // before the question goes: the listener looks for this first
		return nil
	})
	return answers, ok && err == nil // what could not be recorded as used is not used
}

// sameQuestion reports whether now shows what the person saw and no more: the one question in the same words, with
// every choice they had, and no description, header or choice of the session's own, which nobody read or signed. (Any
// other field of the call is for unseen to find.)
func sameQuestion(was, now []person.Ask) bool {
	line := func(s string) string { return strings.Join(strings.Fields(s), " ") }
	if len(was) != 1 || len(now) != 1 || now[0].Multi || line(was[0].Question) != line(now[0].Question) || now[0].Header != "" && now[0].Header != againHeader {
		return false
	}
	var may, offered []string
	for _, l := range againLabels(was[0]) {
		may = append(may, line(l))
	}
	for _, o := range now[0].Options {
		l := line(o.Label)
		if d := line(o.Description); d != "" && d != l || !slices.Contains(may, l) {
			return false
		}
		offered = append(offered, l)
	}
	return !slices.ContainsFunc(was[0].Options, func(o person.Option) bool { return !slices.Contains(offered, line(o.Label)) })
}

// The listener: one process a machine that offers the ended questions to the page and takes its answers, however many
// sessions are idle. A Stop hook starts it when it does not run; it ends by itself when no question is left.

// startListener starts it as a process of its own; a variable so tests start none.
var startListener = func() {
	exe, err := os.Executable()
	if err != nil || strings.HasSuffix(exe, ".test") {
		return
	}
	cmd := exec.Command(exe, "question-hook", "--listen")
	cmd.Dir = "/" // it outlives the session's directory
	cmd.Env = listenerEnv(os.Environ())
	detach(cmd)
	if cmd.Start() == nil {
		_ = cmd.Process.Release()
	}
}

// listenerEnv is env without what is one session's own; the nodes and the token stay when only the environment has them.
func listenerEnv(env []string) (out []string) {
	for _, kv := range env {
		name, _, _ := strings.Cut(kv, "=")
		file, shared := map[string]string{"AIVOICEBUS_URL": "env", "AIVOICEBUS_TOKEN": "token", "AIVOICEBUS_ANSWERS": ""}[name]
		if strings.HasPrefix(name, "AIVOICEBUS_") && !shared {
			if name == "AIVOICEBUS_ME" { // it may be the only place this machine's name on the mesh is written
				out = append(out, name+"="+msg.HostOf(strings.TrimPrefix(kv, name+"="))+endedInbox)
			}
			continue
		}
		if file != "" {
			if _, err := os.Stat(filepath.Join(config.Dir(), file)); err == nil {
				continue
			}
		}
		out = append(out, kv)
	}
	return out
}

func answersPage() string {
	if p := os.Getenv("AIVOICEBUS_ANSWERS"); p != "" {
		return p
	}
	return person.PageDefault
}

// Listen is `aivoicebus question-hook --listen`.
func Listen(ctx context.Context) {
	if os.MkdirAll(endedDir(), 0o700) != nil {
		return
	}
	unlock, ok := config.Lock(endedPath(".listen.lock"), 0)
	if !ok {
		return // one runs
	}
	c, err := client.FromEnv()
	if err != nil {
		unlock()
		return
	}
	c.Warn, c.Silent = io.Discard, true
	l := listener{b: mailbox{c: c, me: msg.HostOf(identity.Me()) + endedInbox, page: answersPage()}, told: map[string]string{}, busy: time.Now()}
	if b, err := os.ReadFile(endedPath("told")); err == nil {
		_ = json.Unmarshal(b, &l.told)
	}
	built := programTime()
	looked := time.Now()
	for ctx.Err() == nil {
		if !programTime().Equal(built) {
			unlock()
			startListener() // the new one
			return
		}
		if looked = time.Now(); !l.turn(looked) {
			break
		}
		wait := EndedPoll
		if time.Now().Before(l.fast) {
			wait = min(wait, EndedFastPoll)
		}
		select {
		case <-ctx.Done():
		case <-time.After(wait):
		}
	}
	unlock()
	for _, n := range shownQuestions() {
		if !n.At.Before(looked) && ctx.Err() == nil {
			startListener()
			return
		}
	}
	for _, s := range endedSessions() {
		if e := loadEnded(s); e != nil && !e.Attached.Before(looked) && ctx.Err() == nil {
			startListener() // its hook came after the last look, and saw this one still run
			return
		}
	}
}

type listener struct {
	b    mailbox
	told map[string]string // what the page was last told of each question, by id
	fast time.Time         // until when the person is signed in on the page
	busy time.Time         // when a question was last open
	said pageSaid          // what the page said of itself, and when it was read
	says bool
	read time.Time
}

func endedSessions() (out []string) {
	fs, _ := filepath.Glob(endedPath("*.json"))
	for _, f := range fs {
		out = append(out, strings.TrimSuffix(filepath.Base(f), ".json"))
	}
	return out
}

func (l *listener) outcome(id string, o person.Outcome) bool {
	o.ID = id
	return l.b.tell("", person.WireOutcome, o) == nil
}

// away reports whether the page says that nobody looks at it. A page that does not say is offered everything.
func (l *listener) away(now time.Time) bool {
	if now.Sub(l.read) >= EndedPageRead {
		l.said, l.says = readPage(l.b.c, l.b.page)
		l.read = now
	}
	return l.says && !l.said.here
}

// offer tells the page of a question, or that its session can no longer (or again) be reached, once, and only while
// somebody is there to see it.
func (l *listener) offer(e *ended, reachable bool, now time.Time) {
	state := "awake"
	if !reachable {
		state = "asleep"
	}
	if l.told[e.Q.ID] != state && !l.away(now) && l.b.tell("", person.WireEnded, person.Ended{Question: e.Q, Asleep: !reachable}) == nil {
		l.told[e.Q.ID] = state
	}
}

// turn is one look at everything; it reports whether anything is left to listen for.
func (l *listener) turn(now time.Time) bool {
	before, _ := json.Marshal(l.told)
	open := map[string]string{} // session by question
	for _, s := range endedSessions() {
		if id := l.look(s, now); id != "" {
			open[id] = s
		}
	}
	given, _ := filepath.Glob(endedPath("*.given")) // what the question tool's hook did with an answer
	for _, f := range given {
		var o person.Outcome
		if b, err := os.ReadFile(f); err == nil && json.Unmarshal(b, &o) == nil && l.told[o.ID] != "" {
			if !l.outcome(o.ID, o) {
				open[o.ID] = "" // told at the next look
				continue
			}
			if delete(open, o.ID); o.State == person.Delivered {
				delete(l.told, o.ID)
			}
		}
		_ = os.Remove(f)
	}
	for id := range l.told {
		if _, is := open[id]; !is && l.outcome(id, person.Outcome{State: person.Closed}) { // the session went on
			delete(l.told, id)
		}
	}
	if len(open) > 0 {
		ms, _ := l.b.read()
		for _, m := range ms {
			switch person.WireKind(m.Body) {
			case person.WireSignIn:
				var s person.SignIn
				if person.Unwire(m.Body, &s) == nil {
					_, err := person.JudgeSignIn(s, now)
					if err == nil {
						l.fast = time.Unix(s.Exp, 0)
					}
					l.b.unknown(m, err)
				}
			case person.WireAnswer:
				l.answer(m, open, now)
			}
		}
	}
	if after, _ := json.Marshal(l.told); !bytes.Equal(before, after) {
		_ = writeEnded("told", l.told)
	}
	left := l.shownLeft(now)
	if len(open) > 0 || left > 0 {
		l.busy = now
	}
	return now.Sub(l.busy) < time.Minute && len(l.told) > 0 || len(open) > 0 || left > 0 // a page that cannot be told is told by the next listener
}

// look brings one session's question forward and returns its id while it is open.
func (l *listener) look(session string, now time.Time) string {
	e := loadEnded(session)
	if e == nil {
		return ""
	}
	drop := func() string {
		_ = editEnded(session, func(x *ended) *ended {
			if x != nil && x.Q.ID == e.Q.ID {
				return nil
			}
			return x
		})
		return ""
	}
	settle := func(o person.Outcome) string {
		if !l.outcome(e.Q.ID, o) {
			return e.Q.ID // told at the next look
		}
		if o.State == person.Delivered {
			delete(l.told, e.Q.ID) // after a refusal the page is told too that the question is closed
		}
		return drop()
	}
	if !agentRuns(e.Agent) {
		ring(e.bell(), "") // the agent is gone and its waiter was left behind
	}
	reachable := e.reachable() || e.Rung.IsZero() && now.Sub(e.Attached) < endedAttach && agentRuns(e.Agent) // its hook may still be starting
	switch {
	case !e.Rung.IsZero() && now.Sub(e.Rung) > EndedAskAgain:
		return settle(person.Outcome{State: person.Refused, Why: "the session was woken but did not ask its question again: answer it in the app"})
	case !e.Rung.IsZero():
		if l.told[e.Q.ID] != person.Waking && l.outcome(e.Q.ID, person.Outcome{State: person.Waking}) {
			l.told[e.Q.ID] = person.Waking
		}
		return e.Q.ID
	case now.Sub(e.Q.At) > endedTTL || len(e.Answers) == 0 && e.wentOn(): // a kept answer outlasts the word that starts a paused session
		return drop()
	}
	if len(e.Answers) == 0 {
		l.offer(e, reachable, now)
	} else if e.reachable() {
		l.wake(e)
	}
	return e.Q.ID
}

// wake rings for a question whose answer is kept.
func (l *listener) wake(e *ended) bool {
	rung := false
	err := editEnded(e.Q.Session, func(x *ended) *ended {
		if x != nil && x.Q.ID == e.Q.ID && x.Rung.IsZero() && len(x.Answers) > 0 {
			x.Rung, rung = time.Now(), true // first: the session may ask at once
		}
		return x
	})
	if err != nil || !rung {
		return false
	}
	if !ring(e.bell(), bellText(e.Q, false)) {
		_ = editEnded(e.Q.Session, func(x *ended) *ended {
			if x != nil && x.Q.ID == e.Q.ID {
				x.Rung = time.Time{}
			}
			return x
		})
		return false
	}
	if l.outcome(e.Q.ID, person.Outcome{State: person.Waking}) {
		l.told[e.Q.ID] = person.Waking
	}
	return true
}

// answer checks a signed answer and keeps it for its session.
func (l *listener) answer(m msg.Message, open map[string]string, now time.Time) {
	var a person.Answer
	if person.Unwire(m.Body, &a) != nil {
		return
	}
	e := loadEnded(open[a.Question])
	if open[a.Question] == "" || e == nil || e.Q.ID != a.Question || e.wentOn() {
		l.outcome(a.Question, person.Outcome{State: person.Closed})
		return
	}
	if len(e.Answers) > 0 || !e.Rung.IsZero() {
		return // the first one counts
	}
	got, name, err := takeAnswer(m.Body, e.Q)
	if err == nil {
		err = editEnded(e.Q.Session, func(x *ended) *ended {
			if x != nil && x.Q.ID == e.Q.ID {
				x.Answers = got
			}
			return x
		})
	}
	out := person.Outcome{State: person.Kept}
	if err != nil {
		out = person.Outcome{State: person.Refused, Why: err.Error()}
	}
	config.Audit(l.b.me, "person answer", strings.TrimSpace(m.ID+" ended session "+e.Q.Session+" "+name+" "+out.State+" "+out.Why))
	if e = loadEnded(e.Q.Session); err == nil && e != nil && e.reachable() && l.wake(e) {
		return
	}
	l.outcome(a.Question, out)
}
