package hook

import (
	"strings"
	"testing"
	"time"

	"github.com/baditaflorin/aivoicebus/internal/msg"
)

var noon = time.Date(2026, 1, 5, 12, 0, 0, 0, time.UTC)

func TestEachMessageHasItsMoment(t *testing.T) {
	ago := func(d time.Duration) time.Time { return noon.Add(-d) }
	thread := func(n int) map[string]int { return map[string]int{"t1": n} }
	for _, c := range []struct {
		name string
		m    Waiting
		s    Working
		want Moment
		why  string
	}{
		{"urgent to this session", Waiting{Direct: true, Prio: msg.PrioUrgent}, Working{}, MomentNow, "urgent"},
		{"an answer it asked for", Waiting{Direct: true, Answers: true, Kind: msg.KindAnswer}, Working{}, MomentNow, "an answer"},
		{"a plain reply to it", Waiting{Direct: true, Answers: true}, Working{}, MomentNow, "an answer"},
		{"the other side ends the conversation", Waiting{Direct: true, Answers: true, Kind: msg.KindEnd}, Working{}, MomentNow, "an answer"},
		{"a question back is not an answer", Waiting{Direct: true, Answers: true, Kind: msg.KindQuestion}, Working{}, MomentBreak, "a question"},
		{"a question", Waiting{Direct: true, Kind: msg.KindQuestion}, Working{}, MomentBreak, "a question"},
		{"a task to it", Waiting{Direct: true, Kind: msg.KindTask}, Working{}, MomentBreak, "a task"},
		{"a task offered to it", Waiting{Offered: true, Kind: msg.KindTask}, Working{}, MomentBreak, "a task offered"},
		{"a note to it", Waiting{Direct: true}, Working{}, MomentBreak, "to this session"},
		{"fyi", Waiting{Direct: true, Prio: msg.PrioFYI}, Working{}, MomentQuiet, "fyi"},
		{"an fyi answer", Waiting{Direct: true, Prio: msg.PrioFYI, Answers: true, Kind: msg.KindAnswer}, Working{}, MomentQuiet, "fyi"},
		{"progress of its task", Waiting{Direct: true, Answers: true, Kind: msg.KindProgress}, Working{}, MomentQuiet, "progress"},
		{"a claim of its task", Waiting{Direct: true, Answers: true, Kind: msg.KindClaim}, Working{}, MomentQuiet, "claim"},
		{"to a group", Waiting{Kind: msg.KindQuestion}, Working{}, MomentQuiet, "to a group"},
		{"urgent to a group", Waiting{Prio: msg.PrioUrgent}, Working{}, MomentQuiet, "to a group"},
		{"a pause of the mesh", Waiting{Brake: true}, Working{Shown: ago(time.Minute)}, MomentNow, "a pause"},
		{"signed by the person", Waiting{Direct: true, Person: true}, Working{Shown: ago(time.Minute)}, MomentNow, "the person"},
		{"a node's notice", Waiting{Direct: true, Notice: true}, Working{}, MomentQuiet, "a node's notice"},
		{"a leak notice", Waiting{Direct: true, Notice: true, Prio: msg.PrioUrgent}, Working{}, MomentNow, "urgent"},
		{"expired", Waiting{Direct: true, Prio: msg.PrioUrgent, Exp: noon}, Working{}, MomentQuiet, "expired"},

		{"urgent nine minutes after another", Waiting{Direct: true, Prio: msg.PrioUrgent}, Working{Shown: ago(9 * time.Minute)}, MomentBreak, "interrupted 9m ago"},
		{"urgent ten minutes after another", Waiting{Direct: true, Prio: msg.PrioUrgent}, Working{Shown: ago(10 * time.Minute)}, MomentNow, "urgent"},
		{"its thread came up once", Waiting{Thread: "t1", Direct: true, Answers: true}, Working{Threads: thread(1)}, MomentNow, "an answer"},
		{"its thread came up twice", Waiting{Thread: "t1", Direct: true, Answers: true}, Working{Threads: thread(2)}, MomentBreak, "2 times already"},
		{"another thread came up twice", Waiting{Thread: "t2", Direct: true, Answers: true}, Working{Threads: thread(2)}, MomentNow, "an answer"},

		{"an answer in quiet hours", Waiting{Direct: true, Answers: true}, Working{QuietHours: true}, MomentQuiet, "quiet hours"},
		{"a question in quiet hours", Waiting{Direct: true, Kind: msg.KindQuestion}, Working{QuietHours: true}, MomentQuiet, "quiet hours"},
		{"urgent in quiet hours", Waiting{Direct: true, Prio: msg.PrioUrgent}, Working{QuietHours: true}, MomentNow, "urgent"},
	} {
		got, why := Decide(c.m, c.s, noon)
		if got != c.want || !strings.Contains(why, c.why) {
			t.Errorf("%s: %v (%s), want %v (%s)", c.name, got, why, c.want, c.why)
		}
	}
}

func TestAMomentComesAtItsPointInTheWork(t *testing.T) {
	q := Waiting{Thread: "t1", Direct: true, Kind: msg.KindQuestion}
	urgent := Waiting{Thread: "t1", Direct: true, Prio: msg.PrioUrgent}
	for _, c := range []struct {
		name string
		m    Waiting
		when Moment
		p    Point
		s    Working
		want bool
	}{
		{"now, after a tool call", q, MomentNow, AfterTool, Working{}, true},
		{"break, after a tool call", q, MomentBreak, AfterTool, Working{}, false},
		{"break, at the end of a turn", q, MomentBreak, TurnEnd, Working{}, true},
		{"break, with the person's prompt", q, MomentBreak, OnPrompt, Working{Stopping: true}, true},
		{"now that no tool call took", q, MomentNow, TurnEnd, Working{}, true},
		{"quiet never", q, MomentQuiet, OnPrompt, Working{}, false},
		{"a turn is not kept going twice in a row", q, MomentBreak, TurnEnd, Working{Stopping: true}, false},
		{"nor again within ten minutes", q, MomentBreak, TurnEnd, Working{Continued: noon.Add(-9 * time.Minute)}, false},
		{"but later", q, MomentBreak, TurnEnd, Working{Continued: noon.Add(-10 * time.Minute)}, true},
		{"not in a session gone cold", q, MomentBreak, TurnEnd, Working{Active: noon.Add(-50 * time.Minute)}, false},
		{"in one that is warm", q, MomentBreak, TurnEnd, Working{Active: noon.Add(-49 * time.Minute)}, true},
		{"not for a thread that came up twice", q, MomentBreak, TurnEnd, Working{Threads: map[string]int{"t1": 2}}, false},
		{"unless it is urgent", urgent, MomentBreak, TurnEnd, Working{Threads: map[string]int{"t1": 2}}, true},
	} {
		if got := May(c.m, c.when, c.p, c.s, noon); got != c.want {
			t.Errorf("%s: %v", c.name, got)
		}
	}
}

func TestWhatThePolicyReadsFromAMessage(t *testing.T) {
	const me = "lap/claude.a1b2"
	sent := func(id string) bool { return id == "00000000aa" }
	exp := noon.Add(time.Hour)
	for _, c := range []struct {
		name string
		m    msg.Message
		want Waiting
	}{
		{"a direct question", msg.Message{ID: "1", To: me, From: "imac/codex.c3d4", Kind: msg.KindQuestion, Exp: &exp},
			Waiting{ID: "1", Thread: "1", Prio: msg.PrioAsk, Kind: msg.KindQuestion, Direct: true, Exp: exp}},
		{"a reply to what it sent", msg.Message{ID: "2", Thread: "t", To: me, Re: "00000000aa"}, Waiting{ID: "2", Thread: "t", Prio: msg.PrioAsk, Direct: true, Answers: true}},
		{"a reply to what it never sent", msg.Message{ID: "3", To: me, Re: "00000000bb"}, Waiting{ID: "3", Thread: "3", Prio: msg.PrioAsk, Direct: true}},
		{"mail of the session it replaces", msg.Message{ID: "4", To: "lap/claude.old1", Inherited: "lap/claude.old1"}, Waiting{ID: "4", Thread: "4", Prio: msg.PrioAsk, Direct: true}},
		{"to its machine", msg.Message{ID: "5", To: "lap"}, Waiting{ID: "5", Thread: "5", Prio: msg.PrioAsk}},
		{"a pause to all", msg.Message{ID: "6", To: "all", Body: msg.PauseBody(exp, "stop")}, Waiting{ID: "6", Thread: "6", Prio: msg.PrioAsk, Brake: true}},
		{"a node's notice", msg.Message{ID: "7", To: me, From: noticeFrom, Re: "00000000aa"}, Waiting{ID: "7", Thread: "7", Prio: msg.PrioAsk, Direct: true, Notice: true}},
	} {
		if got := waitingOf(c.m, me, sent); got != c.want {
			t.Errorf("%s:\n got %+v\nwant %+v", c.name, got, c.want)
		}
	}
}
