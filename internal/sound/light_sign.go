package sound

// A light has no pitch, so what a voice is to the taps (which machine spoke) is, for the keyboard light, a letter in
// Morse code: after the pattern of the event, a short pause and then the machine's letter, flashed in dots and
// dashes. The pattern says what happened (an approval, a stuck agent), the letter says who from, and a person who
// knows Morse reads it from across a desk; one who does not still tells a quick double flash (i) from a long pair
// (m) after a day of them.
//
// The letter is the first letter of the machine's name (`mac14-m1pro-mbp` is m, `imac-m1-imac` is i), so it is the
// same on every Mac with nothing saved, and the person can give a machine another (`light signature set`) when two
// share one. Only the machine's name is ever used: never the text of a message or a session's name, and what is
// flashed is built from fixed numbers, so a name can say nothing but which letter. The helper's limits (16 items,
// 3 s) are respected by speeding the dots up a little, never by cutting a letter short: a letter that does not fit
// is left out whole, and the event's own pattern is flashed alone.

import (
	"sort"
	"strconv"
	"strings"
)

// morseCode is the International Morse code of the letters (digits take five elements and would not fit a flash).
var morseCode = map[byte]string{
	'a': ".-", 'b': "-...", 'c': "-.-.", 'd': "-..", 'e': ".", 'f': "..-.", 'g': "--.", 'h': "....", 'i': "..",
	'j': ".---", 'k': "-.-", 'l': ".-..", 'm': "--", 'n': "-.", 'o': "---", 'p': ".--.", 'q': "--.-", 'r': ".-.",
	's': "...", 't': "-", 'u': "..-", 'v': "...-", 'w': ".--", 'x': "-..-", 'y': "-.--", 'z': "--..",
}

// The helper's limits (helper/kblight.m: MAX_ITEMS, MAX_TOTAL_MS), which a signed pattern must stay inside.
const (
	helperMaxItems = 16
	helperMaxMS    = 3000
)

// signUnits are the lengths of a dot, in milliseconds, tried from the clearest down to the fastest that is still
// seen: a dash is three, the gap inside a letter one, the pause before the letter three (Morse's own proportions).
var signUnits = []int{100, 90, 80, 70}

// Morse is the code of a letter in dots and dashes ("" for anything that is not a letter a to z).
func Morse(letter string) string {
	if len(letter) != 1 {
		return ""
	}
	c := letter[0]
	if c >= 'A' && c <= 'Z' {
		c += 'a' - 'A'
	}
	return morseCode[c]
}

// Signs reports whether a flash from another machine ends with that machine's letter (on unless the person turned
// it off).
func (s LightSettings) Signs() bool { return !s.NoSign }

// Letter is the letter that stands for machine: the one the person gave it, else the first letter of its name, ""
// for a name with none.
func (s LightSettings) Letter(machine string) string {
	machine = MachineName(machine)
	if l := strings.ToLower(s.Letters[machine]); Morse(l) != "" {
		return l
	}
	for i := 0; i < len(machine); i++ {
		if c := machine[i]; c >= 'a' && c <= 'z' {
			return string(c)
		}
	}
	return ""
}

// SharedLetters groups the machines among names that have one letter under s, each group sorted, the groups by
// letter: where two machines flash alike. A name twice is one machine.
func SharedLetters(s LightSettings, names []string) [][]string {
	by := map[string][]string{}
	seen := map[string]bool{}
	for _, n := range names {
		n = MachineName(n)
		if n == "" || seen[n] {
			continue
		}
		seen[n] = true
		if l := s.Letter(n); l != "" {
			by[l] = append(by[l], n)
		}
	}
	var out [][]string
	for l := byte('a'); l <= 'z'; l++ {
		if g := by[string(l)]; len(g) > 1 {
			sort.Strings(g)
			out = append(out, g)
		}
	}
	return out
}

// signItems are the helper's items for a letter's code at dot length u: the pause before it (when lead is set)
// and then each element, lit for a dot or a dash, dark for one dot between them. The last item is lit; the helper
// puts the keyboard back when the pattern ends.
func signItems(code string, u int, lead bool) []string {
	var items []string
	if lead {
		items = append(items, "0,"+strconv.Itoa(3*u))
	}
	for i, c := range code {
		if i > 0 {
			items = append(items, "0,"+strconv.Itoa(u))
		}
		hold := u
		if c == '-' {
			hold = 3 * u
		}
		items = append(items, "1,"+strconv.Itoa(hold))
	}
	return items
}

// argsMS is how long the helper takes for items (every hold and ramp), false for an item it would not accept.
func argsMS(args []string) (int, bool) {
	total := 0
	for _, a := range args {
		f := strings.Split(a, ",")
		if len(f) < 2 || len(f) > 3 {
			return 0, false
		}
		for _, v := range f[1:] {
			n, err := strconv.Atoi(v)
			if err != nil || n < 0 {
				return 0, false
			}
			total += n
		}
	}
	return total, true
}

// Sign is p followed by the code of letter, at the clearest speed that fits the helper's limits, and whether it
// did: false (and p unchanged) for a letter that has no code or one that does not fit even at the fastest.
func (p LightPattern) Sign(letter string) (LightPattern, bool) {
	code := Morse(letter)
	if code == "" {
		return p, false
	}
	base, ok := argsMS(p.Args)
	if !ok {
		return p, false
	}
	for _, u := range signUnits {
		items := signItems(code, u, true)
		extra, _ := argsMS(items)
		if len(p.Args)+len(items) <= helperMaxItems && base+extra <= helperMaxMS {
			args := append(append([]string(nil), p.Args...), items...)
			return LightPattern{Name: p.Name, Desc: p.Desc, Args: args}, true
		}
	}
	return p, false
}

// SignOnly is the flash of a letter alone, at the clearest speed: what `light signature test` shows.
func SignOnly(letter string) (LightPattern, bool) {
	code := Morse(letter)
	if code == "" {
		return LightPattern{}, false
	}
	return LightPattern{Name: "signature", Desc: "the letter " + strings.ToLower(letter) + " in Morse (" + code + ")", Args: signItems(code, signUnits[0], false)}, true
}

// signedFor is p as it flashes for a message from machine under s: with the machine's letter after it when
// signatures are on, p itself for a message that is no machine's or a letter that cannot be added.
func signedFor(s LightSettings, p LightPattern, machine string) LightPattern {
	if machine = MachineName(machine); machine == "" || !s.Signs() {
		return p
	}
	if q, ok := p.Sign(s.Letter(machine)); ok {
		return q
	}
	return p
}
