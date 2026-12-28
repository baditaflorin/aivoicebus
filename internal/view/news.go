package view

import (
	"fmt"
	"io"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/baditaflorin/aivoicebus/internal/msg"
)

// A note to a group is read once and then buried: the reader of a busy day has dozens of them and
// no way to tell which still hold. `news` is the state rather than the stream: what still stands,
// one line a subject.

// NewsBudget is the most characters `news` prints.
const NewsBudget = 2500

// newsHeadline is how much of a note its subject's line keeps.
const newsHeadline = 90

// standing reports whether m is a note to a group that still holds at now: nothing that has to be
// taken or answered (those are `queue` and `needs`), and not run out, withdrawn or amended.
func standing(m msg.Message, now time.Time) bool {
	if _, rule := msg.PersonRule(m); rule { // told with the standing rules, not as news
		return false
	}
	return msg.IsBroadcast(m.To) && m.Kind == "" && !msg.PersonOnly(m) && !msg.IsSystemSender(m.From) &&
		m.Retracted == nil && m.AmendedBy == nil && !m.Expired(now)
}

// subject is one line of the news: its newest note and how many more stand under it.
type subject struct {
	newest msg.Message
	key    string
	more   int
}

// subjects groups the notes that stand among ms by subject: the --key the sender gave, else the
// session that sent it. A note its sender replaced (--key, --supersedes) is gone, not counted.
// Urgent subjects first, then the newest.
func subjects(ms []msg.Message, now time.Time) (out []subject, notes int) {
	var replacers []msg.Message // the few that say they replace something, so the rest are not compared with each other
	for _, b := range ms {
		if w := msg.WantsOf(b); b.Retracted == nil && (w.Key != "" || w.Supersedes != "") {
			replacers = append(replacers, b)
		}
	}
	at := map[string]int{}
next:
	for _, m := range ms {
		if !standing(m, now) {
			continue
		}
		for _, b := range replacers {
			if msg.Replaces(b, m) {
				continue next
			}
		}
		notes++
		key := msg.WantsOf(m).Key
		id := m.From
		if key != "" {
			id = msg.KeyIdent(m, key)
		}
		i, ok := at[id]
		if !ok {
			at[id] = len(out)
			out = append(out, subject{newest: m, key: key})
			continue
		}
		out[i].more++
		if m.At.After(out[i].newest.At) {
			out[i].newest = m
		}
	}
	slices.SortStableFunc(out, func(a, b subject) int {
		ua, ub := a.newest.Priority() == msg.PrioUrgent, b.newest.Priority() == msg.PrioUrgent
		switch {
		case ua != ub && ua:
			return -1
		case ua != ub:
			return 1
		}
		return b.newest.At.Compare(a.newest.At)
	})
	return out, notes
}

// line is s as `news` shows it at now.
func (s subject) line(st Style, now time.Time) string {
	m := s.newest
	if _, notice := sealedOrText(m); !notice { // a held or sealed note shows what stands in for it
		m.Body, _ = msg.SplitWants(m.Body)
	}
	body, _ := compactBody(m, newsHeadline)
	var b strings.Builder
	fmt.Fprintf(&b, "%s  %s  %s", st.ID(HeaderRef(m.ID)), st.From(HeaderName(m.From)), st.Dim(Age(m.At, now)))
	if m.To != "all" {
		b.WriteString("  " + st.Dim("->") + " " + oneField(Name(msg.ShortTarget(m.To), compactTargetRunes)))
	}
	b.WriteString(tags(m, st))
	if s.key != "" {
		b.WriteString("  " + st.Dim("key="+oneField(OneLine(s.key, 64))))
	}
	b.WriteString("  " + body)
	if s.more > 0 {
		b.WriteString("  " + st.Dim(fmt.Sprintf("(+%d earlier from it)", s.more)))
	}
	return b.String()
}

// NoticeLines is the lines of News without their frame, those addressed to the repository repo
// first.
func NoticeLines(ms []msg.Message, now time.Time, repo string) []string {
	all, _ := subjects(ms, now)
	about := func(s subject) int {
		if repo != "" && strings.Contains(s.newest.To, "repo="+repo) {
			return 0
		}
		return 1
	}
	slices.SortStableFunc(all, func(a, b subject) int { return about(a) - about(b) })
	out := make([]string, len(all))
	for i, s := range all {
		out[i] = s.line(Style{}, now)
	}
	return out
}

// News writes the announcements that still stand among ms (an inbox read of everything, read or
// not) at now, a line a subject, within NewsBudget, and counts what did not fit.
func News(w io.Writer, ms []msg.Message, now time.Time) {
	st := StyleOf(w)
	all, notes := subjects(ms, now)
	if len(all) == 0 {
		fmt.Fprintln(w, st.Dim("(no announcement stands)"))
		return
	}
	foot := fmt.Sprintf("%d announcement(s) stand, on %d subject(s). One in full: aivoicebus thread ID. All: aivoicebus inbox --all.", notes, len(all))
	const moreReserve = 80
	left := NewsBudget - utf8.RuneCountInString(UntrustedBanner) - utf8.RuneCountInString(foot) - moreReserve
	fmt.Fprintln(w, st.UntrustedBanner())
	for i, s := range all {
		if left -= utf8.RuneCountInString(s.line(Style{}, now)) + 1; left < 0 {
			fmt.Fprintln(w, st.Dim(fmt.Sprintf("+%d more subject(s), older", len(all)-i)))
			break
		}
		fmt.Fprintln(w, s.line(st, now))
	}
	fmt.Fprintln(w, st.Dim(foot))
}
