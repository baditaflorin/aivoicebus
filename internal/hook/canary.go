package hook

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/baditaflorin/aivoicebus/internal/config"
)

// The canary's numbers (`aivoicebus deliver report`): from the hooks' log, what was shown (or in shadow would
// have been), when and how late; from the transcripts of the same sessions, how long they worked and what they
// did next. The targets are those a step of the canary has to meet before the next one.

const (
	targetNow    = 2 * time.Minute // median delay of urgent messages and answers
	targetStray  = 10              // percent of deliveries followed by strayCalls bus calls or more
	strayCalls   = 3
	strayWindow  = 10 // tool calls looked at after a delivery
	minDecisions = 30 // decisions shadow needs before anything is shown
	minDelays    = 10 // urgent messages and answers it takes to judge their median by
	minFollowed  = 10 // deliveries it takes to say whether they led agents off
)

// Delays sums up how late the messages of one moment were.
type Delays struct {
	N   int     `json:"n"`
	P50 float64 `json:"p50_minutes"`
	P90 float64 `json:"p90_minutes"`
}

// Canary is the report.
type Canary struct {
	Setting       string  `json:"setting"`
	Since         string  `json:"since"`
	Decisions     int     `json:"decisions"`         // messages whose moment came
	Shown         int     `json:"shown"`             // of those, really shown; the rest only in shadow
	Backlog       int     `json:"backlog,omitempty"` // sent before their session was followed: not in the delays
	Now           Delays  `json:"now"`
	NowIdle       Delays  `json:"now_idle"` // the same for a session that was idle meanwhile: nothing wakes one, so no target
	Break         Delays  `json:"break"`
	Sessions      int     `json:"sessions"`
	ActiveHours   float64 `json:"active_hours"`
	Interruptions int     `json:"interruptions"`   // times something came up after a tool call
	ClosestMin    float64 `json:"closest_minutes"` // the least time between two of them in one session; 0: no two
	Followed      int     `json:"followed"`        // deliveries with strayWindow tool calls after them
	Strayed       int     `json:"strayed"`         // of those, with strayCalls bus calls or more
	ShadowAfter   int     `json:"shadow_followed"` // the same for what shadow did not show: what agents do anyway
	ShadowStrayed int     `json:"shadow_strayed"`
	ToolCalls     int     `json:"tool_calls"`
	Started       int     `json:"started"`     // tool calls whose hook started the program
	StartedP95    float64 `json:"started_p95"` // milliseconds it then took, without starting it

	// Filled by the caller, who can run the installed hook, in turns with a shell that does nothing: milliseconds.
	HookP95  float64 `json:"hook_p95_ms,omitempty"`
	ShellP95 float64 `json:"shell_p95_ms,omitempty"`
	HookAdds float64 `json:"hook_adds_ms,omitempty"` // what the hook takes over that shell, in the median

	// AnySession is a followed session, for the caller's timing.
	AnySession string `json:"-"`
}

// toolCall is one tool call of a transcript.
type toolCall struct {
	at  time.Time
	bus bool
}

// ReadCanary works the report out for what happened since.
func ReadCanary(since time.Time) Canary {
	r := Canary{Setting: config.LoadDeliver().String(), Since: since.Format("2006-01-02 15:04")}
	var lines []logLine
	for _, name := range []string{deliverLog + ".1", deliverLog} {
		lines = append(lines, readDeliverLog(deliverPath(name), since)...)
	}
	works := map[string]work{}
	files, _ := filepath.Glob(deliverPath("*.json"))
	for _, f := range files {
		id := strings.TrimSuffix(filepath.Base(f), ".json")
		if w, ok := loadWork(id); ok {
			works[id] = w
			if _, err := os.Stat(deliverPath(id + ".now")); err != nil {
				r.AnySession = id
			}
		}
	}
	calls := map[string][]toolCall{}
	for id, w := range works {
		cs, active := readTranscript(w.Transcript, later(since, w.Since))
		if active > 0 {
			r.Sessions++
		}
		r.ActiveHours += active.Hours()
		r.ToolCalls += len(cs)
		calls[id] = cs
	}

	var now, idle, brk []time.Duration
	var ran []float64
	points := map[string][]time.Time{} // by session: the times something came up after a tool call
	type delivery struct {
		s     string
		at    time.Time
		shown bool
	}
	var deliveries []delivery
	for _, l := range lines {
		if l.ID == "" {
			if l.Point == AfterTool {
				ran = append(ran, l.Ms)
			}
			continue
		}
		r.Decisions++
		if l.Shown {
			r.Shown++
		}
		if w, ok := works[l.S]; ok && l.Sent.Before(w.Since) {
			r.Backlog++
		} else if l.Moment == MomentNow.String() {
			if l.Point == OnPrompt && !slices.ContainsFunc(calls[l.S], func(c toolCall) bool { return c.at.After(l.Sent) && c.at.Before(l.At) }) {
				idle = append(idle, l.At.Sub(l.Sent))
			} else {
				now = append(now, l.At.Sub(l.Sent))
			}
		} else {
			brk = append(brk, l.At.Sub(l.Sent))
		}
		if l.Point == AfterTool {
			if ts := points[l.S]; len(ts) == 0 || !ts[len(ts)-1].Equal(l.At) {
				points[l.S] = append(ts, l.At)
			}
		}
		if n := len(deliveries); n == 0 || deliveries[n-1].s != l.S || !deliveries[n-1].at.Equal(l.At) {
			deliveries = append(deliveries, delivery{l.S, l.At, l.Shown})
		}
	}
	r.Now, r.NowIdle, r.Break = delaysOf(now), delaysOf(idle), delaysOf(brk)
	for _, ts := range points {
		r.Interruptions += len(ts)
		for i := 1; i < len(ts); i++ {
			if gap := ts[i].Sub(ts[i-1]).Minutes(); r.ClosestMin == 0 || gap < r.ClosestMin {
				r.ClosestMin = gap
			}
		}
	}
	for _, d := range deliveries {
		n, bus := 0, 0
		for _, c := range calls[d.s] {
			if c.at.After(d.at) && n < strayWindow {
				n++
				if c.bus {
					bus++
				}
			}
		}
		switch {
		case n < strayWindow:
		case d.shown:
			r.Followed++
			if bus >= strayCalls {
				r.Strayed++
			}
		default:
			r.ShadowAfter++
			if bus >= strayCalls {
				r.ShadowStrayed++
			}
		}
	}
	r.Started, r.StartedP95 = len(ran), Percentile(ran, 95)
	return r
}

func later(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}

func delaysOf(ds []time.Duration) Delays {
	if len(ds) == 0 {
		return Delays{}
	}
	slices.Sort(ds)
	return Delays{len(ds), ds[len(ds)/2].Minutes(), ds[len(ds)*9/10].Minutes()}
}

// Percentile is the pth percentile of xs, 0 for none.
func Percentile(xs []float64, p int) float64 {
	if len(xs) == 0 {
		return 0
	}
	xs = slices.Sorted(slices.Values(xs))
	return xs[len(xs)*p/100]
}

func readDeliverLog(path string, since time.Time) []logLine {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	var out []logLine
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		var l logLine
		if json.Unmarshal(sc.Bytes(), &l) == nil && !l.At.Before(since) {
			out = append(out, l)
		}
	}
	return out
}

// readTranscript lists the session's own tool calls (not its subagents') after since, and how long it was at
// work: the time between two lines, a gap of more than five minutes counted as five.
func readTranscript(path string, since time.Time) (cs []toolCall, active time.Duration) {
	f, err := os.Open(path)
	if err != nil {
		return nil, 0
	}
	defer f.Close()
	var last time.Time
	for r := bufio.NewReaderSize(f, 1<<20); ; {
		b, err := r.ReadBytes('\n')
		var l struct {
			Type      string          `json:"type"`
			At        time.Time       `json:"timestamp"`
			Sidechain bool            `json:"isSidechain"`
			Message   json.RawMessage `json:"message"`
		}
		if json.Unmarshal(b, &l) == nil && !l.Sidechain && l.At.After(since) && (l.Type == "user" || l.Type == "assistant") {
			if !last.IsZero() && l.At.After(last) {
				active += min(l.At.Sub(last), 5*time.Minute)
			}
			last = l.At
			var m struct {
				Content []struct {
					Type  string `json:"type"`
					Name  string `json:"name"`
					Input any    `json:"input"`
				} `json:"content"`
			}
			if l.Type == "assistant" && json.Unmarshal(l.Message, &m) == nil {
				for _, c := range m.Content {
					if c.Type == "tool_use" {
						cs = append(cs, toolCall{l.At, isBusCall(deliverInput{ToolName: c.Name, ToolInput: c.Input})})
					}
				}
			}
		}
		if err != nil {
			return cs, active
		}
	}
}

// Print writes the report as a person reads it: each number beside its target.
func (r Canary) Print(w io.Writer) {
	verdict := func(known, ok bool) string {
		switch {
		case !known:
			return "nothing to measure yet"
		case ok:
			return "ok"
		}
		return "MISSED"
	}
	fmt.Fprintf(w, "delivery canary since %s, setting: %s\n", r.Since, r.Setting)
	fmt.Fprintf(w, "  decisions               %d in %d session(s), %.1f active hours; %d shown, %d only in shadow\n", r.Decisions, r.Sessions, r.ActiveHours, r.Shown, r.Decisions-r.Shown)
	if r.Backlog > 0 {
		fmt.Fprintf(w, "                          %d of them were sent before their session was followed and are not in the delays\n", r.Backlog)
	}
	late := verdict(r.Now.N > 0, r.Now.P50 <= targetNow.Minutes())
	if r.Now.N > 0 && r.Now.N < minDelays {
		late = fmt.Sprintf("too few to judge, it takes %d", minDelays)
	}
	fmt.Fprintf(w, "  urgent and answers      n=%d, p50 %.1f min, p90 %.1f min   target p50 at most %.0f min: %s\n", r.Now.N, r.Now.P50, r.Now.P90, targetNow.Minutes(), late)
	if r.NowIdle.N > 0 {
		fmt.Fprintf(w, "    for an idle session   n=%d, p50 %.1f min, p90 %.1f min   no target: they wait for its person, nothing wakes it\n", r.NowIdle.N, r.NowIdle.P50, r.NowIdle.P90)
	}
	fmt.Fprintf(w, "  questions and notes     n=%d, p50 %.1f min, p90 %.1f min\n", r.Break.N, r.Break.P50, r.Break.P90)
	rate := 0.0
	if r.ActiveHours > 0 {
		rate = float64(r.Interruptions) / r.ActiveHours
	}
	fmt.Fprintf(w, "  interruptions           %d, %.2f an active hour; the closest two in one session %.0f min apart   target at least %.0f: %s\n",
		r.Interruptions, rate, r.ClosestMin, interruptEvery.Minutes(), verdict(r.ClosestMin > 0, r.ClosestMin >= interruptEvery.Minutes()))
	percent := func(n, of int) int {
		if of == 0 {
			return 0
		}
		return 100 * n / of
	}
	fmt.Fprintf(w, "  straying                %d of %d deliveries had %d+ bus calls in the next %d tool calls (%d%%)   target at most %d%%: %s\n",
		r.Strayed, r.Followed, strayCalls, strayWindow, percent(r.Strayed, r.Followed), targetStray, verdict(r.Followed > 0, percent(r.Strayed, r.Followed) <= targetStray))
	fmt.Fprintf(w, "                          after a message shadow did not show: %d of %d (%d%%)\n", r.ShadowStrayed, r.ShadowAfter, percent(r.ShadowStrayed, r.ShadowAfter))
	if r.HookP95 > 0 {
		v := verdict(true, r.HookP95 <= HookTarget)
		if r.HookP95 > HookTarget && !r.slow() {
			v = "over it, as an empty shell is: the machine is loaded, not the hook"
		}
		fmt.Fprintf(w, "  hook after a tool call  p95 %.1f ms now (an empty shell: p95 %.1f ms; the hook adds %.1f ms in the median)   target at most %.0f ms: %s\n", r.HookP95, r.ShellP95, r.HookAdds, HookTarget, v)
	}
	fmt.Fprintf(w, "                          it started the program for %d of %d tool calls (%d%%); that run took p95 %.1f ms, its start not counted\n", r.Started, r.ToolCalls, percent(r.Started, r.ToolCalls), r.StartedP95)
	fmt.Fprintln(w, r.next())
}

// HookTarget is the most the hook after a tool call may take, p95, in milliseconds.
const HookTarget = 20.0

// slow reports whether the hook misses its target by its own doing: on a loaded machine a shell that does
// nothing can take longer than the target.
func (r Canary) slow() bool {
	return r.HookP95 > HookTarget && (r.ShellP95 <= HookTarget || r.HookAdds > 2)
}

// next says what the numbers allow.
func (r Canary) next() string {
	late := r.Now.N >= minDelays && r.Now.P50 > targetNow.Minutes()
	switch mode, _, _ := strings.Cut(r.Setting, " "); {
	case mode == config.DeliverOff:
		return "next: `aivoicebus deliver shadow` starts it"
	case r.slow() || late || r.ClosestMin > 0 && r.ClosestMin < interruptEvery.Minutes() || r.Followed >= minFollowed && 100*r.Strayed > targetStray*r.Followed:
		return "next: a target is missed; `aivoicebus deliver off` turns it off"
	case r.Decisions < minDecisions:
		return fmt.Sprintf("next: wait; %d decisions of the %d the step needs", r.Decisions, minDecisions)
	case mode == config.DeliverShadow:
		return "next: shadow passes; `aivoicebus deliver on --share 25` shows them in one session of four"
	case r.Followed < minFollowed: // what shadow decided before does not say what agents do with a message they see
		return fmt.Sprintf("next: wait; %d shown messages with enough work after them of the %d it takes to say whether they lead agents off", r.Followed, minFollowed)
	}
	return "next: this step passes; raise --share"
}
