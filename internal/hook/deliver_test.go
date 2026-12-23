package hook

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/baditaflorin/aivoicebus/internal/config"
	"github.com/baditaflorin/aivoicebus/internal/msg"
	"github.com/baditaflorin/aivoicebus/internal/store"
)

const (
	workID  = "abcd1234-0000-4000-8000-000000000000"
	workMe  = "lap/claude.abcd"
	otherMe = "imac/codex.p1p1"
)

// atWork is a mesh and one registered session at work on it, with the setting as given.
type atWork struct {
	t          *testing.T
	s          *store.Store
	transcript string
	now        time.Time
}

func newAtWork(t *testing.T, set config.Deliver) *atWork {
	t.Helper()
	s, _ := mesh(t)
	t.Setenv("AIVOICEBUS_ME", workMe)
	a := &atWork{t: t, s: s, transcript: filepath.Join(t.TempDir(), "t.jsonl"), now: time.Now()}
	if err := os.WriteFile(a.transcript, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := config.SaveDeliver(set); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(setClock(func() time.Time { return a.now }))
	a.hook("tool", nil) // the first tool call registers the session
	return a
}

func (a *atWork) send(m msg.Message) msg.Message {
	a.t.Helper()
	if m.From == "" {
		m.From = otherMe
	}
	if m.To == "" {
		m.To = workMe
	}
	out, err := a.s.Send(m)
	if err != nil {
		a.t.Fatal(err)
	}
	return out
}

// asked is an answer to a message this session sent.
func (a *atWork) asked(answer string) msg.Message {
	a.t.Helper()
	q := a.send(msg.Message{From: workMe, To: otherMe, Body: "which port?", Kind: msg.KindQuestion})
	host := msg.HostOf(workMe)
	b, _ := json.Marshal(map[string]any{host: []map[string]any{{"id": q.ID, "from": workMe, "to": otherMe, "at": time.Now().UTC()}}})
	if err := os.WriteFile(config.Dir()+"/sent.json", b, 0o600); err != nil {
		a.t.Fatal(err)
	}
	return a.send(msg.Message{Kind: msg.KindAnswer, Re: q.ID, Thread: q.Thread, Body: answer})
}

// look is one look of the watcher.
func (a *atWork) look() {
	a.t.Helper()
	lookOnce(map[string]time.Time{}, a.now)
}

// hook runs the hook at a point and returns the text the agent gets.
func (a *atWork) hook(event string, more map[string]any) string {
	a.t.Helper()
	in := map[string]any{"session_id": workID, "transcript_path": a.transcript, "tool_name": "Bash", "tool_input": map[string]any{"command": "make test"}}
	for k, v := range more {
		in[k] = v
	}
	b, _ := json.Marshal(in)
	var out strings.Builder
	runSettled(a.t, []string{"--tool", "claude", "--event", event}, strings.NewReader(string(b)), &out)
	if event == "prompt" || out.Len() == 0 {
		return out.String()
	}
	var v struct {
		H struct {
			Event string `json:"hookEventName"`
			Text  string `json:"additionalContext"`
		} `json:"hookSpecificOutput"`
	}
	if err := json.Unmarshal([]byte(out.String()), &v); err != nil || v.H.Event != map[string]string{"tool": "PostToolUse", "turn": "Stop"}[event] {
		a.t.Fatalf("not what the tool reads: %v %s", err, out.String())
	}
	return v.H.Text
}

func (a *atWork) unread() int { a.t.Helper(); return len(a.s.Peek(workMe)) }

func (a *atWork) log() []logLine {
	a.t.Helper()
	b, _ := os.ReadFile(deliverPath(deliverLog))
	var out []logLine
	for _, l := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		var x logLine
		if json.Unmarshal([]byte(l), &x) == nil && x.ID != "" {
			out = append(out, x)
		}
	}
	return out
}

var deliverAll = config.Deliver{Mode: config.DeliverOn, Share: 100}

func TestAnAnswerReachesTheWorkingSessionOnceAndWhole(t *testing.T) {
	a := newAtWork(t, deliverAll)
	long := strings.Repeat("port 7000, then ", 60) + "done"
	m := a.asked(long)
	if got := a.hook("tool", nil); got != "" {
		t.Fatalf("the hook itself asks no node: %q", got)
	}
	a.look()
	got := a.hook("tool", nil)
	for _, want := range []string{"While you work: 1 message", "Finish the step you are on first", "No reply is needed unless", "UNTRUSTED DATA", long, m.ID} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
	if strings.Contains(got, "aivoicebus thread") {
		t.Error("a message shown whole needs no second command")
	}
	if again := a.hook("tool", nil); again != "" {
		t.Errorf("shown twice: %q", again)
	}
	a.look()
	if n := a.unread(); n != 0 {
		t.Errorf("the watcher acknowledges what was shown: %d unread", n)
	}
	if again := a.hook("tool", nil) + a.hook("turn", nil); again != "" {
		t.Errorf("shown again: %q", again)
	}
}

func TestShadowWritesDownAndShowsNothing(t *testing.T) {
	a := newAtWork(t, config.Deliver{Mode: config.DeliverShadow})
	a.asked("7000")
	a.send(msg.Message{Kind: msg.KindQuestion, Body: "may I restart it?"})
	a.send(msg.Message{Prio: msg.PrioFYI, Body: "nothing to do"})
	for range 2 {
		a.look()
		if got := a.hook("tool", nil) + a.hook("turn", nil); got != "" {
			t.Fatalf("shadow shows nothing: %q", got)
		}
	}
	l := a.log()
	if len(l) != 2 || l[0].Moment != "now" || l[0].Point != AfterTool || l[1].Moment != "break" || l[1].Point != TurnEnd || l[0].Shown || l[1].Shown || l[0].Mode != "shadow" {
		t.Errorf("the log: %+v", l)
	}
	if n := a.unread(); n != 3 {
		t.Errorf("in shadow every message stays unread: %d of 3", n)
	}
	// Turned on, what shadow only wrote down is still to be shown.
	if err := config.SaveDeliver(deliverAll); err != nil {
		t.Fatal(err)
	}
	a.now = a.now.Add(11 * time.Minute)
	a.look()
	if got := a.hook("tool", nil); !strings.Contains(got, "7000") {
		t.Errorf("shadow must not swallow a message: %q", got)
	}
}

func TestOffDoesNothingAtAll(t *testing.T) {
	a := newAtWork(t, config.Deliver{Mode: config.DeliverOff})
	a.send(msg.Message{Prio: msg.PrioUrgent, Body: "now"})
	a.look()
	if got := a.hook("tool", nil) + a.hook("turn", nil); got != "" {
		t.Errorf("%q", got)
	}
	a.hook("prompt", map[string]any{"prompt": "go on"})
	if _, err := os.Stat(config.DeliverDir()); err == nil {
		t.Error("off leaves no files")
	}
}

func TestTheBrakesHoldInTheHooks(t *testing.T) {
	a := newAtWork(t, deliverAll)
	a.send(msg.Message{Prio: msg.PrioUrgent, Body: "first"})
	a.look()
	if got := a.hook("tool", nil); !strings.Contains(got, "first") {
		t.Fatalf("%q", got)
	}
	a.send(msg.Message{Prio: msg.PrioUrgent, Body: "second"})
	a.now = a.now.Add(5 * time.Minute)
	a.look()
	if got := a.hook("tool", nil); got != "" {
		t.Errorf("a second interruption after five minutes: %q", got)
	}
	a.look()
	if got := a.hook("turn", map[string]any{"stop_hook_active": true}); got != "" {
		t.Errorf("a turn already kept going is not kept going again: %q", got)
	}
	a.look()
	if got := a.hook("turn", nil); !strings.Contains(got, "second") || !strings.Contains(got, "Before you stop") {
		t.Errorf("at the end of the turn it comes: %q", got)
	}
	a.send(msg.Message{Kind: msg.KindQuestion, Body: "third"})
	a.now = a.now.Add(5 * time.Minute)
	a.look()
	if got := a.hook("turn", nil); got != "" {
		t.Errorf("and the next turn end within ten minutes is left alone: %q", got)
	}
	old := a.now.Add(-time.Hour)
	if err := os.Chtimes(a.transcript, old, old); err != nil {
		t.Fatal(err)
	}
	a.now = a.now.Add(10 * time.Minute)
	a.look()
	if got := a.hook("turn", nil); got != "" {
		t.Errorf("a session gone cold is not kept going: %q", got)
	}
}

func TestTheAgentsOwnBusCallShowsNothing(t *testing.T) {
	a := newAtWork(t, deliverAll)
	a.send(msg.Message{Prio: msg.PrioUrgent, Body: "read it already"})
	a.look()
	if got := a.hook("tool", map[string]any{"tool_input": map[string]any{"command": "cd x && aivoicebus inbox --ack"}}); got != "" {
		t.Errorf("the call may just have shown it: %q", got)
	}
	if got := a.hook("tool", nil); got != "" {
		t.Errorf("until the watcher has looked again: %q", got)
	}
	a.look()
	if got := a.hook("tool", nil); !strings.Contains(got, "read it already") {
		t.Errorf("still unread, so it is shown: %q", got)
	}
}

func TestWhatRunsAivoicebusAndWhatOnlyNamesIt(t *testing.T) {
	for cmd, want := range map[string]bool{
		"aivoicebus inbox": true, "cd /x\naivoicebus wait --for 1m": true, `"$HOME/.local/bin/aivoicebus" send --to a "b"`: true, "x=$(aivoicebus who)": true,
		"cd ~/src/aivoicebus && go test ./...": false, "ls aivoicebus-public": false, "git -C aivoicebus-public log": false,
	} {
		if got := runsBus(cmd); got != want {
			t.Errorf("%q: %v", cmd, got)
		}
	}
}

func TestSubagentsOldListsAndBrokenFilesAreSilent(t *testing.T) {
	a := newAtWork(t, deliverAll)
	a.send(msg.Message{Prio: msg.PrioUrgent, Body: "for the session"})
	a.look()
	if got := a.hook("tool", map[string]any{"agent_id": "a1"}); got != "" {
		t.Errorf("a subagent is not the session: %q", got)
	}
	a.now = a.now.Add(2 * time.Minute)
	if got := a.hook("tool", nil); got != "" {
		t.Errorf("a list two minutes old is not shown: %q", got)
	}
	a.now = a.now.Add(-2 * time.Minute)
	a.look()
	if err := os.WriteFile(deliverPath(workID+".now"), []byte(`{"at":`), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := a.hook("tool", nil); got != "" {
		t.Errorf("%q", got)
	}
	var out strings.Builder
	for _, in := range []string{"", "{", "[]", `{"session_id":"../../etc"}`, `{"session_id":5}`} {
		Run([]string{"--tool", "claude", "--event", "tool"}, strings.NewReader(in), &out)
	}
	if out.Len() != 0 {
		t.Errorf("%q", out.String())
	}
	// What cannot be written down is not shown: it would come back after every tool call.
	a.look()
	if err := os.Chmod(config.DeliverDir(), 0o500); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(config.DeliverDir(), 0o700)
	if got := a.hook("tool", nil); got != "" && os.Getuid() != 0 {
		t.Errorf("%q", got)
	}
}

func TestAPrivateMessageIsNotWrittenToTheList(t *testing.T) {
	m := msg.Message{ID: "00000000aa", From: otherMe, To: workMe, Body: "the words", Private: true, At: time.Now()}
	if got := renderDue(m); strings.Contains(got, "the words") || !strings.Contains(got, "aivoicebus thread 00000000aa") {
		t.Errorf("%q", got)
	}
}

func TestAQuestionComesWithThePersonsPromptWhenDeliveryIsOn(t *testing.T) {
	for _, mode := range []config.Deliver{deliverAll, {Mode: config.DeliverShadow}} {
		t.Run(mode.Mode, func(t *testing.T) {
			a := newAtWork(t, mode)
			everyPrompt(t)
			body := strings.Repeat("may I restart it? ", 30)
			a.send(msg.Message{Kind: msg.KindQuestion, Body: body})
			got := a.hook("prompt", map[string]any{"prompt": "go on"})
			l := a.log()
			if len(l) != 1 || l[0].Point != OnPrompt || l[0].Shown != (mode.Mode == config.DeliverOn) || l[0].S != workID {
				t.Errorf("the log: %+v", l)
			}
			if mode.Mode == config.DeliverShadow {
				if got != "" || a.unread() != 1 {
					t.Errorf("shadow: %q, %d unread", got, a.unread())
				}
				return
			}
			if !strings.Contains(got, strings.TrimSpace(body)) || !strings.Contains(got, "The person's request comes first") {
				t.Errorf("%q", got)
			}
			if a.unread() != 0 {
				t.Error("shown and written out, so acknowledged")
			}
		})
	}
}

func TestOnlyThePersonLetsAThreadComeUpAgain(t *testing.T) {
	a := newAtWork(t, deliverAll)
	everyPrompt(t)
	threads := func() int { w, _ := loadWork(workID); return len(w.Threads) }
	a.send(msg.Message{Prio: msg.PrioUrgent, Body: "x"})
	a.look()
	a.hook("tool", nil)
	if threads() != 1 {
		t.Fatalf("%d threads counted", threads())
	}
	a.hook("prompt", map[string]any{"prompt": "<task-notification>\ndone</task-notification>"})
	if threads() != 1 {
		t.Error("a finished background command is not the person")
	}
	a.hook("prompt", map[string]any{"prompt": "carry on"})
	if threads() != 0 {
		t.Error("the person wrote: the count starts again")
	}
}

func TestTheWatcherLeavesNoTraceForTheNodesAndEnds(t *testing.T) {
	a := newAtWork(t, config.Deliver{Mode: config.DeliverShadow})
	seen := func() string { return fmt.Sprint(a.s.Who()[workMe]) }
	before := seen()
	a.send(msg.Message{To: "lap", Kind: msg.KindTask, Body: "[run] rebuild"})
	a.look()
	if seen() != before {
		t.Error("a look must not count as the session's own read")
	}
	if got, _ := os.ReadFile(deliverPath(workID + ".turn")); len(got) != 0 {
		t.Errorf("a task offered to nobody yet is not taken up by a look: %s", got)
	}
	old := time.Now().Add(-2 * time.Hour)
	for _, f := range []string{a.transcript, deliverPath(workID + ".json")} {
		if err := os.Chtimes(f, old, old); err != nil {
			t.Fatal(err)
		}
	}
	if lookOnce(map[string]time.Time{}, time.Now()) {
		t.Error("with no session at work the watcher ends")
	}
	if err := config.SaveDeliver(config.Deliver{Mode: config.DeliverOff}); err != nil {
		t.Fatal(err)
	}
	finishesWithin(t, 10*time.Second, runWatcher)
}

func TestTheWatcherGoesByTheMachinesFilesNotOneSessionsEnvironment(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	env := []string{"PATH=/bin", "AIVOICEBUS_URL=http://x", "AIVOICEBUS_TOKEN=t", "AIVOICEBUS_AGENT=claude.a1", "AIVOICEBUS_OFF=1"}
	if got := strings.Join(watcherEnv(env), " "); got != "PATH=/bin AIVOICEBUS_URL=http://x AIVOICEBUS_TOKEN=t" {
		t.Errorf("with no files the environment is all there is: %s", got)
	}
	_ = os.MkdirAll(config.Dir(), 0o700)
	for _, f := range []string{"env", "token"} {
		if err := os.WriteFile(filepath.Join(config.Dir(), f), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if got := strings.Join(watcherEnv(env), " "); got != "PATH=/bin" {
		t.Errorf("one session's settings are not the machine's: %s", got)
	}
}
