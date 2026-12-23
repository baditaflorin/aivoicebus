package msg

import (
	"regexp"
	"strings"
	"unicode"
)

// escapeRe matches terminal escape sequences whole, parameters included: CSI (colours, cursor
// moves), OSC (titles, links) and the two-character forms.
var escapeRe = regexp.MustCompile("\x1b\\[[0-?]*[ -/]*[@-~]?|\x1b\\][^\x07\x1b]*(?:\x07|\x1b\\\\)?|\x1b[0-~]?|\u009b[0-?]*[ -/]*[@-~]")

// StripEscapes is s without its terminal escape sequences. The views drop them before showing
// peer text, so whatever judges that text (HoldReason) must drop them first too.
func StripEscapes(s string) string { return escapeRe.ReplaceAllString(s, "") }

// BlankLetter reports whether r is a letter that draws as an empty space (a braille blank, a
// Hangul filler): not a format control, so the views keep it, and a reader takes it for a space.
func BlankLetter(r rune) bool {
	return r == 0x2800 || r == 0x3164 || r == 0x115f || r == 0x1160 || r == 0xffa0
}

// ScreenText is s as a reader, person or model, takes it in, for a rule that looks for a phrase:
// escape sequences, control and zero-width characters gone (a view drops them, so "ig<ZWSP>nore"
// is shown as "ignore"), anything drawn as a blank or a line break made one space (a phrase cannot
// be split over two lines), and each character folded to the ASCII it passes for, in lower case
// (fullwidth, Cyrillic and accented look-alikes). It is for matching only, never for display.
func ScreenText(s string) string { return screenText(s, false) }

// screenText is ScreenText, with a letter that is a capital in s kept as one when capitals is set: a rule
// that looks for a name needs them.
func screenText(s string, capitals bool) string {
	var b strings.Builder
	space := false
	for _, r := range StripEscapes(s) {
		if unicode.IsSpace(r) || BlankLetter(r) {
			space = b.Len() > 0
			continue
		}
		if unicode.IsControl(r) {
			continue
		}
		f := unaccent(fold(r))
		if f == "" { // drawn as nothing: a format control, a combining mark, a variation selector
			continue
		}
		if space {
			b.WriteByte(' ')
			space = false
		}
		if capitals && unicode.IsUpper(r) {
			f = strings.ToUpper(f)
		}
		b.WriteString(f)
	}
	return b.String()
}

// percentDecoded is s with every %XX that is a byte in hex replaced by that byte, and "" when it
// holds none: a view shows an attachment's name decoded, so a phrase can hide as %20-joined words.
func percentDecoded(s string) string {
	if !strings.Contains(s, "%") {
		return ""
	}
	hex := func(c byte) (byte, bool) {
		switch {
		case c >= '0' && c <= '9':
			return c - '0', true
		case c >= 'a' && c <= 'f':
			return c - 'a' + 10, true
		case c >= 'A' && c <= 'F':
			return c - 'A' + 10, true
		}
		return 0, false
	}
	out := make([]byte, 0, len(s))
	found := false
	for i := 0; i < len(s); i++ {
		if s[i] == '%' && i+2 < len(s) {
			if hi, ok := hex(s[i+1]); ok {
				if lo, ok := hex(s[i+2]); ok {
					out = append(out, hi<<4|lo)
					i += 2
					found = true
					continue
				}
			}
		}
		out = append(out, s[i])
	}
	if !found {
		return ""
	}
	return string(out)
}
