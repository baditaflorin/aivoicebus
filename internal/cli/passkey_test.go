package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/baditaflorin/aivoicebus/internal/config"
	"github.com/baditaflorin/aivoicebus/internal/person"
	"github.com/baditaflorin/aivoicebus/internal/person/persontest"
)

func calledBy(t *testing.T, agent bool) {
	old := agentCaller
	agentCaller = func() (bool, string) { return agent, "a test" }
	t.Cleanup(func() { agentCaller = old })
}

func TestEnrollingAPasskeyIsThePersonsAlone(t *testing.T) {
	mesh(t)
	k := persontest.New(t)
	raw, _ := k.Public()
	fp := person.Fingerprint(raw)
	trust := func() (int, string, string) {
		return run(t, "", "person", "passkey", "trust", "phone", k.B64(), persontest.Origin)
	}
	calledBy(t, true)
	if code, _, e := trust(); code == 0 || !strings.Contains(e, "run by an agent") {
		t.Fatalf("an agent enrolled a passkey: %d %s", code, e)
	}
	calledBy(t, false)
	if code, _, e := trust(); code == 0 || !strings.Contains(e, "needs you at a terminal") {
		t.Fatalf("%d %s", code, e)
	}
	typeAnswers(t, "0000-0000-0000-0000", " "+strings.ToUpper(fp)+" ", "y")
	if code, _, e := trust(); code == 0 || !strings.Contains(e, "nothing was enrolled") {
		t.Fatalf("%d %s", code, e)
	}
	if ks, _ := person.Passkeys(); len(ks) != 0 {
		t.Fatal(ks)
	}
	if code, out, e := trust(); code != 0 || !strings.Contains(out, "does not show those answers") || !strings.Contains(out, "Now run `aivoicebus setup`") {
		t.Fatalf("%d %s %s", code, out, e)
	}
	if _, out, _ := run(t, "", "person", "passkey", "list"); !strings.Contains(out, fp) || !strings.Contains(out, persontest.Origin) {
		t.Fatal(out)
	}
	if code, _, e := run(t, "", "person", "passkey", "untrust", "phone"); code != 0 {
		t.Fatal(e)
	}
	if ks, _ := person.Passkeys(); len(ks) != 0 {
		t.Fatal(ks)
	}
}

func TestAMacWithAFingerprintKeyAsksForTheFingerToEnrolAPasskey(t *testing.T) {
	mesh(t)
	calledBy(t, false)
	mac := withFinger(t, "mac")
	if err := os.WriteFile(person.KeyPath(), []byte("blob"), 0o600); err != nil { // this Mac has made its key
		t.Fatal(err)
	}
	k := persontest.New(t)
	raw, _ := k.Public()
	mac.Err = errNoTerminal
	typeAnswers(t, person.Fingerprint(raw), person.Fingerprint(raw))
	if code, _, _ := run(t, "", "person", "passkey", "trust", "phone", k.B64(), persontest.Origin); code == 0 {
		t.Fatal("enrolled without the finger")
	}
	if ks, _ := person.Passkeys(); len(ks) != 0 {
		t.Fatal(ks)
	}
	mac.Err = nil
	if code, _, e := run(t, "", "person", "passkey", "trust", "phone", k.B64(), persontest.Origin); code != 0 {
		t.Fatal(e)
	}
}

func TestAQuestionIsTakenBackAtTheComputer(t *testing.T) {
	mesh(t)
	calledBy(t, true) // it can only make the app ask, so an agent may run it too
	if code, out, e := run(t, "", "person", "questions"); code != 0 || !strings.Contains(out, "no question is kept") {
		t.Fatal(code, out, e)
	}
	list := `{"0123456789abcdef":{"session":"s","title":"Palette","ask":"Blue or green?","at":"` + time.Now().UTC().Format(time.RFC3339) + `"}}`
	if err := os.MkdirAll(config.Dir(), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(config.Dir(), "person-questions.json"), []byte(list), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, out, _ := run(t, "", "person", "questions"); !strings.Contains(out, "01234567") || !strings.Contains(out, "Palette") || !strings.Contains(out, "Blue or green?") {
		t.Fatal(out)
	}
	if code, _, e := run(t, "", "person", "questions", "take", "ffff"); code == 0 || !strings.Contains(e, "no question ffff") {
		t.Fatal(code, e)
	}
	if code, out, e := run(t, "", "person", "questions", "take"); code != 0 || !strings.Contains(out, "1 handed back") {
		t.Fatal(code, out, e)
	}
	if _, out, _ := run(t, "", "person", "questions"); !strings.Contains(out, "no question is kept") {
		t.Fatal(out)
	}
}
