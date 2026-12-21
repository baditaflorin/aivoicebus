package cli

import (
	"fmt"
	"strings"
	"time"
	"unicode"

	"github.com/baditaflorin/aivoicebus/internal/outbox"
	"github.com/baditaflorin/aivoicebus/internal/sound"
)

// maxLetters bounds the letters a person gives machines, so the settings file stays small.
const maxLetters = 64

// lightSignatureLine is the one line that says whether a flash from another machine ends with that machine's letter.
func lightSignatureLine(st sound.LightSettings) string {
	if !st.Signs() {
		return "signature: off, a flash is the event's pattern alone (`aivoicebus light signature on` adds the sender's letter in Morse)"
	}
	return "signature: on, a flash from another machine ends with that machine's letter in Morse (this one is " + letterShown(st, thisMachine()) + "; `aivoicebus light signature` lists them)"
}

// letterShown is "f (..-.)" for the machine, or "none" for a name with no letter.
func letterShown(st sound.LightSettings, machine string) string {
	l := st.Letter(machine)
	if l == "" {
		return "none"
	}
	return l + " (" + sound.Morse(l) + ")"
}

// lightSignature switches the signature on or off, flashes the letters, gives a machine another letter, or lists
// which machine has which. A letter comes from the machine's name, so every Mac gives the same machine the same one
// and what is saved is only the switch and the letters the person chose.
func lightSignature(rest []string, asJSON bool, s Streams) error {
	word := ""
	if len(rest) > 0 {
		word, rest = strings.ToLower(rest[0]), rest[1:]
	}
	if asJSON && word != "" && word != "list" {
		return outbox.Usagef("light signature: --json is for the list")
	}
	switch word {
	case "on", "off":
		if len(rest) != 0 {
			return outbox.Usagef("%s", lightUsage)
		}
		if err := sound.LightUpdate(func(st *sound.LightSettings) error { st.NoSign = word == "off"; return nil }); err != nil {
			return err
		}
		fmt.Fprintln(s.Out, lightSignatureLine(sound.LightLoad()))
		return nil
	case "set":
		return lightSignatureSet(rest, s)
	case "reset":
		if len(rest) != 1 {
			return outbox.Usagef("%s", lightUsage)
		}
		m := sound.MachineName(rest[0])
		if err := sound.LightUpdate(func(st *sound.LightSettings) error { delete(st.Letters, m); return nil }); err != nil {
			return err
		}
		fmt.Fprintf(s.Out, "%s: %s\n", m, letterShown(sound.LightLoad(), m))
		return nil
	case "test":
		return lightSignatureTest(rest, s)
	case "", "list":
		return lightSignatureList(rest, asJSON, s)
	}
	return outbox.Usagef("light signature: %q is not a command here\n%s", word, lightUsage)
}

func lightSignatureSet(rest []string, s Streams) error {
	if len(rest) != 2 {
		return outbox.Usagef("%s", lightUsage)
	}
	m, letter := sound.MachineName(rest[0]), strings.ToLower(rest[1])
	if m == "" || len(m) > 64 || strings.ContainsFunc(m, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) {
		return outbox.Usagef("light signature set: %q is not a machine name (see `aivoicebus who`)", rest[0])
	}
	if sound.Morse(letter) == "" {
		return outbox.Usagef("light signature set: %q is not a letter from a to z (a digit takes five flashes and does not fit)", rest[1])
	}
	err := sound.LightUpdate(func(st *sound.LightSettings) error {
		if _, had := st.Letters[m]; !had && len(st.Letters) >= maxLetters {
			return fmt.Errorf("%d machines have a letter of their own already: `light signature reset MACHINE` frees one", maxLetters)
		}
		if st.Letters == nil {
			st.Letters = map[string]string{}
		}
		st.Letters[m] = letter
		return nil
	})
	if err != nil {
		return outbox.Usagef("light signature set: %v", err)
	}
	fmt.Fprintf(s.Out, "%s: %s\n", m, letterShown(sound.LightLoad(), m))
	return nil
}

func lightSignatureList(asked []string, asJSON bool, s Streams) error {
	st := sound.LightLoad()
	machines := voiceMachines(asked)
	shared := sound.SharedLetters(st, machines)
	chosen := func(m string) bool { _, ok := st.Letters[m]; return ok && sound.Morse(st.Letters[m]) != "" }
	if asJSON {
		type entry struct {
			Machine string `json:"machine"`
			Letter  string `json:"letter,omitempty"`
			Morse   string `json:"morse,omitempty"`
			Chosen  bool   `json:"chosen,omitempty"` // the person gave it this letter
			This    bool   `json:"this,omitempty"`
		}
		v := struct {
			Signature bool       `json:"signature"`
			Machines  []entry    `json:"machines"`
			Shared    [][]string `json:"shared,omitempty"` // machines that flash alike
		}{Signature: st.Signs(), Shared: shared}
		for _, m := range machines {
			l := st.Letter(m)
			v.Machines = append(v.Machines, entry{Machine: m, Letter: l, Morse: sound.Morse(l), Chosen: chosen(m), This: m == thisMachine()})
		}
		return writeJSON(s.Out, v)
	}
	fmt.Fprintln(s.Out, lightSignatureLine(st))
	width := 0
	for _, m := range machines {
		width = max(width, len(m))
	}
	for _, m := range machines {
		line := fmt.Sprintf("  %-*s  %s", width, m, letterShown(st, m))
		switch {
		case m == thisMachine() && chosen(m):
			line += "   (this machine, chosen)"
		case m == thisMachine():
			line += "   (this machine)"
		case chosen(m):
			line += "   (chosen)"
		}
		fmt.Fprintln(s.Out, line)
	}
	for _, g := range shared {
		fmt.Fprintf(s.Out, "!! %s flash the same letter (`aivoicebus light signature set MACHINE LETTER` gives one another)\n", strings.Join(g, ", "))
	}
	fmt.Fprintln(s.Out, "see them with `aivoicebus light signature test`, and one event from one machine with `aivoicebus light test EVENT MACHINE`")
	return nil
}

// lightSignatureTest flashes the letter of each machine, one after the other: the machines named, or every one the
// listing shows. Whether signatures are on does not matter to a test, which is how a person looks at them first.
func lightSignatureTest(names []string, s Streams) error {
	machines := voiceMachines(nil)
	if len(names) > 0 { // only the ones asked for
		machines = nil
		for _, m := range names {
			if m = sound.MachineName(m); m != "" {
				machines = append(machines, m)
			}
		}
	}
	st := sound.LightLoad()
	for _, m := range machines {
		if st.Letter(m) == "" {
			return outbox.Usagef("light signature test: %q has no letter in its name (`aivoicebus light signature set %s LETTER`)", m, m)
		}
	}
	if err := sound.LightSupported(); err != nil {
		return outbox.Usagef("light signature test: %v", err)
	}
	_, _, _ = sound.LightSetup()
	width := 0
	for _, m := range machines {
		width = max(width, len(m))
	}
	for i, m := range machines {
		p, _ := sound.SignOnly(st.Letter(m))
		fmt.Fprintf(s.Out, "%-*s  %s\n", width, m, letterShown(st, m))
		if err := sound.LightTestPattern(p); err != nil {
			return fmt.Errorf("light signature test: %v", err)
		}
		if i < len(machines)-1 {
			time.Sleep(900 * time.Millisecond)
		}
	}
	lightFocusNote(s)
	return nil
}
