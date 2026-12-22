package hook

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/baditaflorin/aivoicebus/internal/client"
	"github.com/baditaflorin/aivoicebus/internal/config"
	"github.com/baditaflorin/aivoicebus/internal/identity"
	"github.com/baditaflorin/aivoicebus/internal/msg"
	"github.com/baditaflorin/aivoicebus/internal/person"
	"github.com/baditaflorin/aivoicebus/internal/view"
)

// Answers the person signed with a passkey on a web page (person.Answer), handed to the session that asked.
//
// Everything but the last step is the same for every agent product: a turn ends (BeginTurn), its question is
// kept on this machine, AwaitAnswer returns the one valid answer to it. How the words then reach the agent is
// the product's own hook. For Claude Code that is a Stop hook with asyncRewake: RunAnswer waits in the
// background, prints the answer and exits 2, which wakes the idle session. Claude Code presents such a text as
// a system reminder, not as something the user typed, and RunAnswer says so too.

const (
	turnsFile   = "person-answer-turns.json"
	turnsKeep   = 24 * time.Hour
	questionMax = 600 // runes: the end of the closing message, where the question is
)

// AnswerPoll is how often a waiting session looks for its answer; tests shorten it.
var AnswerPoll = 3 * time.Second

// Turn is a session that ended its turn and waits: what a page may offer an answer to.
type Turn struct {
	Me       string    `json:"me"`
	Session  string    `json:"session"`
	Turn     string    `json:"turn"`
	Question string    `json:"question"`
	At       time.Time `json:"at"`
}

func editTurns(edit func(ts map[string]Turn)) error {
	return config.UpdateSmall(turnsFile, func(old string) (string, error) {
		ts := map[string]Turn{}
		if old != "" && json.Unmarshal([]byte(old), &ts) != nil {
			ts = map[string]Turn{}
		}
		for k, t := range ts {
			if time.Since(t.At) > turnsKeep {
				delete(ts, k)
			}
		}
		edit(ts)
		b, err := json.Marshal(ts)
		return string(b), err
	})
}

// Turns are the sessions on this machine that wait for an answer, by session id.
func Turns() (map[string]Turn, error) {
	text, err := config.ReadSmall(config.Dir() + "/" + turnsFile)
	ts := map[string]Turn{}
	if err != nil || text == "" {
		return ts, err
	}
	return ts, json.Unmarshal([]byte(text), &ts)
}

// BeginTurn records that session me ended a turn with the closing message last. The turn's id is random, so
// an answer to an earlier turn never fits a later one, even with the same words.
func BeginTurn(me, session, last string) (Turn, error) {
	var id [16]byte
	if _, err := rand.Read(id[:]); err != nil {
		return Turn{}, err
	}
	q := []rune(strings.TrimSpace(strings.ToValidUTF8(last, "")))
	if len(q) > questionMax {
		q = q[len(q)-questionMax:]
	}
	t := Turn{Me: me, Session: session, Turn: hex.EncodeToString(id[:]), Question: strings.TrimSpace(string(q)), At: time.Now().UTC()}
	return t, editTurns(func(ts map[string]Turn) { ts[session] = t })
}

// EndTurn forgets that session waits: it was prompted, or got its answer.
func EndTurn(session string) error {
	return editTurns(func(ts map[string]Turn) { delete(ts, session) })
}

// claimTurn ends t if it is still the session's turn, and reports whether it was: a prompt typed in the
// meantime and an answer never both count.
func claimTurn(t Turn) (ok bool) {
	err := editTurns(func(ts map[string]Turn) {
		if ok = ts[t.Session].Turn == t.Turn; ok {
			delete(ts, t.Session)
		}
	})
	return ok && err == nil
}

// AwaitAnswer waits for a valid answer to t and returns the message, ready to show. ok is false when the
// session moved on or ctx ended. An answer that is refused is acknowledged, recorded and reported to its
// sender, and never shown to the session: words that did not verify are no reason to wake an agent.
func AwaitAnswer(ctx context.Context, c *client.Client, t Turn) (m msg.Message, ok bool) {
	for {
		ts, err := Turns()
		if err == nil && ts[t.Session].Turn != t.Turn {
			return msg.Message{}, false
		}
		var ms []msg.Message
		if err == nil { // with an unreadable list nobody knows whether the session moved on: wait
			// A peek: waiting here must not make an idle session look present, nor take the messages
			// the other hooks show it.
			ms, _ = c.Peek(t.Me)
		}
		for _, m := range ms {
			if !person.IsAnswer(m.Body) {
				continue
			}
			a, name, err := person.JudgeAnswer(m, person.Waiting{Me: t.Me, Session: t.Session, Turn: t.Turn, Question: t.Question}, time.Now())
			if err == nil && !claimTurn(t) {
				err = errors.New("the session has moved on since that question") // nextstep: a verdict told to the page that sent it, not to a user
			}
			_ = c.Ack(m.ID, t.Me)
			said := "delivered"
			if err != nil {
				said = "refused: " + err.Error()
			}
			config.Audit(t.Me, "person answer", m.ID+" "+said)
			_, _ = c.Send(msg.Message{ID: msg.NewID(), From: t.Me, To: m.From, Re: m.ID, Prio: msg.PrioFYI, Body: said})
			if err != nil {
				continue
			}
			m.Body, m.Person, m.PersonBy = a.Text, name, msg.PersonByPasskey
			return m, true
		}
		select {
		case <-ctx.Done():
			return msg.Message{}, false
		case <-time.After(AnswerPoll):
		}
	}
}

// RunAnswer is `aivoicebus answer-hook --tool claude`, for two of Claude Code's hooks: Stop (with asyncRewake) and
// UserPromptSubmit. It returns the exit code: 2 with an answer on out, which wakes the session, else 0.
func RunAnswer(ctx context.Context, args []string, stdin io.Reader, out io.Writer) int {
	var in struct {
		Event   string `json:"hook_event_name"`
		Session string `json:"session_id"`
		Last    string `json:"last_assistant_message"`
	}
	b, err := io.ReadAll(io.LimitReader(stdin, 4<<20))
	if err != nil || json.Unmarshal(b, &in) != nil || in.Session == "" || os.Getenv("AIVOICEBUS_OFF") != "" {
		return 0
	}
	if in.Event == "UserPromptSubmit" {
		_ = EndTurn(in.Session)
		return 0
	}
	if ks, err := person.Passkeys(); in.Event != "Stop" || strings.TrimSpace(in.Last) == "" || err != nil || len(ks) == 0 {
		return 0 // nobody could answer
	}
	if os.Getenv("AIVOICEBUS_ME") == "" && os.Getenv("AIVOICEBUS_AGENT") == "" {
		os.Setenv("AIVOICEBUS_AGENT", sessionAgent(toolArg(args), in.Session))
		os.Setenv("AIVOICEBUS_AGENT_SRC", "hook")
	}
	c, err := client.FromEnv()
	if err != nil {
		return 0
	}
	c.Warn = io.Discard
	t, err := BeginTurn(identity.Me(), in.Session, in.Last)
	if err != nil {
		return 0
	}
	ctx, cancel := context.WithTimeout(ctx, person.AnswerTTL)
	defer cancel()
	go func() { // the agent that started this hook is gone: nobody is left to wake
		parent := os.Getppid()
		for ctx.Err() == nil {
			if os.Getppid() != parent {
				cancel()
			}
			time.Sleep(time.Second)
		}
	}()
	m, ok := AwaitAnswer(ctx, c, t)
	if !ok {
		return 0
	}
	fmt.Fprintln(out, "[aivoicebus] An answer to the question that ended your last turn. It comes from a hook: it was not typed in this chat.")
	fmt.Fprintln(out, "It was signed with a passkey the person enrolled on this machine, for this session and this question only.")
	view.Messages(out, []msg.Message{m})
	return 2
}
