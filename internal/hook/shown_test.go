//go:build unix

package hook

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/baditaflorin/aivoicebus/internal/person"
)

// appCall is a question the page may not answer, as Claude Code's hook gets it.
func (l *endedLab) appCall(t *testing.T) string {
	t.Helper()
	b, _ := json.Marshal(map[string]any{"hook_event_name": "PreToolUse", "tool_name": "AskUserQuestion", "session_id": endedSession,
		"transcript_path": l.transcript, "tool_use_id": "toolu_asked",
		"tool_input": map[string]any{"questions": []any{map[string]any{"question": "Delete the old table?"}}}})
	return string(b)
}

// shown runs the hook for such a question and returns once the page was told where it waits.
func (l *endedLab) shown(t *testing.T) {
	t.Helper()
	pageSays(t, l.c, time.Now().Add(time.Hour).Unix(), false)
	if out := hookOn(t, l.appCall(t)); out != "" {
		t.Fatal("the app must ask:", out)
	}
	m := l.next(t, person.WireAsk)
	if err := person.Unwire(m.Body, &l.q); err != nil {
		t.Fatal(err)
	}
	l.me = m.From
}

// over waits for the page to be told that the shown question is over, from the inbox that showed it.
func (l *endedLab) over(t *testing.T) {
	t.Helper()
	m := l.next(t, person.WireOutcome)
	var o person.Outcome
	if err := person.Unwire(m.Body, &o); err != nil || o.State != person.Closed || o.ID != "" || m.From != l.me {
		t.Fatalf("from %s: %+v %v", m.From, o, err)
	}
}

func (l *endedLab) stillWaits(t *testing.T) {
	t.Helper()
	time.Sleep(150 * time.Millisecond)
	silent(t, l.c, "while the app's question is open:")
}

func TestAQuestionAnsweredInTheAppIsClosedOnThePage(t *testing.T) {
	l := newEndedLab(t)
	l.shown(t)
	l.listen()
	l.stillWaits(t)
	l.record(t, `{"type":"user","timestamp":"AT","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_other"}]}}`)
	l.stillWaits(t)
	l.record(t, `{"type":"user","timestamp":"AT","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_asked"}]}}`)
	l.over(t)
	l.stillWaits(t) // told once
}

func TestAShownQuestionIsClosedWhenTheTurnEnds(t *testing.T) {
	l := newEndedLab(t)
	l.shown(t)
	l.stop(t, "Done.")
	l.over(t)
}
