package cli

import (
	"flag"
	"fmt"
	"slices"
	"strings"
)

// What a mistyped command or flag is told: the closest thing there is, worked out from the command
// table (helpTopics, completionSubs) and the flags a command defines. Nothing here lists mistakes
// somebody once made, so it stays right as commands and flags change.

// editDistance is the number of edits from a to b: a letter added, dropped or changed, or two
// neighbours swapped.
func editDistance(a, b string) int {
	x, y := []rune(a), []rune(b)
	prev2 := make([]int, len(y)+1)
	prev := make([]int, len(y)+1)
	cur := make([]int, len(y)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(x); i++ {
		cur[0] = i
		for j := 1; j <= len(y); j++ {
			cost := 1
			if x[i-1] == y[j-1] {
				cost = 0
			}
			cur[j] = min(prev[j]+1, cur[j-1]+1, prev[j-1]+cost)
			if i > 1 && j > 1 && x[i-1] == y[j-2] && x[i-2] == y[j-1] {
				cur[j] = min(cur[j], prev2[j-2]+1)
			}
		}
		prev2, prev, cur = prev, cur, prev2
	}
	return prev[len(y)]
}

// closest is the candidates nearest to word: a few typos away (one for a short word), or one word
// the start of the other ("leases", "priority"). None when nothing is near.
func closest(word string, candidates []string) []string {
	allowed := 1
	if len(word) > 4 {
		allowed = 2
	}
	best, out := allowed+1, []string(nil)
	for _, c := range candidates {
		d := editDistance(word, c)
		if min(len(word), len(c)) >= 3 && (strings.HasPrefix(word, c) || strings.HasPrefix(c, word)) {
			d = min(d, allowed)
		}
		if d >= len(c) || d > allowed || d > best { // every letter different is no likeness
			continue
		}
		if d < best {
			best, out = d, nil
		}
		out = append(out, c)
	}
	slices.Sort(out)
	return out
}

// suggestCommand is the command lines word, which is no command, may have meant: a command spelled
// with dashes, a subcommand typed without its command (take: lease take), or a near spelling.
func suggestCommand(word string) []string {
	word = strings.ToLower(word)
	if t := strings.TrimLeft(word, "-"); t != word {
		if _, ok := commands[t]; ok && listed(t) {
			return []string{t}
		}
		return nil
	}
	var out, names []string
	for _, t := range helpTopics {
		if !strings.HasPrefix(t.name, "__") {
			names = append(names, t.name)
		}
		if t.name != "usage" && slices.Contains(completionSubs[t.name], word) { // usage's "subcommands" are topics
			out = append(out, t.name+" "+word)
		}
	}
	if len(out) == 0 {
		out = closest(word, names)
	}
	return out[:min(len(out), 3)]
}

// unknownCommand is the message for a command there is none of.
func unknownCommand(word string) error {
	got := suggestCommand(word)
	if len(got) == 0 {
		return fmt.Errorf("unknown command %q: `aivoicebus help` lists the commands", word)
	}
	for i, g := range got {
		got[i] = "`aivoicebus " + g + "`"
	}
	return fmt.Errorf("unknown command %q: did you mean %s? (`aivoicebus help` lists the commands)", word, strings.Join(got, " or "))
}

// flagForms is the shape of the commands whose words -h does not show, said with a wrong flag.
var flagForms = map[string]string{
	"lease take":    "lease take KEY [--ttl 30m] [--note TEXT]",
	"lease wait":    "lease wait KEY [--for 4h] [--ttl 30m] [--note TEXT]",
	"lease release": "lease release KEY",
	"lease list":    "lease list [--json] [GLOB...]",
	"lease run":     "lease run KEY [--wait] [--ttl 30m] [--note TEXT] -- CMD [ARGS...]",
}

// flagHint is what goes with the flag package's "flag provided but not defined": the flag meant, or
// every flag the command has, on one line. It is "" for any other parse error.
func flagHint(fs *flag.FlagSet, err error) string {
	name, ok := strings.CutPrefix(err.Error(), "flag provided but not defined: -")
	if !ok {
		return ""
	}
	var all []string
	fs.VisitAll(func(f *flag.Flag) { all = append(all, f.Name) })
	var said []string
	if got := closest(name, all); len(got) > 0 {
		said = append(said, "did you mean --"+strings.Join(got, " or --")+"?")
	} else if len(all) > 0 {
		said = append(said, fs.Name()+" takes: --"+strings.Join(all, " --"))
	} else {
		said = append(said, fs.Name()+" takes no flags")
	}
	if form := flagForms[fs.Name()]; form != "" {
		said = append(said, "usage: "+form)
	}
	said = append(said, "(`aivoicebus "+fs.Name()+" -h` says what each flag does)")
	return strings.Join(said, "  ")
}
