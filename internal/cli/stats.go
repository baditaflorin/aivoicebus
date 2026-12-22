package cli

import (
	"errors"
	"fmt"
	"net/http"
	"sort"
	"time"

	"github.com/baditaflorin/aivoicebus/internal/client"
	"github.com/baditaflorin/aivoicebus/internal/config"
	"github.com/baditaflorin/aivoicebus/internal/msg"
	"github.com/baditaflorin/aivoicebus/internal/needs"
	"github.com/baditaflorin/aivoicebus/internal/outbox"
	"github.com/baditaflorin/aivoicebus/internal/view"
)

// The scorecard: how much the bus prints for each session here, how often tasks are finished without
// the person, how long a task waits to be taken, and how many nodes answer. The numbers a change to
// this program is meant to move.

type sessionRead struct {
	Me    string `json:"session"`
	Chars int    `json:"chars"`
}

type statsView struct {
	Since time.Time `json:"since"`
	// Sessions is this machine's only: what each was given, in characters.
	Sessions        []sessionRead  `json:"sessions"`
	CharsMedian     int            `json:"chars_per_session_median"`
	Tasks           *msg.TaskStats `json:"tasks,omitempty"` // every machine's, as a node counted them
	TasksNotCounted string         `json:"tasks_not_counted,omitempty"`
	NodesLive       int            `json:"nodes_live"`
	Nodes           int            `json:"nodes"`
}

func init() { agentReads["stats"] = true }

func statsCmd(args []string, s Streams) error {
	fs := newFlagSet("stats")
	since := fs.String("since", "7d", "how far back (24h, 7d, 30d)")
	asJSON := fs.Bool("json", false, "print it as JSON")
	if err := parseFlags(fs, args, s); err != nil {
		return err
	}
	span, err := msg.ParseSpan(*since)
	if fs.NArg() != 0 || err != nil {
		return outbox.Usagef("usage: stats [--since 7d] [--json]")
	}
	c, err := client.FromEnv()
	if err != nil {
		return err
	}
	now := time.Now()
	v := statsView{Since: now.Add(-span).UTC(), Nodes: len(c.URLs)}
	v.Sessions = sessionReads(config.ReadUsage(v.Since))
	if n := len(v.Sessions); n > 0 {
		v.CharsMedian = v.Sessions[n/2].Chars
	}
	hs, _ := c.Healths() // none answering is a number too
	v.NodesLive = len(hs)
	switch st, err := c.TaskStats(v.Since); {
	case err == nil:
		v.Tasks = &st
	default:
		var se *client.StatusError
		switch {
		case errors.As(err, &se) && se.Code == http.StatusNotFound:
			v.TasksNotCounted = "the nodes are from before they counted tasks: ask the user to update them"
		case client.IsUnreachable(err):
			v.TasksNotCounted = "no node answered: `aivoicebus doctor` says why"
		default:
			return err
		}
	}
	if *asJSON {
		return writeJSON(s.Out, v)
	}
	printStats(s, v, now)
	return nil
}

// sessionReads is what each session was given, most first; a session given nothing is not listed.
func sessionReads(lines []config.UsageLine) []sessionRead {
	by := map[string]int{}
	for _, u := range lines {
		by[u.Me] += u.Chars
	}
	out := []sessionRead{}
	for me, n := range by {
		if n > 0 {
			out = append(out, sessionRead{me, n})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].Chars > out[j].Chars || out[i].Chars == out[j].Chars && out[i].Me < out[j].Me
	})
	return out
}

func pct(n, of int) string {
	if of == 0 {
		return "-"
	}
	return fmt.Sprintf("%d%%", (n*100+of/2)/of)
}

func printStats(s Streams, v statsView, now time.Time) {
	fmt.Fprintf(s.Out, "aivoicebus since %s\n\n", view.When(v.Since, now))
	row := func(what, value string) { fmt.Fprintf(s.Out, "  %-34s %s\n", what, value) }
	if t := v.Tasks; t != nil {
		live := t.Sent - t.Withdrawn
		row("tasks sent to agents", fmt.Sprintf("%d (%d more withdrawn)", live, t.Withdrawn))
		row("taken by a session", fmt.Sprintf("%d (%s)", t.Taken, pct(t.Taken, live)))
		row("closed: answered or done", fmt.Sprintf("%d (%s)", t.Closed, pct(t.Closed, live)))
		row("closed without the person", fmt.Sprintf("%d of %d closed (%s)", t.ClosedAlone, t.Closed, pct(t.ClosedAlone, t.Closed)))
		row("nobody took in "+needs.Age(int64(msg.EscalateAfter/time.Second)), fmt.Sprintf("%d (%d of them expired)", t.Untaken, t.ExpiredUntaken))
		claim := "-"
		if t.Taken > 0 {
			claim = fmt.Sprintf("half within %s, 9 in 10 within %s", needs.Age(t.ClaimP50), needs.Age(t.ClaimP90))
		}
		row("time to claim", claim)
	} else {
		row("tasks", v.TasksNotCounted)
	}
	reads := "none recorded"
	if n := len(v.Sessions); n > 0 {
		reads = fmt.Sprintf("%d sessions here, median %d, most %d (`aivoicebus tokens`: what reached them)", n, v.CharsMedian, v.Sessions[0].Chars)
	}
	row("characters printed per session", reads)
	row("live nodes", fmt.Sprintf("%d of %d", v.NodesLive, v.Nodes))
}
