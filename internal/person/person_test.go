package person_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/baditaflorin/aivoicebus/internal/config"
	"github.com/baditaflorin/aivoicebus/internal/msg"
	"github.com/baditaflorin/aivoicebus/internal/person"
	"github.com/baditaflorin/aivoicebus/internal/person/persontest"
)

func home(t *testing.T) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
}

// A message as a reader holds it: signed by its machine (Verified says so) and carrying a person mark.
func markedBy(t *testing.T, s *persontest.Signer, text string) msg.Message {
	t.Helper()
	m := msg.Message{ID: "3f2a9c01de", From: "lap/claude.a1", To: "desk/codex.b2", Kind: msg.KindTask, Prio: "urgent", Verified: msg.VerifiedSigned}
	m.Body = s.Body(t, m, text)
	return m
}

func enrol(t *testing.T, name string, s *persontest.Signer) {
	t.Helper()
	if _, err := person.Trust(name, s.B64()); err != nil {
		t.Fatal(err)
	}
}

func TestAMarkByAnEnrolledKeyIsAcceptedAndTakenOffTheBody(t *testing.T) {
	home(t)
	s := persontest.New(t)
	enrol(t, "mba-m4", s)
	v := person.Judge(markedBy(t, s, "upgrade fleet-guard to 0.3.17"))
	if !v.Marked || v.Name != "mba-m4" || v.Bad != "" || v.Text != "upgrade fleet-guard to 0.3.17" {
		t.Fatalf("%+v", v)
	}
}

func TestNoMarkIsNoVerdict(t *testing.T) {
	home(t)
	m := msg.Message{ID: "a", From: "lap/claude.a1", To: "all", Body: "hello\nand a [person v1 not at the end] note\nbye", Verified: msg.VerifiedSigned}
	if v := person.Judge(m); v.Marked || v.Name != "" || v.Bad != "" || v.Text != m.Body {
		t.Fatalf("%+v", v)
	}
	// a body that is only a mark has no text to be about
	m.Body = "[person v1 0123456789abcdef 1 AAAA]"
	if v := person.Judge(m); v.Marked {
		t.Fatalf("a lone mark line is not a mark: %+v", v)
	}
}

func TestAnythingChangedAfterSigningBreaksTheMark(t *testing.T) {
	home(t)
	s := persontest.New(t)
	enrol(t, "mba-m4", s)
	base := markedBy(t, s, "restart the build agents")
	for name, edit := range map[string]func(m *msg.Message){
		"the text":     func(m *msg.Message) { m.Body = strings.Replace(m.Body, "restart", "wipe", 1) },
		"the target":   func(m *msg.Message) { m.To = "all" },
		"the sender":   func(m *msg.Message) { m.From = "lap/claude.zz" },
		"the id":       func(m *msg.Message) { m.ID = "ffffffffff" },
		"the kind":     func(m *msg.Message) { m.Kind = "" },
		"the priority": func(m *msg.Message) { m.Prio = "fyi" },
		"the reply-to": func(m *msg.Message) { m.Re = "0000000000" },
	} {
		m := base
		edit(&m)
		v := person.Judge(m)
		if !v.Marked || v.Name != "" || !strings.Contains(v.Bad, "does not verify") {
			t.Errorf("changing %s: %+v", name, v)
		}
	}
	// the thread and the title are filled in by others and are not covered
	m := base
	m.Thread = "any"
	m.FromTitle = "a title"
	if v := person.Judge(m); v.Name != "mba-m4" {
		t.Errorf("the thread must not matter: %+v", v)
	}
}

func TestAMarkNeedsAMessageItsMachineSigned(t *testing.T) {
	home(t)
	s := persontest.New(t)
	enrol(t, "mba-m4", s)
	for _, verdict := range []string{msg.VerifiedUnsigned, msg.VerifiedBad, msg.VerifiedChanged, ""} {
		m := markedBy(t, s, "do it")
		m.Verified = verdict
		v := person.Judge(m)
		if v.Name != "" || !strings.Contains(v.Bad, "not signed by a machine") || v.Text != "do it" {
			t.Errorf("machine verdict %q: %+v", verdict, v)
		}
	}
}

func TestAKeyThatWasNeverEnrolledHereIsNotTheirs(t *testing.T) {
	home(t)
	s, other := persontest.New(t), persontest.New(t)
	enrol(t, "mba-m4", s)
	v := person.Judge(markedBy(t, other, "run it"))
	if v.Name != "" || !strings.Contains(v.Bad, "not one the person enrolled") {
		t.Fatalf("%+v", v)
	}
	// and with nothing enrolled at all
	home(t)
	if v := person.Judge(markedBy(t, s, "run it")); v.Name != "" || v.Bad == "" {
		t.Fatalf("%+v", v)
	}
}

func TestAMalformedMarkIsReportedNotTrusted(t *testing.T) {
	home(t)
	for _, line := range []string{
		"[person v1 zzzzzzzzzzzzzzzz 1700000000 AAAA]",
		"[person v1 0123456789abcdef notanumber AAAA]",
		"[person v1 0123456789abcdef 1700000000 ***]",
		"[person v1 0123456789abcdef 1700000000]",
		"[person v1 0123456789ABCDEF 1700000000 AAAA]",
		"[person v1 0123456789abcdef 1700000000 AAAA] and more",
	} {
		m := msg.Message{ID: "a", From: "lap/claude.a1", To: "all", Body: "do it\n" + line, Verified: msg.VerifiedSigned}
		v := person.Judge(m)
		if !v.Marked || v.Name != "" || v.Bad == "" || v.Text != "do it" {
			t.Errorf("%q: %+v", line, v)
		}
	}
}

func TestMarkSurvivesTrailingWhitespaceAddedInTransit(t *testing.T) {
	home(t)
	s := persontest.New(t)
	enrol(t, "mba-m4", s)
	m := markedBy(t, s, "text that ends with a newline\n")
	m.Body += "\n  \r\n"
	if v := person.Judge(m); v.Name != "mba-m4" || v.Text != "text that ends with a newline\n" {
		t.Fatalf("%+v", v)
	}
}

func TestRetractedAndSystemMessagesAreLeftAlone(t *testing.T) {
	home(t)
	s := persontest.New(t)
	enrol(t, "mba-m4", s)
	m := markedBy(t, s, "x")
	m.Retracted = &msg.Retraction{}
	if v := person.Judge(m); v.Marked {
		t.Errorf("a tombstone's body is the node's: %+v", v)
	}
}

func TestPayloadFormatIsPinned(t *testing.T) {
	// Changing this is a protocol change: every enrolled Mac's old marks would stop verifying.
	m := msg.Message{ID: "id1", From: "a/b.c", To: "d/e.f", Re: "r1", Kind: "task", Prio: "urgent"}
	want := "aivoicebus-person-v1\nid1\na/b.c\nd/e.f\nr1\ntask\nurgent\n1700000000\n5\nhello"
	if got := string(person.Payload(m, "hello", 1700000000)); got != want {
		t.Fatalf("payload:\n%q\nwant\n%q", got, want)
	}
}

func TestKeyIDAndFingerprint(t *testing.T) {
	s := persontest.New(t)
	raw, _ := s.Public()
	id, fp := person.KeyID(raw), person.Fingerprint(raw)
	if len(id) != 16 || strings.ReplaceAll(fp, "-", "") != id || strings.Count(fp, "-") != 3 {
		t.Fatalf("%q %q", id, fp)
	}
}

func TestTrustListIsEditedOnlyByNamedKeysAndSurvivesHandEdits(t *testing.T) {
	home(t)
	a, b := persontest.New(t), persontest.New(t)
	enrol(t, "mba-m4", a)
	enrol(t, "mba-m4", a) // the same again is a no-op
	if _, err := person.Trust("mba-m4", b.B64()); err == nil || !strings.Contains(err.Error(), "taken") {
		t.Errorf("a used name must not take another key: %v", err)
	}
	if _, err := person.Trust("other", a.B64()); err == nil || !strings.Contains(err.Error(), "already") {
		t.Errorf("a key enrolled twice under two names: %v", err)
	}
	if _, err := person.Trust("bad name!", b.B64()); err == nil {
		t.Error("a name with a space and a bang")
	}
	if _, err := person.Trust("x", "not a key"); err == nil {
		t.Error("not a key")
	}
	enrol(t, "imac", b)
	ks, err := person.Trusted()
	if err != nil || len(ks) != 2 || ks[0].Name != "imac" || ks[1].Name != "mba-m4" {
		t.Fatalf("%+v %v", ks, err)
	}
	// a line whose id is not its key's was edited by hand
	path := filepath.Join(config.Dir(), "person-keys")
	b0, _ := os.ReadFile(path)
	forged := strings.Replace(string(b0), ks[0].ID, "0000000000000000", 1)
	if err := os.WriteFile(path, []byte(forged), 0o600); err != nil {
		t.Fatal(err)
	}
	if ks, _ := person.Trusted(); len(ks) != 1 || ks[0].Name != "mba-m4" {
		t.Errorf("a hand-edited line was believed: %+v", ks)
	}
	if fi, _ := os.Stat(path); fi.Mode().Perm() != 0o600 {
		t.Errorf("mode %v", fi.Mode())
	}
}

func TestUntrust(t *testing.T) {
	home(t)
	a := persontest.New(t)
	enrol(t, "mba-m4", a)
	m := markedBy(t, a, "go")
	if ok, err := person.Untrust("nobody"); ok || err != nil {
		t.Errorf("untrust of a stranger: %v %v", ok, err)
	}
	if ok, err := person.Untrust("mba-m4"); !ok || err != nil {
		t.Fatalf("%v %v", ok, err)
	}
	if v := person.Judge(m); v.Name != "" || v.Bad == "" {
		t.Errorf("a forgotten key still signs: %+v", v)
	}
}

func TestReasonIsOneShortLine(t *testing.T) {
	got := person.Reason("imac/claude.7f3a", "line one\nline   two\t"+strings.Repeat("x", 300))
	if strings.ContainsAny(got, "\n\t") || strings.Contains(got, "  ") || len([]rune(got)) > 200 || !strings.HasPrefix(got, "send to imac/claude.7f3a: line one line two ") {
		t.Fatalf("%q", got)
	}
}
