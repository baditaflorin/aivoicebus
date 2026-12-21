package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

type signListJSON struct {
	Signature bool `json:"signature"`
	Machines  []struct {
		Machine string `json:"machine"`
		Letter  string `json:"letter"`
		Morse   string `json:"morse"`
		Chosen  bool   `json:"chosen"`
		This    bool   `json:"this"`
	} `json:"machines"`
	Shared [][]string `json:"shared"`
}

// signHome is lightHome with this machine's name pinned. The name of the host running the test joins every listing and its
// letter is one more a test could give to a machine of its own: a CI container is named by hex (7b66aa24ca2d is "b", the
// letter the tests give macbook-pro), so an unpinned name made them pass or fail with the host.
func signHome(t *testing.T) string {
	t.Helper()
	t.Setenv("AIVOICEBUS_HOST", "zulu-testbed")
	return lightHome(t)
}

func signList(t *testing.T, extra ...string) signListJSON {
	t.Helper()
	code, out, e := run(t, "", append([]string{"light", "signature", "list", "--json"}, extra...)...)
	var v signListJSON
	if code != 0 || json.Unmarshal([]byte(out), &v) != nil {
		t.Fatalf("light signature --json: code %d, %q %q", code, out, e)
	}
	return v
}

func (v signListJSON) of(machine string) (letter, morse string, chosen, found bool) {
	for _, m := range v.Machines {
		if m.Machine == machine {
			return m.Letter, m.Morse, m.Chosen, true
		}
	}
	return
}

// signLine is the listing's line for machine with its padding squeezed out (the width follows the longest name,
// and a test run may have any host name).
func signLine(out, machine string) string {
	for _, l := range strings.Split(out, "\n") {
		if f := strings.Fields(l); len(f) > 0 && f[0] == machine {
			return strings.Join(f, " ")
		}
	}
	return ""
}

func TestSignaturesAreOnUntilTurnedOffAndTheStatusSaysSo(t *testing.T) {
	signHome(t)
	if st := lightJSON(t); !st.Signature {
		t.Fatalf("on by default: %+v", st)
	}
	if _, out, _ := run(t, "", "light"); !strings.Contains(out, "signature: on, a flash from another machine ends with that machine's letter in Morse") {
		t.Fatalf("status: %q", out)
	}
	if code, out, e := run(t, "", "light", "signature", "off"); code != 0 || !strings.Contains(out, "signature: off") {
		t.Fatalf("%d %q %q", code, out, e)
	}
	if st := lightJSON(t); st.Signature {
		t.Fatalf("off is saved: %+v", st)
	}
	if _, out, _ := run(t, "", "light"); !strings.Contains(out, "signature: off, a flash is the event's pattern alone") {
		t.Fatalf("status: %q", out)
	}
	if code, out, _ := run(t, "", "light", "signature", "on"); code != 0 || !strings.Contains(out, "signature: on") || !lightJSON(t).Signature {
		t.Fatalf("%d %q", code, out)
	}
	if code, out, _ := run(t, "", "light", "sign", "off"); code != 0 || !strings.Contains(out, "signature: off") {
		t.Fatalf("`sign` is a short name: %d %q", code, out)
	}
	if b, _ := os.ReadFile(filepath.Join(os.Getenv("HOME"), ".config", "aivoicebus", "light")); !strings.Contains(string(b), `"no_signature":true`) {
		t.Fatalf("one small file: %q", b)
	}
}

func TestTheListShowsTheLetterOfThisMachineAndOfTheOnesAskedFor(t *testing.T) {
	signHome(t)
	v := signList(t, "mac14-m1pro-mbp", "IMAC-M1-IMAC", "pentests-macbook-air-m1-mba", "123")
	for machine, want := range map[string][2]string{
		"mac14-m1pro-mbp": {"m", "--"}, "imac-m1-imac": {"i", ".."}, "pentests-macbook-air-m1-mba": {"p", ".--."},
	} {
		letter, morse, chosen, found := v.of(machine)
		if !found || letter != want[0] || morse != want[1] || chosen {
			t.Errorf("%s: %q %q %v %v", machine, letter, morse, chosen, found)
		}
	}
	if letter, morse, _, found := v.of("123"); !found || letter != "" || morse != "" {
		t.Errorf("a name with no letter is listed as having none: %q %q", letter, morse)
	}
	this := 0
	for _, m := range v.Machines {
		if m.This {
			this++
		}
	}
	if this != 1 || !v.Signature || len(v.Shared) != 0 {
		t.Fatalf("%+v", v)
	}
	code, out, _ := run(t, "", "light", "signature", "list", "mac14-m1pro-mbp")
	if code != 0 || signLine(out, "mac14-m1pro-mbp") != "mac14-m1pro-mbp m (--)" || !strings.Contains(out, "(this machine)") || !strings.Contains(out, "light signature test") {
		t.Fatalf("%d %q", code, out)
	}
	if code, out, _ := run(t, "", "light", "signature"); code != 0 || !strings.Contains(out, "(this machine)") {
		t.Fatalf("with nothing asked, this machine and the ones heard from: %d %q", code, out)
	}
}

func TestALetterCanBeGivenAndTakenBackAndTwoMachinesWithOneAreSaid(t *testing.T) {
	signHome(t)
	if v := signList(t, "mac14-m1pro-mbp", "macbook-pro"); len(v.Shared) != 1 || strings.Join(v.Shared[0], " ") != "mac14-m1pro-mbp macbook-pro" {
		t.Fatalf("two machines flash alike: %+v", v.Shared)
	}
	if _, out, _ := run(t, "", "light", "signature", "list", "mac14-m1pro-mbp", "macbook-pro"); !strings.Contains(out, "!! mac14-m1pro-mbp, macbook-pro flash the same letter") {
		t.Fatalf("%q", out)
	}
	if code, out, e := run(t, "", "light", "signature", "set", "MacBook-Pro/claude.1", "B"); code != 0 || out != "macbook-pro: b (-...)\n" {
		t.Fatalf("%d %q %q", code, out, e)
	}
	v := signList(t, "mac14-m1pro-mbp", "macbook-pro")
	if letter, _, chosen, _ := v.of("macbook-pro"); letter != "b" || !chosen || len(v.Shared) != 0 {
		t.Fatalf("%+v", v)
	}
	if _, out, _ := run(t, "", "light", "signature", "list", "macbook-pro"); signLine(out, "macbook-pro") != "macbook-pro b (-...) (chosen)" {
		t.Fatalf("%q", out)
	}
	if code, out, _ := run(t, "", "light", "signature", "reset", "macbook-pro"); code != 0 || out != "macbook-pro: m (--)\n" {
		t.Fatalf("%d %q", code, out)
	}
	if _, _, chosen, _ := signList(t, "macbook-pro").of("macbook-pro"); chosen {
		t.Fatal("reset gives the name's own letter back")
	}
}

func TestASignatureChangeIsCheckedAtOnce(t *testing.T) {
	h := signHome(t)
	for name, args := range map[string][]string{
		"a digit":                 {"light", "signature", "set", "mac14", "7"},
		"two letters":             {"light", "signature", "set", "mac14", "ab"},
		"no letter":               {"light", "signature", "set", "mac14"},
		"a name with a space":     {"light", "signature", "set", "my mac", "a"},
		"a name with a control":   {"light", "signature", "set", "mac\x07", "a"},
		"an empty name":           {"light", "signature", "set", "", "a"},
		"a name that is too long": {"light", "signature", "set", strings.Repeat("a", 65), "a"},
		"reset with nothing":      {"light", "signature", "reset"},
		"a switch with an extra":  {"light", "signature", "on", "now"},
		"an unknown word":         {"light", "signature", "shout"},
		"json on a change":        {"light", "signature", "off", "--json"},
		"a test of nothing":       {"light", "signature", "test", "123"},
	} {
		if code, _, e := run(t, "", args...); code != exitUsage {
			t.Errorf("%s: code %d, %q", name, code, e)
		}
	}
	if b, err := os.ReadFile(filepath.Join(h, ".config", "aivoicebus", "light")); err == nil && (strings.Contains(string(b), "letters") || strings.Contains(string(b), "no_signature")) {
		t.Fatalf("a refused change was saved: %s", b)
	}
}

func TestTheLettersAWholeFleetHasAreBounded(t *testing.T) {
	signHome(t)
	for i := 0; i < maxLetters; i++ {
		if code, _, e := run(t, "", "light", "signature", "set", fmt.Sprintf("m%d", i), "a"); code != 0 {
			t.Fatalf("%d: %d %q", i, code, e)
		}
	}
	if code, _, e := run(t, "", "light", "signature", "set", "one-too-many", "a"); code != exitUsage || !strings.Contains(e, "reset MACHINE") {
		t.Fatalf("%d %q", code, e)
	}
	if code, _, e := run(t, "", "light", "signature", "set", "m0", "b"); code != 0 { // one already there is changed
		t.Fatalf("%d %q", code, e)
	}
}

func TestATestFromAMachineIsCheckedBeforeAnythingIsBuiltOrFlashed(t *testing.T) {
	h := signHome(t)
	for name, args := range map[string][]string{
		"a pattern from a machine": {"light", "test", "blink", "mac14"},
		"a machine with no letter": {"light", "test", "urgent", "123"},
		"three arguments":          {"light", "test", "urgent", "mac14", "now"},
		"local from a machine":     {"light", "test", "local", "mac14"},
	} {
		code, _, e := run(t, "", args...)
		if code != exitUsage {
			t.Errorf("%s: code %d, %q", name, code, e)
		}
	}
	if _, _, e := run(t, "", "light", "test", "blink", "mac14"); !strings.Contains(e, "only an event can come from a machine") {
		t.Errorf("%q", e)
	}
	if _, _, e := run(t, "", "light", "test", "urgent", "123"); !strings.Contains(e, "has no letter in its name") {
		t.Errorf("%q", e)
	}
	if _, _, e := run(t, "", "light", "test", "local", "mac14"); !strings.Contains(e, "no faint") {
		t.Errorf("%q", e)
	}
	if runtime.GOOS == "darwin" {
		if _, err := os.Stat(filepath.Join(h, ".config", "aivoicebus", "bin")); err == nil {
			t.Error("a refused test built the helper")
		}
	}
	if runtime.GOOS != "darwin" { // the same asked rightly gets as far as the platform
		if code, _, e := run(t, "", "light", "test", "urgent", "mac14"); code != exitUsage || !strings.Contains(e, "macOS only") {
			t.Errorf("%d %q", code, e)
		}
		if code, _, e := run(t, "", "light", "signature", "test"); code != exitUsage || !strings.Contains(e, "macOS only") {
			t.Errorf("%d %q", code, e)
		}
	}
}

func TestSignaturesAreInTheUsage(t *testing.T) {
	signHome(t)
	if _, _, e := run(t, "", "light", "shout"); !strings.Contains(e, "signature [on|off|list|test|set MACHINE LETTER|reset MACHINE]") || !strings.Contains(e, "test [EVENT [MACHINE]|PATTERN]") {
		t.Fatalf("%q", e)
	}
}
