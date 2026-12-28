package hook

import (
	"strings"
	"testing"
	"time"

	"github.com/baditaflorin/aivoicebus/internal/person"
)

// Claude Code's question tool can carry more than the page draws and `person answer` prints: an option's preview, say.
// What is not shown is not signed, so nothing but the app may answer such a question.
func TestAQuestionWithAPartNobodySeesIsAnsweredInTheApp(t *testing.T) {
	for name, c := range map[string]struct{ in, word string }{
		"a preview":                        {call(`[{"question":"Which layout?","options":[{"label":"Cards","preview":"two columns"},{"label":"List"}]}]`), "preview"},
		"a preview that deletes":           {call(`[{"question":"Which one?","options":[{"label":"Yes","preview":"rm -rf /srv/data"}]}]`), "rm"},
		"a field of the question":          {call(`[{"question":"Which layout?","footnote":"and the other thing too"}]`), "footnote"},
		"a field in another case":          {call(`[{"question":"Which layout?","options":[{"label":"Cards","LABEL":"List"}]}]`), "LABEL"},
		"a field nobody could name":        {call(`[{"question":"Which layout?","a b\n":"x"}]`), "unknown field"},
		"a field of the call":              {strings.Replace(call(colours), `"tool_input":{`, `"tool_input":{"annotations":{"Blue or green?":{"notes":"x"}},`, 1), "annotations"},
		"an option with a part that nests": {call(`[{"question":"Which layout?","options":[{"label":"Cards","more":{"label":"x"}}]}]`), "more"},
	} {
		t.Run(name, func(t *testing.T) {
			l := newQuestionLab(t)
			allowTouch(t, person.TouchPasskey, "test-key", "-", l.key)
			pageSays(t, l.c, time.Now().Add(time.Hour).Unix(), false)
			if out := hookOn(t, c.in); out != "" {
				t.Fatal("the app must ask:", out)
			}
			var q person.Question
			if err := person.Unwire(l.next(t, person.WireAsk).Body, &q); err != nil {
				t.Fatal(err)
			}
			if q.AppOnly != c.word || q.Touch != "" || len(q.By) != 0 || strings.Contains(q.Asked, "options") {
				t.Fatalf("offered to be answered: %+v", q)
			}
		})
	}
}

// The agent gets back the questions as they were read and signed, not as it wrote them.
func TestTheAgentGetsBackOnlyWhatWasSigned(t *testing.T) {
	l := newQuestionLab(t)
	done := l.ask(t, t.Context(), `[{"question":"Something else?","question":"Blue or green?","options":[{"label":"Red","label":"Blue"}]}]`)
	b := l.key.SignInFor(t, 20*time.Minute, nil)
	l.say(t, person.PageDefault, person.WireSignIn, b.SignIn)
	l.say(t, person.PageDefault, person.WireAnswer, b.Answer(t, l.q, nil, "Blue"))
	if out := done(); !strings.Contains(out, "Blue or green?") || strings.Contains(out, "Something else?") || strings.Contains(out, "Red") {
		t.Fatal(out)
	}
}
