package transcript

import (
	"path"
	"regexp"
	"slices"
	"strings"
)

// What a shell command an agent typed has to do with the bus. Read as a shell reads it, roughly:
// quotes, `$(...)`, pipes and lists are followed, the text of a here-document is not a command.

const program = "aivoicebus"

type use struct {
	bus   bool // it ran the bus's program
	other bool // it ran something else too, so the request would have been made anyway
	waits bool // the bus's part was waiting for a message
}

// wrappers run the command that follows them; quiet does nothing worth a request of its own.
var (
	wrappers = []string{"env", "nice", "time", "timeout", "command", "exec", "nohup", "sudo", "do", "then", "else", "elif", "if", "while", "until", "!", "{"}
	quiet    = []string{"cd", "echo", "printf", "true", ":", "sleep", "date", "export", "set", "unset", "wait", "head", "tail", "grep", "egrep", "rg", "sed", "awk", "cut", "tr", "sort", "uniq", "wc", "jq", "tee", "cat", "fold", "column", "for", "done", "fi", "}", "[", "[[", "test", "exit", "read"}
	remote   = []string{"ssh", "bash", "sh", "zsh"}

	assignment = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*=`)
	hereDoc    = regexp.MustCompile(`<<-?\s*(['"]?)([A-Za-z_][A-Za-z0-9_]*)(['"]?)`)
)

func usesOf(command string) (u use) {
	if !strings.Contains(command, program) {
		return use{other: true}
	}
	for _, words := range segments(withoutHereDocs(command)) {
		u.add(words)
	}
	return u
}

func (u *use) add(words []string) {
	if len(words) > 1 && words[0] == "command" && strings.EqualFold(words[1], "-v") {
		return // asks where a program is, runs none
	}
	for len(words) > 0 {
		w := words[0]
		wrapped := slices.Contains(wrappers, w)
		if !wrapped && !assignment.MatchString(w) {
			break
		}
		words = words[1:]
		for wrapped && len(words) > 0 && (strings.HasPrefix(words[0], "-") || words[0] != "" && words[0][0] >= '0' && words[0][0] <= '9') {
			if words[0] == "-u" && len(words) > 1 { // env -u NAME
				words = words[1:]
			}
			words = words[1:] // the wrapper's own flags and numbers: timeout 60, nice -n 5
		}
	}
	if len(words) == 0 {
		return
	}
	switch name := path.Base(words[0]); {
	case name == program:
		u.bus = true
		verb := ""
		if len(words) > 1 {
			verb = words[1]
		}
		switch {
		case verb == "after", verb == "lease" && len(words) > 2 && words[2] == "run":
			u.other = true // it carries somebody's real command
		case verb == "wait", verb == "ask", slices.Contains(words, "--wait-reply"):
			u.waits = true
		}
	case slices.Contains(remote, name) && strings.Contains(strings.Join(words[1:], " "), program):
		for _, w := range words[1:] {
			if strings.Contains(w, program+" ") {
				for _, inner := range segments(w) {
					u.add(inner)
				}
				return
			}
		}
		if i := slices.IndexFunc(words, func(w string) bool { return path.Base(w) == program }); i > 0 {
			u.add(words[i:])
			return
		}
		u.other = true
	case !slices.Contains(quiet, name):
		u.other = true
	}
}

// withoutHereDocs is command with the body of every here-document left out.
func withoutHereDocs(command string) string {
	if !strings.Contains(command, "<<") {
		return command
	}
	var out []string
	end := ""
	for _, line := range strings.Split(command, "\n") {
		if end != "" {
			if strings.TrimSpace(line) == end {
				end = ""
			}
			continue
		}
		if m := hereDoc.FindStringSubmatch(line); m != nil {
			end = m[2]
		}
		out = append(out, line)
	}
	return strings.Join(out, "\n")
}

// segments is the simple commands of s, each as its words with the quotes taken off. A command
// inside `$(...)` or backticks is one of them, also when that stands in double quotes.
func segments(s string) (out [][]string) {
	var words []string
	var word strings.Builder
	inWord := false
	endWord := func() {
		if inWord {
			words = append(words, word.String())
			word.Reset()
			inWord = false
		}
	}
	endSegment := func() {
		endWord()
		if len(words) > 0 {
			out = append(out, words)
			words = nil
		}
	}
	// What an open `$(` or backtick stands in the middle of, to go on with when it closes.
	type outer struct {
		words  []string
		word   string
		inWord bool
		double bool
	}
	var stack []outer
	double, tick := false, false
	open := func() {
		stack = append(stack, outer{words, word.String(), inWord, double})
		words, inWord, double = nil, false, false
		word.Reset()
	}
	shut := func() {
		endSegment()
		o := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		words, inWord, double = o.words, o.inWord, o.double
		word.WriteString(o.word)
	}
	r := []rune(s)
	for i := 0; i < len(r); i++ {
		c := r[i]
		switch {
		case c == '\\' && i+1 < len(r):
			i++
			if r[i] != '\n' {
				word.WriteRune(r[i])
				inWord = true
			}
		case c == '$' && i+1 < len(r) && r[i+1] == '(':
			i++
			open()
		case c == '`':
			if tick = !tick; tick {
				open()
			} else if len(stack) > 0 {
				shut()
			}
		case c == '"':
			double = !double
			inWord = true
		case double:
			word.WriteRune(c)
		case c == '\'':
			inWord = true
			for i++; i < len(r) && r[i] != '\''; i++ {
				word.WriteRune(r[i])
			}
		case c == ')' && len(stack) > 0:
			shut()
		case c == '&' && i > 0 && r[i-1] == '>', c == '&' && i+1 < len(r) && r[i+1] == '>': // 2>&1, &>file
			word.WriteRune(c)
		case strings.ContainsRune(";|&()\n", c):
			endSegment()
		case c == '#' && !inWord: // a comment
			for i+1 < len(r) && r[i+1] != '\n' {
				i++
			}
		case c == ' ' || c == '\t':
			endWord()
		default:
			word.WriteRune(c)
			inWord = true
		}
	}
	for len(stack) > 0 { // left open: a command cut short
		shut()
	}
	endSegment()
	return out
}
