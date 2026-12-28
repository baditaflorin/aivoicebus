package msg

import (
	"maps"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

// A standing rule is a message the person signed with their fingerprint whose first line says so:
//
//	[standing-rule NAME until 2027-01-08T12:00Z]
//	long jobs must be safe to restart
//
// or "[standing-rule NAME off]", which ends it. The line is part of the signed text, so the name and
// the end date are the person's own words, and the message's target (all, or @repo=x) is the rule's
// scope, signed as well. Nothing here is a field of the wire format. Only the person's word counts: the
// same line on any other message is a peer's note like any other, and replaces nothing.
//
// Of one name and scope only the rule signed last counts, by the time under the signature (no node can
// move that). Withdrawing it (`retract`, which any session on the sending machine may do) leaves that
// name and scope with no rule: nothing it replaced or ended comes back.

const rulePrefix = "[standing-rule "

// ruleTime is how a rule's end is written: short enough to read in the fingerprint dialog.
const ruleTime = "2006-01-02T15:04Z"

// DialogRunes is how many characters of the text being signed the fingerprint dialog shows
// (person.Reason). A rule is read by every new session, so all of what is signed must fit: a text that
// goes on past what the person saw is no rule.
const DialogRunes = 160

// ShownWhole reports whether the fingerprint dialog shows all of text, which it sets on one line.
func ShownWhole(text string) bool {
	return utf8.RuneCountInString(strings.Join(strings.Fields(text), " ")) <= DialogRunes
}

// Rule is one standing rule.
type Rule struct {
	Name  string
	Scope string    // the target: all, or a selector with a repo
	Until time.Time // zero on one that ends the rule
	Off   bool
	Text  string
	ID    string
	At    time.Time // when the person signed it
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
// fingerprint mark on it valid (the Person fields are set by the reading client alone). A passkey's
// mark does not count, because the page's dialog does not show the words that are signed.
func PersonRule(m Message) (Rule, bool) {
	if m.Person == "" || m.PersonBy != PersonFingerprint || m.Retracted != nil {
		return Rule{}, false
	}
	return ParseRule(m, m.PersonAt)
}

// ParseRule reads the text signed (m.Body, without its mark line) as a standing rule signed at at. It
// says nothing of who signed it: the caller has checked the mark.
func ParseRule(m Message, at time.Time) (Rule, bool) {
	if !RuleScope(m.To) || !ShownWhole(m.Body) {
		return Rule{}, false
	}
	head, text, _ := strings.Cut(m.Body, "\n")
	rest, ok := strings.CutPrefix(head, rulePrefix)
	rest, closed := strings.CutSuffix(rest, "]")
	name, end, _ := strings.Cut(rest, " ")
	if !ok || !closed || !ValidWantKey(name) {
		return Rule{}, false
	}
	r := Rule{Name: name, Scope: m.To, Text: strings.TrimSpace(text), ID: m.ID, At: at}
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

// replaces reports whether r counts in place of o, both of one name and scope: it was signed later.
// Of two signed within one second the one that ends the rule wins.
func (r Rule) replaces(o Rule) bool {
	switch {
	case !r.At.Equal(o.At):
		return r.At.After(o.At)
	case r.Off != o.Off:
		return r.Off
	}
	return r.ID > o.ID
}

// latest is, for each name and scope among the rules read finds in ms, the message of the one signed
// last, with that rule. Sorted by name, then scope.
func latest(ms []Message, read func(Message) (Rule, bool)) ([]Message, []Rule) {
	type found struct {
		m Message
		r Rule
	}
	by := map[[2]string]found{}
	for _, m := range ms {
		r, ok := read(m)
		if !ok {
			continue
		}
		k := [2]string{r.Name, r.Scope}
		if cur, ok := by[k]; !ok || r.replaces(cur.r) {
			by[k] = found{m, r}
		}
	}
	keys := slices.SortedFunc(maps.Keys(by), func(a, b [2]string) int { return slices.Compare(a[:], b[:]) })
	out, rules := make([]Message, len(keys)), make([]Rule, len(keys))
	for i, k := range keys {
		out[i], rules[i] = by[k].m, by[k].r
	}
	return out, rules
}

// NewestRules is what a node hands a reader of the rules in ms, where read finds those the person
// signed: the message of the latest of each name and scope. A name and scope whose latest was withdrawn
// (Retracted) is left out whole, so an older one never stands in for it, and no withdrawn text is served.
// One that ends its rule, or has expired, is handed over: the reader needs it to know the rule is over.
func NewestRules(ms []Message, read func(Message) (Rule, bool)) []Message {
	out, _ := latest(ms, read)
	return slices.DeleteFunc(out, func(m Message) bool { return m.Retracted != nil })
}

// StandingRules is what stands at now among ms: the latest of the person's rules of each name and
// scope, unless it ends the rule, or has run out. Sorted by name, then scope. A message may be in ms
// more than once.
func StandingRules(ms []Message, now time.Time) []Rule {
	held, rules := latest(ms, PersonRule)
	var out []Rule
	for i, r := range rules {
		if !r.Off && !held[i].Expired(now) && r.Until.After(now) {
			out = append(out, r)
		}
	}
	return out
}
