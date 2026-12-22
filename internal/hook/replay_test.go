package hook

import (
	"bufio"
	"encoding/json"
	"os"
	"slices"
	"sort"
	"testing"
	"time"
)

// A replay of the policy over recorded work: when each session ended a tool call, ended a turn and heard from its person,
// and which messages were sent to it meanwhile. testdata/replay.jsonl is made up (scripts and numbers of no real machine).
// AIVOICEBUS_REPLAY=FILE replays a recording of your own in the same format and prints what came of it:
//
//	{"s":"a","t":120,"ev":"tool"}        tool, turn or prompt, t seconds after the start
//	{"s":"a","t":130,"msg":{"id":"m1","thread":"m1","kind":"question","direct":true}}

type replayLine struct {
	S   string   `json:"s"`
	T   float64  `json:"t"`
	Ev  Point    `json:"ev"`
	Msg *Waiting `json:"msg"`
}

type showing struct {
	session, id, thread string
	at, sent            time.Time
	point               Point
	base                Moment // what the message is, before any brake
}

type replayed struct {
	shown       []showing
	messages    int
	undelivered int           // left for the next session start
	missed      int           // of those, the ones that had a better moment, which never came
	atOnce      int           // interruptions in the middle of work if everything were shown at once
	active      time.Duration // gaps of more than five minutes count as five
}

func readReplay(t *testing.T, path string) []replayLine {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var out []replayLine
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		var l replayLine
		if err := json.Unmarshal(sc.Bytes(), &l); err != nil {
			t.Fatalf("%s: %v", sc.Text(), err)
		}
		if l.Msg != nil {
			l.Msg.At = noon.Add(time.Duration(l.T * float64(time.Second)))
		}
		out = append(out, l)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].T < out[j].T })
	return out
}

// replay walks each session through its recorded work and shows what Decide and May let through.
func replay(lines []replayLine) replayed {
	type session struct {
		w       Working
		waiting []Waiting
		last    time.Time
		pushed  int // messages waiting since the last event, for atOnce
	}
	ss := map[string]*session{}
	var r replayed
	for _, l := range lines {
		s := ss[l.S]
		if s == nil {
			s = &session{w: Working{Threads: map[string]int{}}}
			ss[l.S] = s
		}
		now := noon.Add(time.Duration(l.T * float64(time.Second)))
		if l.Msg != nil {
			r.messages++
			s.waiting = append(s.waiting, *l.Msg)
			s.pushed++
			continue
		}
		if !s.last.IsZero() {
			r.active += min(now.Sub(s.last), 5*time.Minute)
		}
		s.last = now
		if l.Ev == AfterTool && s.pushed > 0 {
			r.atOnce++
		}
		s.pushed = 0
		if l.Ev == OnPrompt {
			s.w.Threads = map[string]int{}
		}
		s.w.Active = now
		var kept []Waiting
		var threads []string
		for _, m := range s.waiting {
			when, _ := Decide(m, s.w, now)
			if !May(m, when, l.Ev, s.w, now) {
				kept = append(kept, m)
				continue
			}
			base, _ := Decide(m, Working{}, now)
			r.shown = append(r.shown, showing{l.S, m.ID, m.Thread, now, m.At, l.Ev, base})
			if !slices.Contains(threads, m.Thread) {
				threads = append(threads, m.Thread)
			}
		}
		s.waiting = kept
		if len(threads) > 0 && l.Ev != OnPrompt {
			for _, id := range threads {
				s.w.Threads[id]++
			}
			s.w.Shown = now
			if l.Ev == TurnEnd {
				s.w.Continued = now
			}
		}
	}
	for _, s := range ss {
		r.undelivered += len(s.waiting)
		for _, m := range s.waiting {
			if base, _ := Decide(m, Working{}, m.At); base > MomentQuiet {
				r.missed++
			}
		}
	}
	return r
}

func (r replayed) delays(base Moment) []time.Duration {
	var ds []time.Duration
	for _, s := range r.shown {
		if s.base == base {
			ds = append(ds, s.at.Sub(s.sent))
		}
	}
	slices.Sort(ds)
	return ds
}

func median(ds []time.Duration) time.Duration {
	if len(ds) == 0 {
		return 0
	}
	return ds[len(ds)/2]
}

// interruptions are the times something was shown in the middle of work, per session.
func (r replayed) interruptions() map[string][]time.Time {
	out := map[string][]time.Time{}
	for _, s := range r.shown {
		if s.point != AfterTool {
			continue
		}
		if ts := out[s.session]; len(ts) == 0 || !ts[len(ts)-1].Equal(s.at) {
			out[s.session] = append(ts, s.at)
		}
	}
	return out
}

func TestAReplayOfRecordedWorkKeepsThePromises(t *testing.T) {
	path, own := os.Getenv("AIVOICEBUS_REPLAY"), true
	if path == "" {
		path, own = "testdata/replay.jsonl", false
	}
	r := replay(readReplay(t, path))
	n := 0
	for s, ts := range r.interruptions() {
		n += len(ts)
		for i := 1; i < len(ts); i++ {
			if gap := ts[i].Sub(ts[i-1]); gap < interruptEvery {
				t.Errorf("session %s was interrupted twice in %v", s, gap)
			}
		}
	}
	now, brk := r.delays(MomentNow), r.delays(MomentBreak)
	t.Logf("%d messages, %.0f active hours; now n=%d p50 %.1fm; break n=%d p50 %.1fm; left for the next start %d (%d of them for want of a moment); interruptions %d, against %d if all came at once",
		r.messages, r.active.Hours(), len(now), median(now).Minutes(), len(brk), median(brk).Minutes(), r.undelivered, r.missed, n, r.atOnce)
	if median(now) > 2*time.Minute {
		t.Errorf("urgent messages and answers took %v in the median, over 2m", median(now))
	}
	if n >= r.atOnce {
		t.Errorf("%d interruptions, no fewer than the %d of showing everything at once", n, r.atOnce)
	}
	if own {
		return
	}
	if len(now) < 10 || len(brk) < 10 || r.undelivered == 0 {
		t.Fatalf("the made-up recording must exercise every moment: now %d, break %d, quiet %d", len(now), len(brk), r.undelivered)
	}
	quiet := 0
	for _, s := range r.shown {
		if s.base == MomentQuiet {
			quiet++
		}
		if s.base == MomentBreak && s.point == AfterTool {
			t.Errorf("message %s was no reason to interrupt session %s", s.id, s.session)
		}
	}
	if quiet > 0 {
		t.Errorf("%d messages that can wait for the next session start were shown before it", quiet)
	}
}
