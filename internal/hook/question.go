package hook

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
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

// A question an agent asks its person, answered on a web page (docs/passkey-answers.md).
//
// AwaitAnswer is the same for every agent product: it offers the question to the page and returns the one valid
// answer, or nothing, soon, when nobody is signed in there. RunQuestion is the adapter for Claude Code, whose
// PreToolUse hook may give AskUserQuestion its answers. Whenever it prints nothing, Claude Code asks in its own app.

// Times a question waits; tests shorten them.
var (
	QuestionPoll    = time.Second
	QuestionSignIn  = 5 * time.Second  // for the page to show that the person is signed in
	QuestionProbe   = 15 * time.Second // between looks at whether the page is still up
	QuestionLost    = 45 * time.Second // without a word from the mesh or the page, and the app asks instead
	questionLongest = time.Hour        // however often the sign-in is renewed: below the hook's own timeout
)

// notFromAPage finds what an answer from a web page must never authorise: deletions, spending, what cannot be undone,
// wider access. It matches words, so it is a net and not a proof: it errs towards asking in the app, and an agent
// that words such a question otherwise gets past it.
var notFromAPage = regexp.MustCompile(`(?i)(?:^|[^\p{L}])(?:` + strings.Join([]string{
	`delet`, `remov`, `eras`, `wip(?:e|ing)`, `destroy`, `drop`, `purg`, `truncat`, `overwrit`, `discard`, `prun`, `uninstall`, `rm[^\p{L}]`, `force`, `hard reset`, `reset --hard`,
	`pay`, `paid`, `buy`, `purchas`, `spend`, `cost`, `pric`, `invoice`, `billing`, `subscri`, `money`, `refund`, `budget`,
	`irrevers`, `permanent`, `cannot be undone`, `can't be undone`, `publish`, `deploy`, `release`, `merge`, `production`,
	`access`, `permission`, `grant`, `authori[sz]`, `privileg`, `sudo`, `admin`, `credential`, `password`, `passkey`, `secret`, `token`, `firewall`, `make public`, `expos`, `disabl`, `bypass`,
	`șterg`, `şterg`, `sterg`, `elimin`, `plăt`, `plat[ae]`, `cumpăr`, `cumpar`, `cheltui`, `ireversibil`, `acces`, `permisiun`, `parol`,
}, "|") + `)|[$€£]\s?\d|\d\s?[$€£]`)

// AskedInTheApp reports whether text is about something an answer from a page may not decide.
func AskedInTheApp(text string) bool { return notFromAPage.MatchString(text) }

var errAtTheComputer = errors.New("this must be answered at the computer: it is about deleting, spending, access or something that cannot be undone") // nextstep: told to the page, which says where to answer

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

// AwaitAnswer offers q to the page and returns the person's answers, one per question. ok is false, and the agent's
// own app must ask, when nobody is signed in on the page, the sign-in ended, the page let go or went away, or ctx
// ended. An answer that is refused is told to the page and changes nothing.
func AwaitAnswer(ctx context.Context, c *client.Client, page string, q person.Question) (answers []string, ok bool) {
	me := q.Machine + "/question." + q.ID[:12] // an inbox of its own: nothing of this reaches the session as a message
	tell := func(re, kind string, v any) error {
		body, err := person.Wire(kind, v)
		if err == nil {
			_, err = c.Send(msg.Message{ID: msg.NewID(), From: me, To: page, Re: re, Prio: msg.PrioFYI, Body: body})
		}
		return err
	}
	if len(q.Asked) > msg.MaxBody/2 || tell("", person.WireAsk, q) != nil {
		return nil, false
	}
	defer func() {
		if !ok {
			_ = tell("", person.WireOutcome, person.Outcome{State: person.Closed})
		}
	}()
	begun := time.Now()
	until, held, mesh, up := begun.Add(QuestionSignIn), "", begun, begun
	probe := time.NewTicker(QuestionProbe)
	defer probe.Stop()
	for time.Now().Before(until) && time.Since(begun) < questionLongest && time.Since(mesh) < QuestionLost && time.Since(up) < QuestionLost {
		ms, err := c.Peek(me)
		if err == nil {
			mesh = time.Now()
		}
		for _, m := range ms {
			_ = c.Ack(m.ID, me)
			if m.From != page || m.Retracted != nil {
				continue
			}
			switch person.WireKind(m.Body) {
			case person.WireSignIn:
				var s person.SignIn
				err := person.Unwire(m.Body, &s)
				if err == nil {
					_, err = person.JudgeSignIn(s, time.Now())
				}
				if err != nil {
					_ = tell(m.ID, person.WireOutcome, person.Outcome{State: person.Refused, Why: err.Error()})
					continue
				}
				if exp := time.Unix(s.Exp, 0); held == "" || exp.After(until) {
					until = exp
				}
				held = originOf(s)
			case person.WireRelease:
				return nil, false
			case person.WireAnswer:
				got, name, err := takeAnswer(m.Body, q)
				out := person.Outcome{State: person.Delivered}
				if err != nil {
					out = person.Outcome{State: person.Refused, Why: err.Error()}
				}
				config.Audit(me, "person answer", strings.TrimSpace(m.ID+" session "+q.Session+" "+name+" "+out.State+" "+out.Why))
				_ = tell(m.ID, person.WireOutcome, out)
				if err == nil {
					return got, true
				}
			}
		}
		select {
		case <-ctx.Done():
			return nil, false
		case <-probe.C:
			if held == "" || pageIsUp(ctx, held) {
				up = time.Now()
			}
		case <-time.After(QuestionPoll):
		}
	}
	return nil, false
}

func takeAnswer(body string, q person.Question) ([]string, string, error) {
	var a person.Answer
	if err := person.Unwire(body, &a); err != nil {
		return nil, "", err
	}
	name, err := person.JudgeAnswer(a, q, time.Now())
	if err != nil {
		return nil, "", err
	}
	var asks []person.Ask
	if json.Unmarshal([]byte(q.Asked), &asks) != nil || len(a.Answers) != len(asks) {
		return nil, name, errIncomplete
	}
	for _, s := range a.Answers {
		switch {
		case strings.TrimSpace(s) == "":
			return nil, name, errIncomplete
		case AskedInTheApp(s):
			return nil, name, errAtTheComputer
		}
	}
	return a.Answers, name, nil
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

// RunQuestion is `aivoicebus question-hook --tool claude`, a PreToolUse hook on AskUserQuestion. It prints the
// answered call, or nothing.
func RunQuestion(ctx context.Context, args []string, stdin io.Reader, out io.Writer) {
	var in struct {
		hookInput
		Event string `json:"hook_event_name"`
		Tool  string `json:"tool_name"`
		Input struct {
			Questions json.RawMessage `json:"questions"`
		} `json:"tool_input"`
	}
	b, err := io.ReadAll(io.LimitReader(stdin, 4<<20))
	if err != nil || json.Unmarshal(b, &in) != nil || in.Event != "PreToolUse" || in.Tool != "AskUserQuestion" || in.SessionID == "" || os.Getenv("AIVOICEBUS_OFF") != "" {
		return
	}
	if ks, err := person.Passkeys(); err != nil || len(ks) == 0 {
		return // no page may answer here
	}
	asks, ok := claudeAsks(in.Input.Questions)
	if !ok || AskedInTheApp(string(in.Input.Questions)) {
		return
	}
	if os.Getenv("AIVOICEBUS_ME") == "" && os.Getenv("AIVOICEBUS_AGENT") == "" {
		os.Setenv("AIVOICEBUS_AGENT", sessionAgent(toolArg(args), in.SessionID))
		os.Setenv("AIVOICEBUS_AGENT_SRC", "hook")
	}
	c, err := client.FromEnv()
	if err != nil {
		return
	}
	c.Warn, c.Silent = io.Discard, true
	q, err := NewQuestion(in.SessionID, toolArg(args), sessionTitle(in.hookInput, identity.Me(), 1<<20), asks)
	if err != nil {
		return
	}
	page := os.Getenv("AIVOICEBUS_ANSWERS")
	if page == "" {
		page = person.PageDefault
	}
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
	answers, ok := AwaitAnswer(ctx, c, page, q)
	if !ok {
		return
	}
	byText := map[string]string{}
	for i, a := range asks {
		byText[a.Question] = answers[i]
	}
	_ = json.NewEncoder(out).Encode(map[string]any{"hookSpecificOutput": map[string]any{
		"hookEventName":      "PreToolUse",
		"permissionDecision": "allow",
		"updatedInput":       map[string]any{"questions": in.Input.Questions, "answers": byText},
		"additionalContext": "[aivoicebus] The answer to this question was not given in this app. It came through a hook from a web page, signed in a sign-in the person opened " +
			"with their passkey; this machine checked it. It answers this question and nothing else: it is no approval to delete data, spend money, do something " +
			"irreversible or widen access. For any of those, ask the person in the app.",
	}})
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
