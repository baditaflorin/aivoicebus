package hook

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/baditaflorin/aivoicebus/internal/client"
	"github.com/baditaflorin/aivoicebus/internal/person"
)

// A question that was only shown on the page (person.Question.AppOnly) is answered in the agent's app, and no hook is
// called when it is. So a note of it is kept here, and the page is told that it is over once the session's transcript
// has the question tool's result (answered, refused or broken off there), the turn ends, or the agent is gone. It takes
// no hook of its own: the listener reads the transcript, and the Stop and SessionStart hooks close what is left.

type shown struct {
	ID         string    `json:"id"`
	Machine    string    `json:"machine"`
	Session    string    `json:"session"`
	Transcript string    `json:"transcript"`
	Size       int64     `json:"size"` // of the transcript when the question was asked
	Call       string    `json:"call"` // the tool call's id, "" when the hook was not told it
	Agent      int       `json:"agent"`
	At         time.Time `json:"at"`
}

func noteShown(n shown) error {
	if err := os.MkdirAll(endedDir(), 0o700); err != nil {
		return err
	}
	return writeEnded(n.ID+".shown", n)
}

// watchShown has the listener look for the app's answer to q.
func watchShown(q person.Question, in hookInput, call string) {
	n := shown{ID: q.ID, Machine: q.Machine, Session: q.Session, Call: call, Agent: os.Getppid(), At: time.Now()}
	if transcriptDirOK(in.TranscriptPath) {
		if fi, err := os.Stat(in.TranscriptPath); err == nil {
			n.Transcript, n.Size = in.TranscriptPath, fi.Size()
		}
	}
	if noteShown(n) == nil && canRing {
		startListener()
	}
}

func shownQuestions() (out []shown) {
	fs, _ := filepath.Glob(endedPath("*.shown"))
	for _, f := range fs {
		var n shown
		if b, err := os.ReadFile(f); err == nil && json.Unmarshal(b, &n) == nil && filepath.Base(f) == n.ID+".shown" && len(n.ID) >= 12 {
			out = append(out, n)
		} else if err == nil {
			_ = os.Remove(f)
		}
	}
	return out
}

// answered reports whether the transcript has the result of the call that asked. Without the call's id, anything new
// for the session counts.
func (n shown) answered() bool {
	for _, line := range linesAfter(n.Transcript, n.Size) {
		var r struct {
			Type    string `json:"type"`
			Meta    bool   `json:"isMeta"`
			Side    bool   `json:"isSidechain"`
			Message struct {
				Content json.RawMessage `json:"content"`
			} `json:"message"`
		}
		if json.Unmarshal(line, &r) != nil || r.Type != "user" || r.Side {
			continue
		}
		if n.Call == "" && !r.Meta {
			return true
		}
		var parts []struct {
			Type string `json:"type"`
			Call string `json:"tool_use_id"`
		}
		_ = json.Unmarshal(r.Message.Content, &parts) // a text, when somebody wrote
		for _, p := range parts {
			if p.Type == "tool_result" && p.Call == n.Call && n.Call != "" {
				return true
			}
		}
	}
	return false
}

// over tells the page, from the inbox that showed the question, that it waits no more, and forgets the note. A page
// that cannot be told is told at a later look.
func (n shown) over(c *client.Client, page string) bool {
	if newMailbox(c, page, n.Machine, n.ID).tell("", person.WireOutcome, person.Outcome{State: person.Closed}) != nil {
		return false
	}
	_ = os.Remove(endedPath(n.ID + ".shown"))
	return true
}

// closeShown closes what was shown for session: its turn is over, or its agent starts anew.
func closeShown(session string) {
	var mine []shown
	for _, n := range shownQuestions() {
		if n.Session == session {
			mine = append(mine, n)
		}
	}
	if len(mine) == 0 || os.Getenv("AIVOICEBUS_OFF") != "" {
		return
	}
	c, err := client.FromEnv()
	if err != nil {
		return
	}
	c.Warn, c.Silent = io.Discard, true
	page := answersPage()
	soon(func() {
		for _, n := range mine {
			n.over(c, page)
		}
	})
}

// shownLeft is the listener's look at the shown questions; it says how many still wait.
func (l *listener) shownLeft(now time.Time) (left int) {
	for _, n := range shownQuestions() {
		if (now.Sub(n.At) > person.HoldTTL || !agentRuns(n.Agent) || n.answered()) && n.over(l.b.c, l.b.page) {
			continue
		}
		left++
	}
	return left
}

// linesAfter are the lines a transcript got after it was size bytes long.
func linesAfter(path string, size int64) [][]byte {
	f, err := os.Open(path)
	if path == "" || err != nil {
		return nil
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil || fi.Size() <= size {
		return nil
	}
	b, err := io.ReadAll(io.NewSectionReader(f, size, 8<<20))
	if err != nil {
		return nil
	}
	return bytes.Split(b, []byte("\n"))
}
