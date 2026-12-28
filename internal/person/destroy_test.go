package person_test

import (
	"encoding/hex"
	"strings"
	"testing"
	"time"

	"github.com/baditaflorin/aivoicebus/internal/person"
	"github.com/baditaflorin/aivoicebus/internal/person/persontest"
)

func allow(t *testing.T, way, name, public string) {
	t.Helper()
	_, raw, err := person.ParsePublic(public)
	if err == nil {
		err = person.AllowDestroyer(person.Destroyer{Way: way, Name: name, ID: person.KeyID(raw), Host: "laptop"})
	}
	if err != nil {
		t.Fatal(err)
	}
}

func TestATrustedPasskeyApprovesNothingDestructiveUntilThePersonSaysSo(t *testing.T) {
	q, k := asked(), enrolled(t)
	try := func() error {
		_, err := person.JudgeTouched(k.Touch(t, q, nil, nil, "Delete it"), q, time.Now())
		return err
	}
	if try() == nil {
		t.Fatal("trust alone was enough")
	}
	allow(t, person.TouchPasskey, "test-key", k.B64())
	a := k.Touch(t, q, nil, nil, "Delete it")
	if name, err := person.JudgeTouched(a, q, time.Now()); err != nil || name != "test-key" {
		t.Fatal(name, err)
	}
	if _, err := person.JudgeTouched(a, q, time.Now()); err == nil || !strings.Contains(err.Error(), "used already") {
		t.Fatalf("a replay: %v", err)
	}
	if ok, err := person.DisallowDestroyer(person.TouchPasskey, "test-key"); !ok || err != nil || try() == nil {
		t.Fatal("taken back, and still believed", ok, err)
	}
	// another key under the same name inherits nothing
	allow(t, person.TouchPasskey, "test-key", k.B64())
	if _, err := person.UntrustPasskey("test-key"); err != nil {
		t.Fatal(err)
	}
	k = persontest.New(t)
	k.EnrolPasskey(t, "test-key")
	if try() == nil {
		t.Fatal("a new key took over what the old one was allowed")
	}
}

func TestATouchedAnswerIsForOneQuestionAndOneAnswer(t *testing.T) {
	q, k := asked(), enrolled(t)
	allow(t, person.TouchPasskey, "test-key", k.B64())
	other := q
	other.Asked = `[{"question":"Delete everything?"}]`
	changed := k.Touch(t, q, nil, nil, "Keep it")
	changed.Answers = []string{"Delete it"}
	for name, c := range map[string]struct {
		a    person.Touched
		want person.Question
	}{
		"other words":   {k.Touch(t, q, nil, nil, "Delete it"), other},
		"other answer":  {changed, q},
		"other machine": {k.Touch(t, q, func(a *person.Touched) { a.Machine = "imac" }, nil, "Delete it"), q},
		"other session": {k.Touch(t, q, func(a *person.Touched) { a.Session = "s2" }, nil, "Delete it"), q},
		"expired":       {k.Touch(t, q, func(a *person.Touched) { a.Exp = time.Now().Add(-time.Second).Unix() }, nil, "Delete it"), q},
		"too long":      {k.Touch(t, q, func(a *person.Touched) { a.Exp = time.Now().Add(time.Hour).Unix() }, nil, "Delete it"), q},
		"no finger":     {k.Touch(t, q, nil, func(as *persontest.Assertion) { as.Flags = 0x01 }, "Delete it"), q},
		"other page":    {k.Touch(t, q, nil, func(as *persontest.Assertion) { as.Origin = "https://evil.example" }, "Delete it"), q},
		"a stranger":    {persontest.New(t).Touch(t, q, nil, nil, "Delete it"), q},
	} {
		if _, err := person.JudgeTouched(c.a, c.want, time.Now()); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
}

func TestAnotherMacsFingerprintKeyMayApproveOnceAllowed(t *testing.T) {
	q, mac := asked(), enrolled(t)
	laptop := persontest.New(t)
	k, err := person.Trust("laptop", laptop.B64())
	if err != nil {
		t.Fatal(err)
	}
	sign := func(payload func(person.Touched) []byte) person.Touched {
		a := person.Touched{Nonce: persontest.Nonce(), Machine: q.Machine, Session: q.Session, Question: q.ID,
			Exp: time.Now().Add(time.Minute).Unix(), Answers: []string{"Delete it"}, KeyID: k.ID}
		a.Sig, _ = laptop.Sign("", payload(a))
		return a
	}
	own := func(a person.Touched) []byte { return a.SignedBytes(q.Asked) }
	if _, err := person.JudgeTouched(sign(own), q, time.Now()); err == nil {
		t.Fatal("a trusted key approved without being allowed")
	}
	allow(t, person.TouchKey, "laptop", laptop.B64())
	if name, err := person.JudgeTouched(sign(own), q, time.Now()); err != nil || name != "laptop" {
		t.Fatal(name, err)
	}
	if _, err := person.JudgeTouched(sign(func(a person.Touched) []byte { return a.Challenge(q.Asked) }), q, time.Now()); err == nil {
		t.Fatal("bytes made for a passkey passed for a key")
	}
	if ways, hosts := person.TouchWays(); len(ways) != 1 || ways[0] != person.TouchKey || len(hosts) != 1 || hosts[0] != "laptop" {
		t.Fatal(ways, hosts)
	}
	_ = mac
}

func TestSecretsAndAccessStayAtTheirComputerEvenWithATouch(t *testing.T) {
	for _, s := range []string{"Delete the old password?", "Remove alice's access?", "Drop the admin table?", "Purge the API keys?",
		"Delete the drop-in that sets PermitRootLogin?", "Șterg parola veche?", "Shall I disable the guard and force push?", "Delete the login page?"} {
		if person.OnlyHere(s) == "" {
			t.Errorf("a touch may decide %q", s)
		}
	}
	for _, s := range []string{"Delete the old table?", "Publish release 2.0?", "Spend $20 on it?", "Ștergem fișierele vechi?", "Remove the design tokens?"} {
		if w := person.OnlyHere(s); w != "" {
			t.Errorf("%q stays because of %q", s, w)
		}
	}
}

// The same value is pinned in the Hub's web/test/answer-sign.test.mjs: if one side changes, every touched answer is refused.
func TestTheTouchedChallengeIsTheOneThePageSigns(t *testing.T) {
	a := person.Touched{Nonce: "nonce-1", Machine: "laptop-b", Session: "session-1", Question: "question-1", Exp: 1800000000, Answers: []string{"Delete it", "No"}}
	if got := hex.EncodeToString(a.Challenge(`[{"question":"Ștergem tabelul?"}]`)); got != "35591aeda912798843d741c9d82598770e9d1f8aeb395b86c98d2e7925f75e2b" {
		t.Fatal(got)
	}
}
