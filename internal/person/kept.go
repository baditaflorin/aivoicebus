package person

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// notFromAPage finds what an answer from a web page must never authorise: deletions, spending, what cannot be undone,
// wider access. Merges, deploys and loads of data may be approved from the page. It matches words, so it is a net and not a proof: it errs towards asking in the app, and an agent
// that words such a question otherwise gets past it.
var notFromAPage = regexp.MustCompile(`(?i)(?:^|[^\p{L}])(?:` + strings.Join([]string{
	`delet`, `remov`, `eras`, `wip(?:e|ing)`, `destroy`, `drop`, `purg`, `truncat`, `overwrit`, `discard`, `prun`, `uninstall`, `rm[^\p{L}]`, `force`, `hard reset`, `reset --hard`,
	`pay`, `paid`, `buy`, `purchas`, `spend`, `cost`, `pric`, `invoice`, `billing`, `subscri`, `money`, `refund`, `budget`,
	`irrevers`, `permanent`, `cannot be undone`, `can't be undone`, `publish`, `release`,
	`access`, `permission`, `grant`, `authori[sz]`, `privileg`, `sudo`, `admin`, `credential`, `password`, `passkey`, `secret`, `token`, `firewall`, `make public`, `expos`, `disabl`, `bypass`,
	`șterg`, `şterg`, `sterg`, `elimin`, `plăt`, `plat[ae]`, `cumpăr`, `cumpar`, `cheltui`, `ireversibil`, `acces`, `permisiun`, `parol`,
}, "|") + `)|[$€£]\s?\d|\d\s?[$€£]`)

var (
	aboutProduction = regexp.MustCompile(`(?i)(?:^|[^\p{L}])production`)
	mergeOrDeploy   = regexp.MustCompile(`(?i)(?:^|[^\p{L}])(?:merg(?:e|ing)|deploy)`)
	loadsData       = regexp.MustCompile(`(?i)(?:^|[^\p{L}])(?:load(?:s|ed|ing)?|import(?:s|ed|ing|ă|a|ăm|am|ați|ul|ului|are|area)?|[îi]nc[ăa]rc\p{L}*)(?:$|[^\p{L}])`)
	replacesData    = regexp.MustCompile(`(?i)(?:^|[^\p{L}])(?:replac|instead of|[îi]nlocui|suprascri)`)
	// loadOnServers is the other load: how busy a server is, and what is named after it.
	loadOnServers = regexp.MustCompile(`(?i)load[\s-]*(?:balanc|test|averag|shed|limit|spike|on[^\p{L}]|is[^\p{L}])\p{L}*|(?:production|server|database|cpu|system|memory|disk|high|heavy|peak)\s+load(?:$|[^\p{L}])`)
)

// rowKey is a key of a database table that shares its name with keys that are secrets. tree is what has a root directory.
const (
	rowKey = `(?:primary|partition|unique|index)[\s_-]keys?`
	tree   = `(?:repo(?:sitory)?|project|package|workspace)`
)

// harmless are words of design and engineering that hold one of those stems and decide nothing. They are taken out
// before the text is judged, so keep them narrow: a word that also names who may do what is taken out only where the
// words beside it make it design or maps. "accessible" stays kept (a bucket can be publicly accessible), "Accessibility"
// alone too (it is a system permission), and so are an administrative level, area or unit (a user's rank and reach), "drop
// in" and "drop zone" written apart, and a configuration "drop-in" (it can change who may log in). Test every entry both
// ways: the phrase alone passes, and the same words about a secret, money or a rank stay.
var harmless = regexp.MustCompile(`(?i)(^|[^\p{L}])(?:` + strings.Join([]string{
	`payloads?`, `dropdowns?`, `drop-(?:down|off|shadow)s?`, `drop-in[\s-]replacements?`, `drag[\s-]and[\s-]drop`,
	`accessibility[\s-](?:audits?|scores?|checkers?|tests?|testing|lint(?:er|ing)?|tree|labels?|contrast|violations?)`, `secretar(?:y|ies|ial|iats?|iatul|iatului|a|ul|ului)?`, `tokeni[sz]ers?`, `(?:design|colou?r|spacing|typography)[\s-]tokens?`,
	`(?:bundle|size|word|error|web-vitals|latency)[\s-]budgets?(?:-baseline)?`,
	`administrative[\s-](?:divisions?|boundar(?:y|ies))`,
	`administrative[\s-]level[\s-]\d+[\s-](?:divisions?|boundar(?:y|ies)|units?|regions?|areas?|layers?|polygons?|geometr(?:y|ies)|shapefiles?|geojson)`,
	`administrative[\s-](?:units?|regions?|areas?|levels?)[\s-](?:layers?|polygons?|geometr(?:y|ies)|shapefiles?|geojson)`,
	// and of those that keep a key, a root, a hook or a permit from being one that lets somebody in. A storage account
	// has a primary key too, and a disk partition has one: these words are ordinary only where those beside them say
	// database, code or screen.
	`(?:foreign|composite|sort|idempotency|shortcut|arrow|column|dictionary)[\s_-]keys?`,
	`primary(?:[\s-](?:and|or)[\s-]|/)foreign[\s_-]keys?`,
	`(?:composite|compound|surrogate|natural|uuid|ulid|serial|bigint|integer)[\s-]` + rowKey,
	`(?:uuid|ulid|serial|bigint|integer)[\s-]as[\s-](?:the|a)[\s-]` + rowKey,
	`(?:table|column|schema)(?:'s|’s)[\s-]` + rowKey,
	rowKey + `[\s-](?:columns?|constraints?|violations?|collisions?)`,
	rowKey + `[\s-](?:to|on)[\s-](?:the|a|an|this|that|each)[\s-](?:\p{L}+[\s_])?tables?`,
	`(?:by|in)[\s-](?:the[\s-])?cache[\s_-]keys?`, `cache[\s_-]keys?[\s-](?:format|prefix|schema|collisions?)`,
	`(?:missing|unused|duplicate)[\s-]translation[\s_-]keys?`, `i18n[\s-](?:translation[\s-])?keys?`,
	`(?:the|main|some|few|two|three|our|my)[\s-]key[\s-](?:findings?|takeaways?|metrics?|differences?)`,
	`(?:a|an|the|use|as|in)[\s-]key[\s_/-]value[\s-](?:stores?|pairs?|databases?|cache)`,
	`root[\s-]causes?`, `(?:in|at|from|under|to|into)[\s-]the[\s-]` + tree + `[\s-]root`, tree + `[\s-]root[\s-](?:directory|folder|dir)`,
	`guard[\s-]clauses?`, `react[\s-]hooks?`,
	`(?:building|residence|parking|planning)[\s-]permits?[\s-](?:dataset|register|registry|records|applications)`,
}, "|") + `)($|[^\p{L}\p{N}_-])`)

// KeptBy is the word that keeps text, one question with its choices, from being decided by an answer from a page, "" when
// the page may decide it. What OnlyHere finds is such a thing too. Production alone is such a thing; merging, deploying or loading data to production is not,
// unless the load replaces what is there.
func KeptBy(text string) string {
	asWritten := text
	text = harmless.ReplaceAllString(text, "${1} ${2}")
	for _, list := range []*regexp.Regexp{notFromAPage, onlyHere} {
		if w := wordAt(list, text); w != "" {
			return w
		}
	}
	// A load that replaces is looked for in the words as written: what is taken out above, or as the load on a server,
	// must not hide it ("the load is next, it replaces the rows", "a drop-in replacement").
	if loadsData.MatchString(asWritten) {
		if w := wordAt(replacesData, asWritten); w != "" {
			return w
		}
	}
	if loadsData.MatchString(loadOnServers.ReplaceAllString(text, " ")) {
		return ""
	}
	if mergeOrDeploy.MatchString(text) {
		return ""
	}
	return wordAt(aboutProduction, text)
}

// wordAt is the whole word at re's first match in text: the lists hold stems, and a person reads words.
func wordAt(re *regexp.Regexp, text string) string {
	at := re.FindStringIndex(text)
	if at == nil {
		return ""
	}
	start, end := at[0], at[1]
	if r, n := utf8.DecodeRuneInString(text[start:]); !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '$' && r != '€' && r != '£' {
		start += n // the character the pattern wants before a word
	}
	inWord := func(r rune) bool {
		return unicode.IsLetter(r) || unicode.IsDigit(r) || r == '$' || r == '€' || r == '£'
	}
	if r, _ := utf8.DecodeLastRuneInString(text[start:end]); inWord(r) { // else the pattern looked past the word's end
		for end < len(text) {
			r, n := utf8.DecodeRuneInString(text[end:])
			if !unicode.IsLetter(r) {
				break
			}
			end += n
		}
	}
	return strings.ToLower(strings.TrimRightFunc(text[start:end], func(r rune) bool { return !inWord(r) }))
}
