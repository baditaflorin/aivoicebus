package sound

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/baditaflorin/aivoicebus/internal/config"
)

func TestEveryLetterHasItsOwnMorseCodeOfDotsAndDashes(t *testing.T) {
	seen := map[string]string{}
	for c := 'a'; c <= 'z'; c++ {
		code := Morse(string(c))
		if code == "" || strings.Trim(code, ".-") != "" || len(code) > 4 {
			t.Errorf("%c: %q", c, code)
		}
		if other, dup := seen[code]; dup {
			t.Errorf("%c and %s have one code %q", c, other, code)
		}
		seen[code] = string(c)
	}
	if Morse("S") != "..." || Morse("o") != "---" || Morse("f") != "..-." || Morse("m") != "--" || Morse("p") != ".--." || Morse("i") != ".." {
		t.Fatal("the letters of the four Macs, and SOS, are the ones the code says")
	}
	for _, bad := range []string{"", "ab", "1", "-", "é", " "} {
		if Morse(bad) != "" {
			t.Errorf("%q has no code", bad)
		}
	}
}

func TestAMachinesLetterIsTheFirstLetterOfItsNameUnlessThePersonGaveItAnother(t *testing.T) {
	var s LightSettings
	for name, want := range map[string]string{
		"florins-macbook-air-m4-mba": "f", "imac-m1-imac": "i", "mac14-m1pro-mbp": "m", "pentests-macbook-air-m1-mba": "p",
		"IMAC-M1-IMAC/claude.a1b2": "i", "0docker-builder": "d", "grokbot-box": "g", "123": "", "": "", "-_.": "",
	} {
		if got := s.Letter(name); got != want {
			t.Errorf("%q: %q, want %q", name, got, want)
		}
	}
	s.Letters = map[string]string{"mac14-m1pro-mbp": "X", "imac-m1-imac": "7", "pentests-macbook-air-m1-mba": "ab"}
	if s.Letter("mac14-m1pro-mbp/codex.1") != "x" {
		t.Error("a letter the person gave wins, in any case, for any session of the machine")
	}
	if s.Letter("imac-m1-imac") != "i" || s.Letter("pentests-macbook-air-m1-mba") != "p" {
		t.Error("a setting edited by hand that is not a letter is ignored")
	}
	if !s.Signs() || (LightSettings{NoSign: true}).Signs() {
		t.Error("signatures are on unless turned off")
	}
}

func TestMachinesThatShareALetterAreFoundAndALetterOfTheirOwnSeparatesThem(t *testing.T) {
	names := []string{"mac14-m1pro-mbp", "imac-m1-imac", "macbook-pro", "MAC14-m1pro-mbp/claude.1", "florins-macbook-air-m4-mba"}
	var s LightSettings
	got := SharedLetters(s, names)
	if len(got) != 1 || strings.Join(got[0], " ") != "mac14-m1pro-mbp macbook-pro" {
		t.Fatalf("%v", got)
	}
	s.Letters = map[string]string{"macbook-pro": "b"}
	if got := SharedLetters(s, names); len(got) != 0 {
		t.Fatalf("%v", got)
	}
}

func TestASignedPatternIsThePatternThenAPauseOfThreeDotsThenTheLetter(t *testing.T) {
	blink := lightPresets[0]
	got, ok := blink.Sign("i")
	want := []string{"1,250", "0,300", "1,100", "0,100", "1,100"}
	if !ok || strings.Join(got.Args, " ") != strings.Join(want, " ") || got.Name != "blink" || got.Desc != blink.Desc {
		t.Fatalf("%v %v", ok, got)
	}
	if got, _ := blink.Sign("m"); strings.Join(got.Args[1:], " ") != "0,300 1,300 0,100 1,300" {
		t.Fatalf("a dash is three dots: %v", got.Args)
	}
	if len(blink.Args) != 1 {
		t.Fatal("the pattern itself is not changed")
	}
	if _, ok := blink.Sign("7"); ok {
		t.Fatal("a digit is not a letter")
	}
	if _, ok := (LightPattern{Args: []string{"1,x"}}).Sign("a"); ok {
		t.Fatal("an item that is not one is not built on")
	}
}

// Whatever event and whatever machine, what reaches the helper is something it accepts: at most 16 items and 3 s.
func TestEverySignedPatternIsWithinTheHelpersLimitsAndNeverLosesALetter(t *testing.T) {
	for _, p := range lightPresets {
		base, _ := argsMS(p.Args)
		for c := 'a'; c <= 'z'; c++ {
			got, ok := p.Sign(string(c))
			if !ok {
				t.Errorf("%s + %c does not fit", p.Name, c)
				continue
			}
			ms := lightMS(t, p.Name+"+"+string(c), got.Args)
			if ms > helperMaxMS || len(got.Args) > helperMaxItems || ms <= float64(base) {
				t.Errorf("%s + %c: %d items, %.0f ms", p.Name, c, len(got.Args), ms)
			}
			if strings.Join(got.Args[:len(p.Args)], " ") != strings.Join(p.Args, " ") {
				t.Errorf("%s + %c: the pattern changed", p.Name, c)
			}
			if last := got.Args[len(got.Args)-1]; !strings.HasPrefix(last, "1,") {
				t.Errorf("%s + %c ends with %q: a letter ends lit and the helper puts the keyboard back", p.Name, c, last)
			}
			lit := 0
			for _, a := range got.Args[len(p.Args):] {
				if strings.HasPrefix(a, "1,") {
					lit++
				}
			}
			if lit != len(Morse(string(c))) {
				t.Errorf("%s + %c: %d lit items for the code %q", p.Name, c, lit, Morse(string(c)))
			}
		}
	}
}

func TestALetterThatCannotFitIsLeftOutWholeNotCutShort(t *testing.T) {
	long := LightPattern{Name: "long", Args: []string{"1,900", "0,900", "1,900", "0,0,200"}} // 2900 ms: no room for a letter
	if got, ok := long.Sign("j"); ok || strings.Join(got.Args, " ") != strings.Join(long.Args, " ") {
		t.Fatalf("%v %v", ok, got)
	}
	slowest := LightPattern{Name: "slow", Args: []string{"1,0,450", "0,0,450", "1,0,450", "0,0,450"}}
	if got, ok := slowest.Sign("j"); !ok || len(got.Args) != 4+1+7 {
		t.Fatalf("the longest letter after the longest pattern fits at the fastest dot: %v %v", ok, got)
	}
	if got, _ := slowest.Sign("j"); !strings.Contains(strings.Join(got.Args, " "), "1,70") {
		t.Fatalf("and it is sped up to do so: %v", got.Args)
	}
	if got, _ := lightPresets[0].Sign("j"); !strings.Contains(strings.Join(got.Args, " "), "1,100") {
		t.Fatalf("a short pattern keeps the clearest dot: %v", got.Args)
	}
}

func TestAnArrivalFlashesItsPatternThenTheLetterOfTheMachineItCameFrom(t *testing.T) {
	f, clock := lightSetup(t)
	lightOn(t)
	next := func() { *clock = clock.Add(time.Minute) }
	Play(Urgent, Options{Machine: "MAC14-m1pro-mbp"})
	next()
	Play(Urgent, Options{Machine: "imac-m1-imac"})
	next()
	Play(Urgent, Options{})
	want := []string{
		lightArgs("flash") + " 0,300 1,300 0,100 1,300",
		lightArgs("flash") + " 0,300 1,100 0,100 1,100",
		lightArgs("flash"),
	}
	if got := flashes(f); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("flashed\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	next()
	if err := LightUpdate(func(s *LightSettings) error { s.Letters = map[string]string{"imac-m1-imac": "s"}; return nil }); err != nil {
		t.Fatal(err)
	}
	Play(Approval, Options{Machine: "imac-m1-imac/claude.1"})
	if got := flashes(f); got[len(got)-1] != lightArgs("breathe")+" 0,300 1,100 0,100 1,100 0,100 1,100" {
		t.Fatalf("a letter the person gave (s), for any session of the machine: %v", got[len(got)-1])
	}
}

func TestWithSignaturesOffOrNoMachineAFlashIsThePatternAlone(t *testing.T) {
	f, clock := lightSetup(t)
	lightOn(t)
	if err := LightUpdate(func(s *LightSettings) error { s.NoSign = true; return nil }); err != nil {
		t.Fatal(err)
	}
	Play(Urgent, Options{Machine: "mac14-m1pro-mbp"})
	*clock = clock.Add(time.Minute)
	if err := LightUpdate(func(s *LightSettings) error { s.NoSign = false; return nil }); err != nil {
		t.Fatal(err)
	}
	Play(Urgent, Options{Machine: "123"}) // a name with no letter
	*clock = clock.Add(time.Minute)
	Play(Urgent, Options{Machine: ""})
	for _, got := range flashes(f) {
		if got != lightArgs("flash") {
			t.Fatalf("%q", got)
		}
	}
	if len(flashes(f)) != 3 {
		t.Fatalf("%v", flashes(f))
	}
}

func TestATestFromAMachineFlashesTheSignatureToo(t *testing.T) {
	f, _ := lightSetup(t)
	if err := LightTestFrom(Approval, "pentests-macbook-air-m1-mba"); err != nil {
		t.Fatal(err)
	}
	if err := LightTest(Approval); err != nil {
		t.Fatal(err)
	}
	want := []string{lightArgs("breathe") + " 0,240 1,80 0,80 1,240 0,80 1,240 0,80 1,80", lightArgs("breathe")}
	if len(f.ran) != 2 || f.ran[0] != want[0] || f.ran[1] != want[1] {
		t.Fatalf("%v\nwant %v", f.ran, want)
	}
}

func TestSignatureSettingsRoundTripAndAFileFromBeforeThemGetsSignatures(t *testing.T) {
	lightSetup(t)
	old := `{"on":true,"patterns":{"urgent":"blink"}}` + "\n"
	if err := os.WriteFile(filepath.Join(config.Dir(), lightFile), []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	if s := LightLoad(); !s.On || !s.Signs() || s.Letter("mac14") != "m" {
		t.Fatalf("%+v", s)
	}
	if err := LightUpdate(func(s *LightSettings) error { s.NoSign, s.Letters = true, map[string]string{"a": "b"}; return nil }); err != nil {
		t.Fatal(err)
	}
	if s := LightLoad(); s.Signs() || s.Letter("a") != "b" || s.Name(Urgent) != "blink" {
		t.Fatalf("%+v", s)
	}
}

func TestSignOnlyIsTheLetterAloneAtTheClearestSpeed(t *testing.T) {
	p, ok := SignOnly("F")
	if !ok || strings.Join(p.Args, " ") != "1,100 0,100 1,100 0,100 1,300 0,100 1,100" || !strings.Contains(p.Desc, "..-.") {
		t.Fatalf("%v %v", ok, p)
	}
	if _, ok := SignOnly("1"); ok {
		t.Fatal("a digit")
	}
}

// Every pattern with every letter is one the real helper accepts, and it reads the same length from it.
func TestTheRealHelperAcceptsEverySignedPattern(t *testing.T) {
	out := buildLightHelper(t)
	for _, p := range lightPresets {
		for c := 'a'; c <= 'z'; c++ {
			s, ok := p.Sign(string(c))
			if !ok {
				t.Fatalf("%s + %c", p.Name, c)
			}
			got, err := exec.Command(out, append([]string{"--check"}, s.Args...)...).CombinedOutput()
			want := fmt.Sprintf("ok: %d items, %.0f ms", len(s.Args), lightMS(t, s.Name, s.Args))
			if err != nil || strings.TrimSpace(string(got)) != want {
				t.Errorf("%s + %c: %q %v, want %q", p.Name, c, got, err, want)
			}
		}
	}
}
