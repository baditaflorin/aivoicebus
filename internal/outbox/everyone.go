package outbox

import (
	"fmt"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/baditaflorin/aivoicebus/internal/msg"
	"github.com/baditaflorin/aivoicebus/internal/view"
)

// Two things a sender is told while the message can still be made cheaper for its readers: that `all`
// is seldom who it is for, and that a long text needs a first line that says it all.

// SummaryOver is the longest text, in characters, that needs no summary line.
const SummaryOver = 600

// maxReposShown is how many repositories a refusal of `all` names before it counts the rest.
const maxReposShown = 4

// everyone reports whether to is every session on every machine.
func everyone(to string) bool { return to == "all" || to == "*/*" }

// withReason is body with the sender's reason for writing to everyone on a line of its own, at the end:
// a session start shows the first line of such a message, so the reason costs its readers nothing.
func withReason(body, why string) string {
	if why = strings.Join(strings.Fields(why), " "); why == "" {
		return body
	}
	return body + "\nto everyone because: " + why
}

// everyoneRefusal is what a message to all says instead of being sent when it gives no reason: whom it
// would reach, the narrower targets there are now, and how to send it all the same. repo is the sender's.
func everyoneRefusal(roster []msg.RosterEntry, me, repo string, now time.Time) string {
	seen, live := 0, 0
	repos := map[string]int{}
	for _, e := range roster {
		if strings.EqualFold(e.Me, me) || msg.IsProbe(e.Me) || now.Sub(e.Seen) > ReachWindow {
			continue
		}
		seen++
		if isLive(e, now, LiveWithin) {
			live++
			if r := e.Labels["repo"]; r != "" {
				repos[r]++
			}
		}
	}
	names := make([]string, 0, len(repos))
	for r := range repos {
		names = append(names, r)
	}
	sort.Slice(names, func(i, j int) bool {
		a, b := names[i], names[j]
		if (a == repo) != (b == repo) {
			return a == repo
		}
		return repos[a] > repos[b] || repos[a] == repos[b] && a < b
	})
	var b strings.Builder
	fmt.Fprintf(&b, "refused: all is every session on every machine (%d seen in the last %s, %d live now), and each one that starts later today.\n", seen, ReachWindowText, live)
	if len(names) > 0 {
		shown := names[:min(len(names), maxReposShown)]
		parts := make([]string, len(shown))
		for i, r := range shown {
			parts[i] = fmt.Sprintf("@repo=%s (%d)", view.Name(r, 40), repos[r])
		}
		line := strings.Join(parts, ", ")
		if more := len(names) - len(shown); more > 0 {
			line += fmt.Sprintf(", +%d more", more)
		}
		fmt.Fprintf(&b, "  live now, by repository:   --to %s\n", line)
	}
	b.WriteString("  everyone does need it:     run it again with the reason, --why \"...\"")
	return b.String()
}

// LintSummary asks for a first line that says it all when body is long and has none, "" otherwise. It
// only advises: the message goes as it is, since sending it again would cost more than its length.
func LintSummary(body, to string) string {
	first, _, _ := strings.Cut(strings.TrimSpace(body), "\n")
	n, line := utf8.RuneCountInString(body), utf8.RuneCountInString(strings.TrimSpace(first))
	if n <= SummaryOver || line <= view.HeadlineRunes {
		return ""
	}
	why := "so its reader knows at once what it is and what you need"
	if msg.IsBroadcast(to) {
		why = "since that line is all a session start shows of a message to a group"
	}
	return fmt.Sprintf("note: %d characters and no summary; next time open with one line of at most %d characters that says it all, %s", n, view.HeadlineRunes, why)
}
