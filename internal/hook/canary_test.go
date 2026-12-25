package hook

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/baditaflorin/aivoicebus/internal/config"
)

// canaryDay writes a made-up day of one session: a tool call a minute, and what the hooks logged.
func canaryDay(t *testing.T, busAfter int, lines ...logLine) Canary {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	if err := os.MkdirAll(config.DeliverDir(), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := config.SaveDeliver(config.Deliver{Mode: config.DeliverShadow}); err != nil {
		t.Fatal(err)
	}
	path := t.TempDir() + "/t.jsonl"
	var b strings.Builder
	add := func(min int, sidechain bool, command string) {
		l, _ := json.Marshal(map[string]any{"type": "assistant", "isSidechain": sidechain, "timestamp": noon.Add(time.Duration(min) * time.Minute),
			"message": map[string]any{"content": []any{map[string]any{"type": "text", "text": "x"}, map[string]any{"type": "tool_use", "name": "Bash", "input": map[string]any{"command": command}}}}})
		b.Write(append(l, '\n'))
	}
	for i := range 60 {
		cmd := "cd ~/aivoicebus && make"
		if i > 10 && i <= 10+busAfter {
			cmd = "aivoicebus reply ok"
		}
		add(i, false, cmd)
		add(i, true, "aivoicebus inbox") // a subagent's
	}
	add(180, false, "ls") // after a pause of two hours, which counts as five minutes
	if err := os.WriteFile(path, []byte(b.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	saveWork(workID, work{Me: workMe, Tool: "claude", Transcript: path, Since: noon.Add(-time.Second)})
	for _, l := range lines {
		l.S = workID
		logDeliver(l)
	}
	return ReadCanary(noon.Add(-time.Hour))
}

func minute(m int) time.Time { return noon.Add(time.Duration(m)*time.Minute + time.Second) }

func TestTheCanaryReportCountsWhatWasDecidedAndWhatCameAfter(t *testing.T) {
	r := canaryDay(t, 4,
		logLine{At: minute(1), Point: AfterTool, Ms: 3},
		logLine{At: minute(10), Point: AfterTool, ID: "a", Moment: "now", Sent: minute(9), Shown: true},
		logLine{At: minute(10), Point: AfterTool, ID: "b", Moment: "now", Sent: minute(7), Shown: true}, // the same interruption
		logLine{At: minute(30), Point: AfterTool, ID: "c", Moment: "now", Sent: minute(29), Shown: true},
		logLine{At: minute(35), Point: TurnEnd, ID: "d", Moment: "break", Sent: minute(15)},
		logLine{At: minute(36), Point: TurnEnd, ID: "e", Moment: "break", Sent: noon.Add(-3 * time.Hour)}, // backlog
		logLine{At: minute(55), Point: AfterTool, ID: "f", Moment: "now", Sent: minute(55), Shown: true},  // six calls after it
		logLine{At: minute(58), Point: OnPrompt, ID: "g", Moment: "now", Sent: minute(56), Shown: true},   // it worked meanwhile
		logLine{At: minute(179), Point: OnPrompt, ID: "h", Moment: "now", Sent: minute(60), Shown: true},  // idle for two hours
	)
	want := Canary{Setting: "shadow", Since: r.Since, Decisions: 8, Shown: 6, Backlog: 1, Now: Delays{5, 1, 3}, NowIdle: Delays{1, 119, 119}, Break: Delays{1, 20, 20}, Sessions: 1,
		ActiveHours: 64.0 / 60, Interruptions: 3, ClosestMin: 20, Followed: 2, Strayed: 1, ShadowAfter: 2, ToolCalls: 61, Started: 1, StartedP95: 3, AnySession: workID}
	if fmt.Sprintf("%.4f %+v", r.ActiveHours, r) != fmt.Sprintf("%.4f %+v", want.ActiveHours, want) {
		t.Errorf("\n got %+v\nwant %+v", r, want)
	}
	var out strings.Builder
	r.HookP95, r.ShellP95 = 6, 5
	r.Print(&out)
	for _, s := range []string{"8 in 1 session(s)", "n=5, p50 1.0 min", "too few to judge, it takes 10", "for an idle session   n=1, p50 119.0 min", "1 of 2 deliveries had 3+ bus calls in the next 10 tool calls (50%)   target at most 10%: MISSED", "p95 6.0 ms now (an empty shell: p95 5.0 ms", "wait; 8 decisions of the 30"} {
		if !strings.Contains(out.String(), s) {
			t.Errorf("missing %q in\n%s", s, out.String())
		}
	}
}

func TestTheCanaryReportSaysWhatTheNumbersAllow(t *testing.T) {
	good := Canary{Setting: "shadow", Decisions: 30, Now: Delays{N: 10, P50: 1}, HookP95: 9, ClosestMin: 12}
	change := func(f func(*Canary)) Canary { r := good; f(&r); return r }
	for _, c := range []struct {
		r    Canary
		want string
	}{
		{good, "deliver on --share 25"},
		{change(func(r *Canary) { r.Decisions = 29 }), "wait; 29"},
		{change(func(r *Canary) { r.HookP95 = 21 }), "missed"},
		{change(func(r *Canary) { r.HookP95, r.ShellP95, r.HookAdds = 40, 38, 0.2 }), "deliver on --share 25"}, // the machine, not the hook
		{change(func(r *Canary) { r.HookP95, r.ShellP95, r.HookAdds = 60, 38, 15 }), "missed"},
		{change(func(r *Canary) { r.Now.P50 = 2.1 }), "missed"},
		{change(func(r *Canary) { r.Decisions, r.Now = 1, Delays{N: 1, P50: 9} }), "wait; 1"}, // one message says nothing
		{change(func(r *Canary) { r.ClosestMin = 9 }), "missed"},
		{change(func(r *Canary) { r.Setting = "on 25" }), "wait; 0 shown"}, // just switched on: shadow's decisions do not count
		{change(func(r *Canary) { r.Setting, r.Followed = "on 25", 9 }), "wait; 9 shown"},
		{change(func(r *Canary) { r.Setting, r.Followed = "on 25", 10 }), "raise --share"},
		{change(func(r *Canary) { r.Setting, r.Followed, r.Strayed = "on 25", 20, 3 }), "missed"},
		{change(func(r *Canary) { r.Setting = "off" }), "deliver shadow"},
	} {
		if got := c.r.next(); !strings.Contains(got, c.want) {
			t.Errorf("%+v: %s, want %s", c.r, got, c.want)
		}
	}
}
