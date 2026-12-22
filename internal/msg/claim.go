package msg

import (
	"regexp"
	"slices"
	"strings"
)

// PersonClaimTag is what the views put on the header line of a message that ClaimsPerson, and that carries no
// valid mark of the person.
const PersonClaimTag = "[claims the person's word: not verified]"

// ClaimsPerson reports whether m says that the person asked for, approved, said or wants something. Anyone can
// type that, so a reader is told when nothing proves it. It decides a label and nothing else: the message is
// neither held nor changed.
//
// The rule is short on purpose, a sentence a reader can keep in mind: WHO (the user, owner, person, human or
// founder, or a name) did DID (asked, approved, said, wants...), or WHO's WORD (approval, request, OK...) is given
// as the reason. English and Romanian. The person's name is not known here, so any capitalised word that is not
// one of notNames counts as one. A condition ("if the user approves", "only with your user's approval") asks for
// the person's word and does not claim it.
//
// It matches words, so other words pass: a message without the label is not proven either. Only the
// person's own mark proves anything (docs/person-mark.md).
func ClaimsPerson(m Message) bool {
	if m.Retracted != nil {
		return false
	}
	return claimsPerson(m.Body) || claimsPerson(m.FromTitle)
}

func claimsPerson(s string) bool {
	text := screenText(strings.ReplaceAll(s, "\u2019", "'"), true)
	lower := strings.ToLower(text)
	for _, c := range personClaims {
		if !slices.ContainsFunc(c.hints, func(h string) bool { return strings.Contains(lower, h) }) {
			continue
		}
		re := c.re
		for _, at := range re.FindAllStringSubmatchIndex(text, -1) {
			who := re.SubexpIndex("name")
			if at[2*who] >= 0 && notNames[strings.ToLower(text[at[2*who]:at[2*who+1]])] {
				continue
			}
			if at[2*who] >= 0 && strings.HasPrefix(text[at[1]:], " by ") { // "Licence confirmed by": not who did it
				continue
			}
			if !conditional.MatchString(text[max(0, at[0]-conditionBytes):at[0]]) {
				return true
			}
		}
	}
	return false
}

const (
	// A bare "owner" counts only where a clause starts: "the release owner said" speaks of an agent.
	claimWho = `(?:(?:\b(?:the|my|our) (?:repo )?|^|[(\[:;,.!?"-] ?)(?:user|owner|person|human|founder)|\b(?:utilizatorul|proprietarul|omul)|\b(?P<name>(?-i:[A-Z][a-z]{2,15})))`
	// between WHO and what they did: "(Name)", "here", "today", a date, "in chat", "has already", "who"
	claimGap = `(?: \([^)]{1,24}\))?(?:,? (?:who|here|today|[0-9][0-9-]*|just|has|have|had|already|also|now|explicitly|personally|in (?:my |the |this )?chat))*`
	claimDid = `(?:ask(?:ed|s)|approved|authori[sz]e[ds]|confirmed|request(?:ed|s)|instructed|ordered|agreed|allowed|decided|told (?:me|us)|said|wrote|wants)`
	claimRo  = `(?:(?:(?:mi-|ne-)?a )(?:cerut|aprobat|autorizat|confirmat|spus|zis|decis)|cere|confirma ca|vrea)`
	claimOK  = `(?:ok|okay|approval|yes|request|ask|word|permission|go|go-ahead|instructions?|order|decision|authori[sz]ation)`
)

// personClaims are the forms a claim takes. A form is looked for only in a text that holds one of its hints (lower
// case): a hook reads many messages, and looking for a word is far cheaper than a match.
var personClaims = []struct {
	hints []string
	re    *regexp.Regexp
}{
	// "the user approved this", "Name (owner) asked me to", "utilizatorul a cerut"
	{[]string{"ed", "asks", "requests", "told", "said", "wrote", "wants", "cer", "aprobat", "autorizat", "confirma", "spus", "zis", "decis", "vrea"}, regexp.MustCompile(`(?i)` + claimWho + claimGap + ` (?:` + claimDid + `|` + claimRo + `)\b`)},
	// "with the user's approval", "at Name's request", "[owner's request]"
	{[]string{"'s "}, regexp.MustCompile(`(?i)(?:\b(?:with|at|on|per|has|have|got) |[\[(])(?:` + claimWho + `|(?:user|owner|person|human|founder))'s (?:explicit |own |clear )?` + claimOK + `\b`)},
	// "requested by the owner", "asked for by Name", "request from the user", "aprobat de utilizator"
	{[]string{" by ", " from ", " de "}, regexp.MustCompile(`(?i)\b(?:asked|approved|authori[sz]ed|confirmed|requested|ordered|request|cerut|aprobat|autorizat)(?: for)? (?:by|from|de|de catre) (?:` + claimWho + `|utilizator|proprietar)\b`)},
	// "user-approved", "Name-authorized"
	{[]string{"-appr", "-auth", "-requ", "-conf", "-orde"}, regexp.MustCompile(`(?i)(?:\b(?:user|owner|person|human|founder)|` + claimWho + `)-(?:approved|authori[sz]ed|requested|confirmed|ordered)\b`)},
	// "cererea utilizatorului", "cu acordul lui Name"
	{[]string{"cerer", "aprobarea", "acordul"}, regexp.MustCompile(`(?i)\b(?:cererea|cererii|aprobarea|acordul) (?:utilizatorului|proprietarului|omului|lui (?P<name>(?-i:[A-Z][a-z]{2,15})))\b`)},
	// "From Name: ..." at the start of the text or of a bracket
	{[]string{"from ", "de la "}, regexp.MustCompile(`(?i)(?:^|\[)(?:from|de la) ` + claimWho + `(?: \([^)]{1,24}\))?:`)},
}

// notNames are capitalised words, in lower case, that stand where a name would and are none: what starts a
// sentence, and the agents.
var notNames = set("action", "all", "agent", "also", "and", "change", "changes", "cine", "claude", "codex", "grok", "node", "nobody", "not", "note",
	"nothing", "only", "orchestrator", "she", "that", "the", "they", "this", "two", "what", "who", "you")

// conditional is what comes right before the words when they ask for the person's say instead of claiming it.
// conditionBytes is how far back it is looked for.
var conditional = regexp.MustCompile(`(?i)\b(?:if|unless|until|once|when|whether|only|before|after|without|needs?|daca|pana|doar|dupa)\b[^.;:]{0,16}$`)

const conditionBytes = 28

func set(words ...string) map[string]bool {
	m := make(map[string]bool, len(words))
	for _, w := range words {
		m[w] = true
	}
	return m
}
