package msg

import (
	"slices"
	"strings"
	"time"
)

// A standing rule is a message the person signed with their fingerprint whose first line says so:
//
//	[standing-rule NAME until 2027-01-08T12:00Z]
//	long jobs must be safe to restart
//
// or "[standing-rule NAME off]", which ends it. The line is part of the signed text, so the name and
// the end date are the person's own words, and the message's target (all, or @repo=x) is the rule's
// scope, signed as well. Nothing here is a field of the wire format. A newer rule of the same name and
// scope replaces an older one. Only the person's word counts: the same line on any other message is a
// peer's note like any other, and replaces nothing.

const rulePrefix = "[standing-rule "

// ruleTime is how a rule's end is written: short enough to read in the fingerprint dialog.
const ruleTime = "2006-01-02T15:04Z"

// Rule is one standing rule.
type Rule struct {
	Name  string
	Scope string    // the target: all, or a selector with a repo
	Until time.Time // zero on one that ends the rule
	Off   bool
	Text  string
	ID    string
	At    time.Time
}

// RuleBody is the text of a standing rule: until is when it ends, and off ends the rule of that name.
func RuleBody(name, text string, until time.Time, off bool) string {
	end := "until " + until.UTC().Format(ruleTime)
	if off {
		end = "off"
	}
	return strings.TrimRight(rulePrefix+name+" "+end+"]\n"+text, "\n")
}

// RuleShaped reports whether body opens like a standing rule. It says nothing of who wrote it.
func RuleShaped(body string) bool { return strings.HasPrefix(body, rulePrefix) }

// RuleScope reports whether to can be the scope of a standing rule: everyone, or a selector that
// names a repository.
func RuleScope(to string) bool {
	if to == "all" {
		return true
	}
	terms, ok := strings.CutPrefix(to, "@")
	return ok && slices.ContainsFunc(strings.Split(terms, ","), func(t string) bool { return strings.HasPrefix(t, "repo=") })
}

// PersonRule reads m as a standing rule of the person's: m was read by this machine, which found the
// fingerprint mark on it valid (Person and PersonBy are set by the reading client alone). A passkey's
// mark does not count, because the page's dialog does not show the words that are signed.
func PersonRule(m Message) (Rule, bool) {
	if m.Person == "" || m.PersonBy != PersonFingerprint || m.Retracted != nil || !RuleScope(m.To) {
		return Rule{}, false
	}
	head, text, _ := strings.Cut(m.Body, "\n")
	rest, ok := strings.CutPrefix(head, rulePrefix)
	rest, closed := strings.CutSuffix(rest, "]")
	name, end, _ := strings.Cut(rest, " ")
	if !ok || !closed || !ValidWantKey(name) {
		return Rule{}, false
	}
	r := Rule{Name: name, Scope: m.To, Text: strings.TrimSpace(text), ID: m.ID, At: m.At}
	if end == "off" {
		r.Off = true
		return r, true
	}
	until, ok := strings.CutPrefix(end, "until ")
	t, err := time.Parse(ruleTime, until)
	if !ok || err != nil || r.Text == "" {
		return Rule{}, false
	}
	r.Until = t
	return r, true
}

// PersonFingerprint is Message.PersonBy for a mark made with the person's fingerprint.
const PersonFingerprint = "fingerprint"

// StandingRules is what stands at now among ms: for each name and scope the newest of the person's
// rules, unless it ends the rule, or has run out. Sorted by name, then scope. A message may be in ms
// more than once.
func StandingRules(ms []Message, now time.Time) []Rule {
	type newest struct {
		r       Rule
		expired bool
	}
	by := map[string]newest{}
	for _, m := range ms {
		r, ok := PersonRule(m)
		if !ok {
			continue
		}
		k := r.Name + "\x00" + r.Scope
		if cur, ok := by[k]; !ok || r.At.After(cur.r.At) || r.At.Equal(cur.r.At) && r.ID > cur.r.ID {
			by[k] = newest{r, m.Expired(now)}
		}
	}
	var out []Rule
	for _, n := range by {
		if !n.r.Off && !n.expired && n.r.Until.After(now) {
			out = append(out, n.r)
		}
	}
	slices.SortFunc(out, func(a, b Rule) int {
		if c := strings.Compare(a.Name, b.Name); c != 0 {
			return c
		}
		return strings.Compare(a.Scope, b.Scope)
	})
	return out
}
