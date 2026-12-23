package cli

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"sort"
	"strconv"
	"time"

	"github.com/baditaflorin/aivoicebus/internal/config"
	"github.com/baditaflorin/aivoicebus/internal/identity"
	"github.com/baditaflorin/aivoicebus/internal/msg"
	"github.com/baditaflorin/aivoicebus/internal/outbox"
	"github.com/baditaflorin/aivoicebus/internal/transcript"
	"github.com/baditaflorin/aivoicebus/internal/view"
	"github.com/baditaflorin/aivoicebus/internal/worker"
)

// tokensCmd says what aivoicebus cost on this machine. For a session whose transcript is here (Claude
// Code) that is measured: the requests it caused, what reached the context, the wake-ups. For any other
// it is only what was printed for it, which may be far more than it read. Then the worker's runs (the
// tokens the agents reported).

const charsPerToken = 4

type sessionCost struct {
	Me string `json:"session"`
	// Measured is from the session's transcript; without one the three counts below are all there is.
	Measured  *transcript.Session `json:"measured,omitempty"`
	HookChars int                 `json:"hook_chars"` // printed for it, as the usage log has it
	MCPChars  int                 `json:"mcp_chars"`
	CLIChars  int                 `json:"cli_chars"`
	EstTokens int                 `json:"est_tokens"` // of what was measured, else of what was printed
}

type workerCost struct {
	Runs      int     `json:"runs"`
	Reported  int     `json:"runs_with_counts"`
	TokensIn  int     `json:"tokens_in"`
	Cached    int     `json:"cached_tokens_in"`
	TokensOut int     `json:"tokens_out"`
	CostUSD   float64 `json:"cost_usd"`
}

type tokensView struct {
	Since    time.Time     `json:"since"`
	Sessions []sessionCost `json:"sessions"`
	Context  int           `json:"context_est_tokens"` // measured
	Printed  int           `json:"printed_est_tokens"` // printed, not measured
	// Total is every measured session together, those the bus never touched too.
	Total    transcript.Session `json:"measured_total"`
	Measured int                `json:"measured_sessions"`
	Worker   workerCost         `json:"worker"`
	Note     string             `json:"note"`
}

func tokensCmd(args []string, s Streams) error {
	fs := newFlagSet("tokens")
	since := fs.Duration("since", 24*time.Hour, "how far back")
	top := fs.Int("top", 10, "how many sessions to list (0: all)")
	asJSON := fs.Bool("json", false, "print it as JSON")
	if err := parseFlags(fs, args, s); err != nil {
		return err
	}
	if fs.NArg() != 0 || *top < 0 {
		return outbox.Usagef("usage: tokens [--since 24h] [--top 10] [--json]")
	}
	from := time.Now().Add(-*since)
	v := tokensView{Since: from.UTC(), Note: "a session with `measured` was read from its transcript; for the others the characters are what was printed, not what reached the model. About 4 characters a token. Worker runs are what the agents reported"}
	by := map[string]*sessionCost{}
	for _, u := range config.ReadUsage(from) {
		if u.Friction != "" {
			continue // a failure, not context: `retro` counts those
		}
		c := by[u.Me]
		if c == nil {
			c = &sessionCost{Me: u.Me}
			by[u.Me] = c
		}
		switch {
		case len(u.What) > 5 && u.What[:5] == "hook:":
			c.HookChars += u.Chars
		case len(u.What) > 4 && u.What[:4] == "mcp:":
			c.MCPChars += u.Chars
		default:
			c.CLIChars += u.Chars
		}
	}
	for _, t := range transcript.Read(transcript.Dir(), from) {
		v.Total.Add(t)
		v.Measured++
		me := identity.Label() + "/claude." + t.ID[:min(4, len(t.ID))]
		c := by[me]
		if c == nil {
			c = &sessionCost{Me: me}
		}
		if t.Bus == 0 && t.HookChars == 0 && t.BusWakes == 0 {
			delete(by, me) // the log has it, but nothing of the bus's reached it
			continue
		}
		if c.Measured == nil {
			c.Measured = &transcript.Session{}
		}
		c.Measured.Add(t)
		by[me] = c
	}
	for _, c := range by {
		if m := c.Measured; m != nil {
			c.EstTokens = m.Chars() / charsPerToken
			v.Context += c.EstTokens
		} else {
			c.EstTokens = (c.HookChars + c.MCPChars + c.CLIChars) / charsPerToken
			v.Printed += c.EstTokens
		}
		v.Sessions = append(v.Sessions, *c)
	}
	sort.Slice(v.Sessions, func(i, j int) bool { return dearer(v.Sessions[i], v.Sessions[j]) })
	if f, err := os.Open(worker.LogPath()); err == nil {
		sc := bufio.NewScanner(f)
		for sc.Scan() {
			var e worker.Entry
			if json.Unmarshal(sc.Bytes(), &e) != nil || e.At.Before(from) || (e.Outcome != "ran" && e.Outcome != "cancelled" && e.Outcome != "withheld") {
				continue
			}
			v.Worker.Runs++
			if e.Usage != nil {
				v.Worker.Reported++
				v.Worker.TokensIn += e.Usage.Input
				v.Worker.Cached += e.Usage.Cached
				v.Worker.TokensOut += e.Usage.Output + e.Usage.Reasoning
				v.Worker.CostUSD += e.Usage.CostUSD
			}
		}
		f.Close()
	}
	if *asJSON {
		if v.Sessions == nil {
			v.Sessions = []sessionCost{}
		}
		return writeJSON(s.Out, v)
	}
	fmt.Fprintf(s.Out, "aivoicebus on this machine since %s\n\n", view.When(from, time.Now()))
	printCost(s.Out, v, *top)
	w := v.Worker
	fmt.Fprintf(s.Out, "\nworker runs: %d", w.Runs)
	if w.Reported > 0 {
		fmt.Fprintf(s.Out, " (%d reported counts): %d tokens in (%d cached), %d out", w.Reported, w.TokensIn, w.Cached, w.TokensOut)
		if w.CostUSD > 0 {
			fmt.Fprintf(s.Out, ", $%.4f", w.CostUSD)
		}
	}
	fmt.Fprintln(s.Out)
	return nil
}

// dearer orders the sessions: the measured first, by the context their extra requests read again (the
// dear part), then by characters.
func dearer(a, b sessionCost) bool {
	if (a.Measured != nil) != (b.Measured != nil) {
		return a.Measured != nil
	}
	if a.Measured != nil && a.Measured.OnlyRead != b.Measured.OnlyRead {
		return a.Measured.OnlyRead > b.Measured.OnlyRead
	}
	if a.EstTokens != b.EstTokens {
		return a.EstTokens > b.EstTokens
	}
	return a.Me < b.Me
}

func printCost(w io.Writer, v tokensView, top int) {
	t := v.Total
	if v.Measured == 0 {
		fmt.Fprintln(w, "measured: nothing, no transcript of Claude Code from this period is here")
	} else {
		fmt.Fprintf(w, "measured in the transcripts of %d session(s) (what reached the model):\n", v.Measured)
		fmt.Fprintf(w, "  extra requests  %d of %d only ran aivoicebus; each read the whole context again, %s tokens from the cache in all\n", t.BusOnly, t.Requests, short(t.OnlyRead))
		fmt.Fprintf(w, "                  %d more ran it next to other work: no extra request\n", t.Bus-t.BusOnly)
		fmt.Fprintf(w, "  text            %s characters from hooks, at most %s from commands (%s surely the bus's): ~%s tokens\n", short(t.HookChars), short(t.CommandChars), short(t.OnlyChars), short(t.Chars()/charsPerToken))
		fmt.Fprintf(w, "  wake-ups        %d by a wait on the bus, %d of them after over an hour (%s tokens written to the cache again)\n", t.BusWakes, t.BusCold, short(t.BusColdWritten))
		fmt.Fprintf(w, "                  for comparison, everything that woke a session after over an hour: %d (%s tokens)\n", t.Cold, short(t.ColdWritten))
	}
	n, printed := 0, 0
	for _, c := range v.Sessions {
		m := c.Measured
		if m == nil {
			printed++
			continue
		}
		if n++; top > 0 && n > top {
			continue
		}
		if n == 1 {
			fmt.Fprintf(w, "\n  %-36s %6s %9s %9s %9s %6s\n", "SESSION", "EXTRA", "RE-READ", "COMMANDS", "HOOKS", "WAKES")
		}
		fmt.Fprintf(w, "  %-36s %6d %9s %9s %9s %6d\n", msg.SafeName(c.Me), m.BusOnly, short(m.OnlyRead), short(m.CommandChars), short(m.HookChars), m.BusWakes)
	}
	if top > 0 && n > top {
		fmt.Fprintf(w, "  and %d more (--top 0 lists all)\n", n-top)
	}
	if printed == 0 {
		return
	}
	fmt.Fprintf(w, "\nprinted, not measured (no transcript here; a pipe may have kept most of it from the model): ~%s tokens\n", short(v.Printed))
	n = 0
	for _, c := range v.Sessions {
		if c.Measured != nil {
			continue
		}
		if n++; top > 0 && n > top {
			fmt.Fprintf(w, "  and %d more\n", printed-top)
			break
		}
		fmt.Fprintf(w, "  %-36s hooks %s, MCP %s, commands %s characters\n", msg.SafeName(c.Me), short(c.HookChars), short(c.MCPChars), short(c.CLIChars))
	}
}

// short is n for a line read at a glance: 940, 12k, 3.4M.
func short(n int) string {
	switch {
	case n < 10_000:
		return strconv.Itoa(n)
	case n < 1_000_000:
		return fmt.Sprintf("%dk", (n+500)/1000)
	}
	return fmt.Sprintf("%.1fM", float64(n)/1e6)
}
