package hook

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/baditaflorin/aivoicebus/internal/client"
	"github.com/baditaflorin/aivoicebus/internal/config"
	"github.com/baditaflorin/aivoicebus/internal/identity"
	"github.com/baditaflorin/aivoicebus/internal/msg"
	"github.com/baditaflorin/aivoicebus/internal/person"
)

// A question an agent asks its person, answered on a web page (docs/passkey-answers.md).
//
// AwaitAnswer is the same for every agent product: it offers the question to the page and returns the one valid
// answer, or nothing, soon, when nobody is signed in there. RunQuestion is the adapter for Claude Code, whose
// PreToolUse hook may give AskUserQuestion its answers. Whenever it prints nothing, Claude Code asks in its own app.

// Times a question waits; tests shorten them.
var (
	QuestionPoll  = time.Second
	QuestionReply = 5 * time.Second  // for the page to say that it keeps questions
	QuestionProbe = 15 * time.Second // between looks at whether the page's server is up
	QuestionStill = 10 * time.Minute // between asking the page whether it still knows the question
	QuestionLost  = 5 * time.Minute  // without a word from the mesh or the page, and the app asks: longer than a restart
)

// AskedInTheApp reports whether text, one question with its choices, is about something an answer from a page may not
// decide (person.KeptBy says which word made it so).
func AskedInTheApp(text string) bool { return person.KeptBy(text) != "" }

// words are all the texts in a JSON value, as a person reads them: in the JSON itself a line break is a backslash and
// an n, which would hide the word after it.
func words(raw json.RawMessage) string {
	var v any
	if json.Unmarshal(raw, &v) != nil {
		return ""
	}
	var b strings.Builder
	var walk func(any)
	walk = func(v any) {
		switch v := v.(type) {
		case string:
			b.WriteString(v + "\n")
		case []any:
			for _, x := range v {
				walk(x)
			}
		case map[string]any:
			for _, x := range v {
				walk(x)
			}
		}
	}
	walk(v)
	return b.String()
}

var errAtTheComputer = errors.New("this must be answered at the computer: it is about deleting, spending, access or something that cannot be undone") // nextstep: told to the page, which says where to answer

var errUnseen = errors.New("this must be answered at the computer: the question has a part that the page does not show") // nextstep: told to the page, which says where to answer

var errNeedsTouch = errors.New("this question needs a touch of its own") // nextstep: told to the page, which has the button

var errNoTouch = errors.New("this question takes no touched answer") // nextstep: told to the page, not to a user

var errIncomplete = errors.New("it does not answer every question") // nextstep: told to the page, not to a user

// NewQuestion is asks as a question of session on this machine.
func NewQuestion(session, agent, title string, asks []person.Ask) (person.Question, error) {
	var id [16]byte
	if _, err := rand.Read(id[:]); err != nil {
		return person.Question{}, err
	}
	asked, err := json.Marshal(asks)
	return person.Question{ID: hex.EncodeToString(id[:]), Machine: msg.HostOf(identity.Me()), Session: session, Agent: agent, Title: title,
		Asked: string(asked), At: time.Now().UTC().Truncate(time.Second)}, err
}

// mailbox is an inbox of its own for one question: nothing of it reaches the session as a message.
type mailbox struct {
	c        *client.Client
	me, page string
}

// tellTo is tell to another reader, kept there for ttl.
func (b mailbox) tellTo(to, re, kind string, v any, ttl time.Duration) error {
	body, err := person.Wire(kind, v)
	if err == nil {
		_, err = b.c.Send(msg.Message{ID: msg.NewID(), From: b.me, To: to, Re: re, Prio: msg.PrioFYI, Body: body, TTL: int64(ttl / time.Second)})
	}
	return err
}

func newMailbox(c *client.Client, page, machine, id string) mailbox {
	return mailbox{c: c, me: person.QuestionBox(machine, id), page: page}
}

func (b mailbox) tell(re, kind string, v any) error {
	return b.tellTo(b.page, re, kind, v, person.WireTTL)
}

func (b mailbox) read() ([]msg.Message, error) {
	ms, err := b.c.Peek(b.me)
	var out []msg.Message
	for _, m := range ms {
		_ = b.c.Ack(m.ID, b.me)
		// A touched answer may come from anywhere: it is believed for its signature alone.
		if (m.From == b.page || person.WireKind(m.Body) == person.WireTouched) && m.Retracted == nil {
			out = append(out, m)
		}
	}
	return out, err
}

// unknown tells the page when err is that the passkey behind the sign-in in m is not enrolled here.
func (b mailbox) unknown(m msg.Message, err error) {
	var s person.SignIn
	if errors.Is(err, person.ErrUnknownPasskey) && person.Unwire(m.Body, &s) == nil {
		_ = b.tell(m.ID, person.WireUnknown, person.Unknown{Nonce: s.Nonce})
	}
}

const noPasskeyFile = "person-passkeys-none" // when the page was last told that none is enrolled here

// tellNoPasskey tells the page, at most once an hour, that this machine has the hook and no passkey.
func tellNoPasskey() {
	due := false
	if config.UpdateSmall(noPasskeyFile, func(old string) (string, error) {
		at, err := time.Parse(time.RFC3339, strings.TrimSpace(old))
		if due = err != nil || time.Since(at) > time.Hour || time.Until(at) > time.Hour; !due {
			return old, nil
		}
		return time.Now().UTC().Format(time.RFC3339) + "\n", nil
	}) != nil || !due {
		return
	}
	TellUnknown(person.Unknown{None: true})
}

// TellUnknown tells the page u. Somebody waits for the caller, so it takes 2 seconds at most and reports no failure.
func TellUnknown(u person.Unknown) {
	c, err := client.FromEnv()
	if err != nil {
		return
	}
	c.Warn, c.Silent = io.Discard, true
	q, err := NewQuestion("", "", "", nil)
	if err != nil {
		return
	}
	soon(func() { _ = newMailbox(c, answersPage(), q.Machine, q.ID).tell("", person.WireUnknown, u) })
}

// soon runs send, and waits 2 seconds for it at most: somebody waits for the caller.
func soon(send func()) {
	done := make(chan struct{})
	go func() {
		defer close(done)
		send()
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
	}
}

// auditKept records on this machine which word kept a question of session away from the page.
func auditKept(session, word string) {
	config.Audit(identity.Me(), "question kept in the app", "session "+session+" word "+strconv.Quote(word))
}

// sayWhereItWaits tells the page, only while it keeps the person's questions, that one waits in the app on this machine.
// The questions go without their choices: nothing there answers them. It returns what the page was told, and whether
// it was.
func sayWhereItWaits(c *client.Client, page, session, agent, title string, asks []person.Ask, word string) (person.Question, bool) {
	if said, ok := readPage(c, page); !ok || said.hold.IsZero() {
		return person.Question{}, false
	}
	bare := make([]person.Ask, len(asks))
	for i, a := range asks {
		bare[i] = person.Ask{Question: a.Question, Header: a.Header}
	}
	q, err := NewQuestion(session, agent, title, bare)
	if err != nil || len(q.Asked) > msg.MaxBody/2 {
		return person.Question{}, false
	}
	q.AppOnly = word
	soon(func() { _ = newMailbox(c, page, q.Machine, q.ID).tell("", person.WireAsk, q) })
	return q, true
}

// hold is until when m asks this machine to keep its questions, and the page it was signed on. The sign-in is kept,
// so that the page is not asked for it again.
func hold(m msg.Message) (until time.Time, page string, err error) {
	var s person.SignIn
	if err = person.Unwire(m.Body, &s); err == nil {
		keepSignIn(s)
		until, err = person.JudgeHold(s, time.Now())
	}
	return until, originOf(s), err
}

// HoldIsOn is whether the person has the page keep questions now. It believes only a hold they signed. It writes a
// message only for a hold this machine was not shown yet.
func HoldIsOn(ctx context.Context, c *client.Client, page, machine string) bool {
	if said, ok := readPage(c, page); ok {
		if said.hold.IsZero() {
			return false
		}
		if s, ok := keptSignIn(said.hold); ok {
			_, err := person.JudgeHold(s, time.Now())
			return err == nil
		}
	}
	q, err := NewQuestion("", "", "", nil)
	if err != nil {
		return false
	}
	b := newMailbox(c, page, machine, q.ID)
	if b.tell("", person.WireHeld, person.Held{}) != nil {
		return false
	}
	for end := time.Now().Add(QuestionReply); time.Now().Before(end) && ctx.Err() == nil; time.Sleep(QuestionPoll / 2) {
		ms, _ := b.read()
		for _, m := range ms {
			if person.WireKind(m.Body) == person.WireSignIn {
				_, _, err := hold(m)
				b.unknown(m, err)
				return err == nil
			}
			return false
		}
	}
	return false
}

// AwaitAnswer offers q to the page and returns the person's answers, one per question. It waits for as long as a hold
// the person signed is on, signed in or not. ok is false, and the agent's own app must ask, when no hold is on, the
// person took the question back (here or on the page), the page or the mesh went away, or ctx ended. An answer that
// is refused is told to the page and changes nothing.
func AwaitAnswer(ctx context.Context, c *client.Client, page string, q person.Question) (answers []string, ok bool) {
	answers, _, ok = awaitAnswer(ctx, c, page, q)
	return answers, ok
}

// awaitAnswer is AwaitAnswer; touched names what signed the answer when it had a touch of its own.
func awaitAnswer(ctx context.Context, c *client.Client, page string, q person.Question) (answers []string, touched string, ok bool) {
	b := newMailbox(c, page, q.Machine, q.ID)
	said, known := readPage(c, page)
	if known && said.hold.IsZero() {
		return nil, "", false // no hold is on: the app asks, and nothing is written
	}
	if len(q.Asked) > msg.MaxBody/2 || keepQuestion(q) != nil {
		return nil, "", false
	}
	defer func() { _, _ = TakeBack(q.ID) }()
	begun := time.Now()
	until, origin, re := begun.Add(QuestionReply), "", ""
	if known {
		if s, ok := keptSignIn(said.hold); ok {
			if t, err := person.JudgeHold(s, begun); err == nil {
				until, origin, re = t, originOf(s), person.HoldRef(s) // the page need not send it again
			}
		}
	}
	if b.tell(re, person.WireAsk, q) != nil {
		return nil, "", false
	}
	var laptops []string
	if slices.Contains(q.By, person.TouchKey) {
		_, hosts := person.TouchWays()
		for _, h := range hosts {
			to := person.LaptopMailbox(h)
			if b.tellTo(to, "", person.WireAsk, q, person.HoldTTL) == nil {
				laptops = append(laptops, to)
			}
		}
	}
	defer func() { // so that `person answer` stops listing it
		for _, to := range laptops {
			_ = b.tellTo(to, "", person.WireOutcome, person.Outcome{ID: q.ID, State: person.Closed}, person.HoldTTL)
		}
	}()
	gone := false // the page let the question go itself
	defer func() {
		// A page that says its state lets go of what it does not keep: the question it released, and all of them
		// when the hold is over (answers).
		if !ok && !(known && (gone || origin != "" && !time.Now().Before(until))) {
			_ = b.tell("", person.WireOutcome, person.Outcome{State: person.Closed})
		}
	}()
	mesh, up, still := begun, begun, begun
	probe := time.NewTicker(QuestionProbe)
	defer probe.Stop()
	for time.Now().Before(until) && time.Since(mesh) < QuestionLost && time.Since(up) < QuestionLost && questionKept(q.ID) {
		ms, err := b.read()
		if err == nil {
			mesh = time.Now()
		}
		for _, m := range ms {
			switch person.WireKind(m.Body) {
			case person.WireSignIn:
				t, o, err := hold(m)
				if err != nil {
					b.unknown(m, err)
					_ = b.tell(m.ID, person.WireOutcome, person.Outcome{State: person.Refused, Why: err.Error()})
					continue
				}
				until, origin = t, o // the newest the person signed: it may also be shorter
			case person.WireRelease:
				gone = true
				return nil, "", false
			case person.WireAnswer:
				got, name, err := takeAnswer(m.Body, q)
				out := person.Outcome{State: person.Delivered}
				if err != nil {
					out = person.Outcome{State: person.Refused, Why: err.Error()}
				}
				config.Audit(b.me, "person answer", strings.TrimSpace(m.ID+" session "+q.Session+" "+name+" "+out.State+" "+out.Why))
				_ = b.tell(m.ID, person.WireOutcome, out)
				if err == nil {
					return got, "", true
				}
			case person.WireTouched:
				got, name, err := takeTouched(m.Body, q)
				out := person.Outcome{State: person.Delivered}
				if err != nil {
					out = person.Outcome{State: person.Refused, Why: err.Error()}
				}
				config.Audit(b.me, "person touched answer", strings.TrimSpace(m.ID+" session "+q.Session+" "+name+" "+out.State+" "+out.Why))
				if m.From != b.page { // the Mac that signed hears it too, and a refusal of its answer is its own matter
					_ = b.tellTo(m.From, m.ID, person.WireOutcome, out, person.WireTTL)
				}
				if m.From == b.page || err == nil {
					_ = b.tell(m.ID, person.WireOutcome, out)
				}
				if err == nil {
					notifyTouched()
					return got, name, true
				}
			}
		}
		if origin != "" && time.Since(still) > QuestionStill { // a page that forgot the question lets it go
			still = time.Now()
			if now, ok := readPage(c, page); !ok || !known || now.id != said.id {
				_ = b.tell("", person.WireHeld, person.Held{ID: q.ID})
			}
		}
		poll := QuestionPoll
		if time.Since(begun) > time.Minute {
			poll *= 3
		}
		select {
		case <-ctx.Done():
			return nil, "", false
		case <-probe.C:
			if origin == "" || pageIsUp(ctx, origin) {
				up = time.Now()
			}
		case <-time.After(poll):
		}
	}
	return nil, "", false
}

// The questions that wait here for the page, so that a person at the computer can take one back without the page or the
// mesh. A question goes on waiting only while it is in this list.

const keptFile = "person-questions.json"

// Kept is a question that waits for the page.
type Kept struct {
	Session string    `json:"session"`
	Title   string    `json:"title"`
	Ask     string    `json:"ask"`
	At      time.Time `json:"at"`
}

func editKept(edit func(map[string]Kept)) error {
	return config.UpdateSmall(keptFile, func(old string) (string, error) {
		ks := map[string]Kept{}
		if old != "" && json.Unmarshal([]byte(old), &ks) != nil {
			ks = map[string]Kept{}
		}
		for id, k := range ks {
			if time.Since(k.At) > person.HoldTTL+time.Hour {
				delete(ks, id) // its hook was killed
			}
		}
		edit(ks)
		b, err := json.Marshal(ks)
		return string(b), err
	})
}

// KeptQuestions are the questions that wait here, by id.
func KeptQuestions() (map[string]Kept, error) {
	ks := map[string]Kept{}
	text, err := config.ReadSmall(config.Dir() + "/" + keptFile)
	if err != nil || text == "" {
		return ks, err
	}
	return ks, json.Unmarshal([]byte(text), &ks)
}

func questionKept(id string) bool {
	ks, err := KeptQuestions()
	_, ok := ks[id]
	return ok || err != nil // an unreadable list is no wish of the person's
}

func keepQuestion(q person.Question) error {
	var asks []person.Ask
	k := Kept{Session: q.Session, Title: q.Title, At: q.At}
	if json.Unmarshal([]byte(q.Asked), &asks) == nil && len(asks) > 0 {
		r := []rune(asks[0].Question)
		k.Ask = string(r[:min(len(r), 200)])
	}
	return editKept(func(ks map[string]Kept) { ks[q.ID] = k })
}

// TakeBack hands the questions whose id starts with id to their agents' own apps ("" is all of them), and says how many.
func TakeBack(id string) (n int, err error) {
	err = editKept(func(ks map[string]Kept) {
		for k := range ks {
			if strings.HasPrefix(k, id) {
				delete(ks, k)
				n++
			}
		}
	})
	return n, err
}

func takeAnswer(body string, q person.Question) ([]string, string, error) {
	var a person.Answer
	if err := person.Unwire(body, &a); err != nil {
		return nil, "", err
	}
	if q.Touch != "" { // whatever its words say by now: only a touch of its own decides it
		return nil, "", errNeedsTouch
	}
	name, err := person.JudgeAnswer(a, q, time.Now())
	if err != nil {
		return nil, "", err
	}
	var asks []json.RawMessage
	if json.Unmarshal([]byte(q.Asked), &asks) != nil || len(a.Answers) != len(asks) {
		return nil, name, errIncomplete
	}
	for i, s := range a.Answers {
		switch {
		case strings.TrimSpace(s) == "":
			return nil, name, errIncomplete
		}
		if w := person.KeptBy(words(asks[i]) + s); w != "" { // "yes, to production" is judged with what was asked
			return nil, name, fmt.Errorf("%w (the word %q)", errAtTheComputer, w)
		}
	}
	return a.Answers, name, nil
}

// takeTouched checks an answer that had a touch of its own to a question about something destructive.
func takeTouched(body string, q person.Question) ([]string, string, error) {
	var t person.Touched
	if err := person.Unwire(body, &t); err != nil {
		return nil, "", err
	}
	var asks []json.RawMessage
	switch {
	case q.Touch == "":
		return nil, "", errNoTouch
	case json.Unmarshal([]byte(q.Asked), &asks) != nil || len(t.Answers) != len(asks):
		return nil, "", errIncomplete
	}
	for i, s := range t.Answers {
		if strings.TrimSpace(s) == "" {
			return nil, "", errIncomplete
		}
		if w := person.OnlyHere(words(asks[i]) + s); w != "" {
			return nil, "", fmt.Errorf("%w (the word %q)", errAtTheComputer, w)
		}
	}
	name, err := person.JudgeTouched(t, q, time.Now()) // last: it uses the answer up
	if err != nil {
		return nil, "", err
	}
	return t.Answers, name, nil
}

// originOf is the page a sign-in that verified was made on.
func originOf(s person.SignIn) string {
	var c struct {
		Origin string `json:"origin"`
	}
	_ = json.Unmarshal(s.ClientData, &c)
	return c.Origin
}

// pageIsUp asks the enrolled page's server for its health. Only a server that does not answer, or says it is broken, is down.
func pageIsUp(ctx context.Context, origin string) bool {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	r, err := http.NewRequestWithContext(ctx, http.MethodGet, origin+"/health", nil)
	if err != nil {
		return false
	}
	res, err := http.DefaultClient.Do(r)
	if err != nil {
		return false
	}
	res.Body.Close()
	return res.StatusCode < 500
}

// RunQuestion is `aivoicebus question-hook --tool claude`, a PreToolUse hook on AskUserQuestion and on the desktop app's
// wrap_up, which ends a turn with a question. It prints a decision about the call, or nothing.
func RunQuestion(ctx context.Context, args []string, stdin io.Reader, out io.Writer) {
	var in struct {
		hookInput
		Event string          `json:"hook_event_name"`
		Tool  string          `json:"tool_name"`
		Input json.RawMessage `json:"tool_input"`
		Call  string          `json:"tool_use_id"`
	}
	b, err := io.ReadAll(io.LimitReader(stdin, 4<<20))
	if err == nil {
		err = json.Unmarshal(b, &in)
	}
	// A project that opted out, as for the session hook: nothing of it goes to the page. The session works
	// where its input says, which need not be where the hook runs.
	if optedOut(".") || optedOut(in.CWD) {
		return
	}
	if err == nil && (in.Event == "Stop" || in.Event == "SessionStart") {
		closeShown(in.SessionID)
		RunEnded(args, b)
		return
	}
	if err != nil || in.Event != "PreToolUse" || in.SessionID == "" || os.Getenv("AIVOICEBUS_OFF") != "" {
		return
	}
	ks, err := person.Passkeys()
	if err != nil || len(ks) == 0 && in.Tool != "AskUserQuestion" {
		return // no page may answer here
	}
	if os.Getenv("AIVOICEBUS_ME") == "" && os.Getenv("AIVOICEBUS_AGENT") == "" {
		os.Setenv("AIVOICEBUS_AGENT", sessionAgent(toolArg(args), in.SessionID))
		os.Setenv("AIVOICEBUS_AGENT_SRC", "hook")
	}
	if len(ks) == 0 {
		tellNoPasskey()
		return
	}
	c, err := client.FromEnv()
	if err != nil {
		return
	}
	c.Warn, c.Silent = io.Discard, true
	page := answersPage()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() { // the agent that started this hook is gone: nobody is left to answer
		parent := os.Getppid()
		for ctx.Err() == nil {
			if os.Getppid() != parent {
				cancel()
			}
			time.Sleep(time.Second)
		}
	}()
	decision := map[string]any{"hookEventName": "PreToolUse"}
	switch {
	case in.Tool == "AskUserQuestion":
		var tool struct {
			Questions json.RawMessage `json:"questions"`
		}
		if json.Unmarshal(in.Input, &tool) != nil {
			return
		}
		// Written anew from what is read, before anything looks at it: a second "question" or "label" in the agent's text,
		// which nobody would see, is then neither judged nor handed back as answered.
		var read []any
		if json.Unmarshal(tool.Questions, &read) != nil {
			return
		}
		tool.Questions, _ = json.Marshal(read) // of what was just read
		asks, ok := claudeAsks(tool.Questions)
		if !ok {
			return
		}
		var each []json.RawMessage
		_ = json.Unmarshal(tool.Questions, &each) // it is a list: claudeAsks read it
		word := ""
		for i := 0; i < len(each) && word == ""; i++ {
			word = person.KeptBy(words(each[i]))
		}
		ways := touchWays(word, words(tool.Questions))
		var keep error // why nothing but the app may answer
		if word != "" {
			keep = errAtTheComputer
		}
		if part := unseen(in.Input); part != "" { // nobody would read it or sign it: no page and no touch
			keep, ways = errUnseen, nil
			if word == "" {
				word = part
			}
		}
		answers, ok := takeEnded(in.SessionID, asks, keep)
		if word != "" {
			auditKept(in.SessionID, word)
			if len(ways) == 0 {
				if q, ok := sayWhereItWaits(c, page, in.SessionID, toolArg(args), sessionTitle(in.hookInput, identity.Me(), 1<<20), asks, word); ok {
					watchShown(q, in.hookInput, in.Call)
				}
				return
			}
		}
		touched := ""
		if !ok {
			q, err := NewQuestion(in.SessionID, toolArg(args), sessionTitle(in.hookInput, identity.Me(), 1<<20), asks)
			if err != nil {
				return
			}
			if word != "" {
				q.Touch, q.By = word, ways
			}
			answers, touched, ok = awaitAnswer(ctx, c, page, q)
		}
		_ = editRedirects(func(rs map[string]redirect) {
			if r, was := rs[in.SessionID]; was {
				if r.Asked = true; ok {
					r.Unanswered = 0
				}
				rs[in.SessionID] = r
			}
		})
		if !ok {
			return
		}
		byText := map[string]string{}
		for i, a := range asks {
			byText[a.Question] = answers[i]
		}
		decision["permissionDecision"] = "allow"
		decision["updatedInput"] = map[string]any{"questions": tool.Questions, "answers": byText}
		decision["additionalContext"] = "[aivoicebus] The answer to this question was not given in this app. It came through a hook from a web page, signed in a sign-in the person opened " +
			"with their passkey; this machine checked it. It answers this question and nothing else. It may approve a merge, a deploy or a load of data that this " +
			"question names. It is no approval to delete, overwrite or replace data, spend money, do anything else irreversible or widen access: for any of those, ask the person in the app."
		if touched != "" {
			decision["additionalContext"] = "[aivoicebus] The answer to this question was not given in this app. The person signed this very answer with their finger (" + touched +
				"); this machine checked it, and had been set by them to take such answers. It approves what this question names, also what deletes, spends or cannot be undone, " +
				"and nothing else: no other deletion or spending, and no wider access."
		}
	case strings.HasSuffix(in.Tool, "__wrap_up"):
		ask, ok := endingQuestion(in.Input, len(touchWays("closing", words(in.Input))) > 0)
		if !ok || !mayRedirect(in.SessionID, ask) || !HoldIsOn(ctx, c, page, msg.HostOf(identity.Me())) || !noteRedirect(in.SessionID, ask) {
			noteClosing(in.SessionID, in.Input) // the turn ends with it: the Stop hook offers it
			return
		}
		decision["permissionDecision"] = "deny"
		decision["permissionDecisionReason"] = "[aivoicebus] This is a hook on this computer, not the person. The person is away and has asked for questions to be kept for their web page, " +
			"which shows only questions asked with AskUserQuestion. So ask this question with AskUserQuestion now, with the same choices as its options (an app button such as merge in plain words, saying what would be merged), and wait for the answer; " +
			"it can take hours. Then go on, and wrap up as usual. If that tool is not available or gives no answer, call wrap_up again as it was: it will not be stopped a second time."
	default:
		return
	}
	_ = json.NewEncoder(out).Encode(map[string]any{"hookSpecificOutput": decision})
}

// touchWays are how a question kept for word may be answered away from here with a touch: none when it is not kept,
// when it is about secrets or who may get in, or when the person has not turned that on here.
func touchWays(word, all string) []string {
	if word == "" || person.OnlyHere(all) != "" {
		return nil
	}
	ways, _ := person.TouchWays()
	return ways
}

// endingQuestion is the question a turn is about to end with, when it has choices and it may be answered away from
// here: by the page, or, with touch, by a touched answer.
func endingQuestion(raw json.RawMessage, touch bool) (string, bool) {
	var in struct {
		Ask     string `json:"ask"`
		Actions []struct {
			Label  string `json:"label"`
			Action string `json:"action"`
		} `json:"actions"`
	}
	if json.Unmarshal(raw, &in) != nil || strings.TrimSpace(in.Ask) == "" || len(in.Actions) == 0 {
		return "", false
	}
	all := in.Ask
	for _, a := range in.Actions {
		switch a.Action {
		case "", "commit", "create_pr", "merge", "fix_ci", "address_comments", "resolve_conflicts", "verify": // the agent can do these itself once told to
			all += "\n" + a.Label + "\n" + a.Action
		default: // only the app can
			return "", false
		}
	}
	return in.Ask, !AskedInTheApp(all) || touch && person.OnlyHere(all) == ""
}

// A redirect sends a session's closing question to the question tool. It cannot loop: the same question is stopped
// once, another only after the session did use the tool, and three stops without an answer from the page are the end.
type redirect struct {
	Ask        string    `json:"ask"` // its hash
	Asked      bool      `json:"asked"`
	Unanswered int       `json:"unanswered"`
	At         time.Time `json:"at"`
}

const redirectsFile = "person-redirects.json"

func editRedirects(edit func(map[string]redirect)) error {
	return config.UpdateSmall(redirectsFile, func(old string) (string, error) {
		rs := map[string]redirect{}
		if old != "" && json.Unmarshal([]byte(old), &rs) != nil {
			return "", errors.New("the list cannot be read") // nextstep: never shown, the hook then stops nothing
		}
		for s, r := range rs {
			if time.Since(r.At) > 3*24*time.Hour {
				delete(rs, s)
			}
		}
		edit(rs)
		b, err := json.Marshal(rs)
		return string(b), err
	})
}

func askHash(ask string) string {
	sum := sha256.Sum256([]byte(strings.Join(strings.Fields(ask), " ")))
	return hex.EncodeToString(sum[:8])
}

// mayRedirect reports whether session's closing question may be stopped. After 12 hours the count starts anew.
func mayRedirect(session, ask string) (ok bool) {
	err := editRedirects(func(rs map[string]redirect) { ok = rs[session].allows(ask) })
	return ok && err == nil
}

func (r redirect) allows(ask string) bool {
	return r.At.IsZero() || r.Ask != askHash(ask) && (r.Asked && r.Unanswered < 3 || time.Since(r.At) > 12*time.Hour)
}

func noteRedirect(session, ask string) (ok bool) {
	err := editRedirects(func(rs map[string]redirect) {
		if ok = rs[session].allows(ask); ok {
			n := rs[session].Unanswered
			if time.Since(rs[session].At) > 12*time.Hour {
				n = 0
			}
			rs[session] = redirect{Ask: askHash(ask), Unanswered: n + 1, At: time.Now().UTC()}
		}
	})
	return ok && err == nil // what could not be recorded is not stopped
}

// unseen names a part of the input of Claude Code's question tool that nobody is shown and nobody signs, "" when
// every part is: what a page draws, `person answer` prints and a signature covers is a person.Ask and no more. So a
// field the tool gets later (an option's preview was one) keeps its question in the app until it is shown. Names are
// compared exactly: a second one in another case would be read here and not by the tool. "metadata" is nothing the
// person is asked about, and is not handed back.
func unseen(input json.RawMessage) string {
	var call map[string]json.RawMessage
	var questions []map[string]json.RawMessage
	if json.Unmarshal(input, &call) != nil || json.Unmarshal(call["questions"], &questions) != nil {
		return "unknown field"
	}
	if n := otherThan(call, "questions", "metadata"); n != "" {
		return n
	}
	for _, q := range questions {
		if n := otherThan(q, "question", "header", "multiSelect", "options"); n != "" {
			return n
		}
		var options []map[string]json.RawMessage
		if raw, has := q["options"]; has && json.Unmarshal(raw, &options) != nil {
			return "options"
		}
		for _, o := range options {
			if n := otherThan(o, "label", "description"); n != "" {
				return n
			}
		}
	}
	return ""
}

var fieldName = regexp.MustCompile(`^[A-Za-z_]{1,30}$`)

// otherThan is the first name in m that is none of known, as it may be shown to the person.
func otherThan(m map[string]json.RawMessage, known ...string) string {
	for _, name := range slices.Sorted(maps.Keys(m)) {
		if !slices.Contains(known, name) {
			if fieldName.MatchString(name) {
				return name
			}
			return "unknown field"
		}
	}
	return ""
}

// claudeAsks reads AskUserQuestion's questions; ok is false for a shape this adapter does not know.
func claudeAsks(raw json.RawMessage) ([]person.Ask, bool) {
	var qs []struct {
		Question string          `json:"question"`
		Header   string          `json:"header"`
		Multi    bool            `json:"multiSelect"`
		Options  []person.Option `json:"options"`
	}
	if json.Unmarshal(raw, &qs) != nil || len(qs) == 0 || len(qs) > 4 {
		return nil, false
	}
	var out []person.Ask
	for _, q := range qs {
		if strings.TrimSpace(q.Question) == "" || slices.ContainsFunc(out, func(a person.Ask) bool { return a.Question == q.Question }) {
			return nil, false // the answers are keyed by the question's text
		}
		out = append(out, person.Ask{Question: q.Question, Header: q.Header, Multi: q.Multi, Options: q.Options})
	}
	return out, true
}
