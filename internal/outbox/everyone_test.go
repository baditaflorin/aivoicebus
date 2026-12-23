package outbox

import (
	"strings"
	"testing"
	"time"

	"github.com/baditaflorin/aivoicebus/internal/msg"
)

func TestEveryoneRefusalNamesTheNarrowerTargets(t *testing.T) {
	now := time.Date(2026, 1, 2, 12, 0, 0, 0, time.UTC)
	at := func(me, repo string, ago time.Duration) msg.RosterEntry {
		return msg.RosterEntry{Me: me, Seen: now.Add(-ago), Labels: msg.Labels{"repo": repo}}
	}
	roster := []msg.RosterEntry{
		at("lap/claude.me", "alpha", 0), // the sender does not count
		at("lap/claude.a1", "alpha", time.Minute),
		at("desk/claude.b1", "beta", time.Minute), at("desk/claude.b2", "beta", 29*time.Minute),
		at("desk/claude.b3", "beta", 31*time.Minute), // seen today, not live
		at("desk/claude.old", "gamma", 25*time.Hour), // not seen today
	}
	got := everyoneRefusal(roster, "lap/claude.me", "alpha", now)
	for _, want := range []string{"(4 seen in the last 24h, 3 live now)", "--to @repo=alpha (1), @repo=beta (2)\n", `--why "..."`} {
		if !strings.Contains(got, want) {
			t.Errorf("lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "gamma") {
		t.Errorf("nobody works in gamma now:\n%s", got)
	}
	if got := everyoneRefusal(nil, "lap/claude.me", "", now); strings.Contains(got, "@repo") || !strings.Contains(got, "--why") {
		t.Errorf("nobody else: %s", got)
	}
}

func TestLintSummaryAsksOnlyALongTextWithNoShortFirstLine(t *testing.T) {
	long := strings.Repeat("word ", 130)
	for _, c := range []struct {
		body, to string
		want     string
	}{
		{long, "lap/claude.a1", "so its reader knows"},
		{long, "@repo=x", "all a session start shows"},
		{"the build is red, please look\n" + long, "lap/claude.a1", ""},
		{strings.Repeat("a", SummaryOver), "all", ""},
	} {
		got := LintSummary(c.body, c.to)
		if (got == "") != (c.want == "") || !strings.Contains(got, c.want) {
			t.Errorf("%d characters to %s: %q, want %q", len(c.body), c.to, got, c.want)
		}
	}
}

func TestWithReasonGoesUnderTheText(t *testing.T) {
	if got := withReason("nodes restart at 15:00Z", " all\nof them  drop "); got != "nodes restart at 15:00Z\nto everyone because: all of them drop" {
		t.Errorf("%q", got)
	}
	if got := withReason("x", " "); got != "x" {
		t.Errorf("%q", got)
	}
}
