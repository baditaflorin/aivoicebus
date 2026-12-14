package sound

import (
	"crypto/sha256"
	"encoding/binary"
	"math"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/baditaflorin/aivoicebus/internal/config"
)

// A voice is the pitch a sending machine's taps have, so the person feels which machine is speaking: the
// pattern says what happened (a task, a done), the voice says who from. The machine's name is all it is
// made of: hashed, so it is the same on every Mac and after every restart with nothing saved, and never
// the text of a message or a session's name (a machine has one voice, whichever of its sessions sent).
// A voice moves every tone of a pattern up or down by a factor and leaves the rhythm alone, so the
// patterns stay told apart by feel under any voice.

// Voice is one pitch.
type Voice struct {
	Name  string
	Pitch float64 // the factor every tone's frequency is multiplied by
}

// voices are about 1/6 of an octave apart (a minor third), from low to high. The top stays under the
// helper's 4 kHz for the highest tone any pattern has, and the bottom is clamped at its 95 Hz.
var voices = []Voice{
	{"deep", 0.58}, {"low", 0.68}, {"warm", 0.80}, {"mellow", 0.94},
	{"clear", 1.10}, {"bright", 1.30}, {"high", 1.52}, {"keen", 1.80},
}

// voiceSalt is part of what a machine's name is hashed with; changing it moves every machine to another
// voice. It was picked, from the few hundred that were tried, as one that gives the four Macs this was
// built for four voices at least two steps apart; a hash alone puts two of any four machines on one voice
// more often than not (8 voices), which `aivoicebus sound voices` says when it happens.
const voiceSalt = "v149:"

// Voices lists the voices, lowest first.
func Voices() []Voice { return append([]Voice(nil), voices...) }

// MachineName is the machine an identity or a host name stands for: the text before the first "/", lower
// case, so "Imac/claude.a1" and "imac" are one machine.
func MachineName(s string) string {
	h, _, _ := strings.Cut(strings.TrimSpace(s), "/")
	return strings.ToLower(strings.TrimSpace(h))
}

// VoiceOf is the voice of a machine (an identity is cut to its host) and its place in Voices.
func VoiceOf(machine string) (int, Voice) {
	sum := sha256.Sum256([]byte(voiceSalt + MachineName(machine)))
	i := int(binary.BigEndian.Uint32(sum[:4]) % uint32(len(voices)))
	return i, voices[i]
}

// Shared groups the machines among names that have one voice, each group sorted, the groups by voice:
// where two machines sound alike. A name twice is one machine.
func Shared(names []string) [][]string {
	byVoice := map[int][]string{}
	seen := map[string]bool{}
	for _, n := range names {
		n = MachineName(n)
		if n == "" || seen[n] {
			continue
		}
		seen[n] = true
		i, _ := VoiceOf(n)
		byVoice[i] = append(byVoice[i], n)
	}
	var out [][]string
	for i := range voices {
		if g := byVoice[i]; len(g) > 1 {
			sort.Strings(g)
			out = append(out, g)
		}
	}
	return out
}

// KnownMachines lists the machines this one has heard a signed message from (their keys are pinned in
// ~/.config/aivoicebus), sorted: the machines whose voices are worth listing.
func KnownMachines() []string {
	var out []string
	for _, l := range strings.Split(config.KnownMachinesText(), "\n") {
		if f := strings.Fields(l); len(f) >= 2 {
			out = append(out, MachineName(f[0]))
		}
	}
	sort.Strings(out)
	return slices.Compact(out)
}

// The helper's frequency range (haptic.c clamps to it too; keeping the table inside it keeps what the
// tests check true of what is played).
const (
	minHz = 95
	maxHz = 4000
)

// In is p with every tone moved to voice v: the same rhythm and strengths, the pitch times v.Pitch.
func (p Pattern) In(v Voice) Pattern {
	out := Pattern{Name: p.Name, Desc: p.Desc, Args: make([]string, len(p.Args))}
	for i, a := range p.Args {
		out.Args[i] = shiftBurst(a, v.Pitch)
	}
	return out
}

// shiftBurst moves the tones of one helper argument ("wait:MS" or "BASEAMP,BASEMS[:HZ,AMP,MS]...").
func shiftBurst(arg string, pitch float64) string {
	if strings.HasPrefix(arg, "wait:") {
		return arg
	}
	parts := strings.Split(arg, ":")
	for i := 1; i < len(parts); i++ {
		f := strings.Split(parts[i], ",")
		hz, err := strconv.ParseFloat(f[0], 64)
		if err != nil || len(f) != 3 {
			continue // not a tone: left as it is, the helper says what it thinks of it
		}
		f[0] = strconv.FormatFloat(math.Min(math.Max(math.Round(hz*pitch), minHz), maxHz), 'f', 0, 64)
		parts[i] = strings.Join(f, ",")
	}
	return strings.Join(parts, ":")
}
