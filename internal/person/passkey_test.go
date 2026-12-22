package person_test

import (
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/baditaflorin/aivoicebus/internal/msg"
	"github.com/baditaflorin/aivoicebus/internal/person"
	"github.com/baditaflorin/aivoicebus/internal/person/persontest"
)

var waits = person.Waiting{Me: "air/claude.a1b2", Session: "a1b2c3d4-0000-4000-8000-000000000001", Turn: "t1", Question: "Delete sample.txt?"}

func answerMsg(body string) msg.Message {
	return msg.Message{ID: "m1", From: "hub/web", To: waits.Me, Body: body, Verified: msg.VerifiedSigned}
}

func refused(t *testing.T, m msg.Message, w person.Waiting, at time.Time, want string) {
	t.Helper()
	a, name, err := person.JudgeAnswer(m, w, at)
	if err == nil || name != "" || a.Text != "" {
		t.Fatalf("accepted as %q: %+v", name, a)
	}
	if !strings.Contains(err.Error(), want) {
		t.Fatalf("refused for another reason: %v (want %q)", err, want)
	}
}

func TestAnAnswerIsTakenOnce(t *testing.T) {
	home(t)
	s := persontest.New(t)
	s.EnrolPasskey(t, "florin-phone")
	m := answerMsg(s.AnswerBody(t, persontest.NewAnswer(waits, "air", "Yes, delete it.\nThen stop."), nil))
	a, name, err := person.JudgeAnswer(m, waits, time.Now())
	if err != nil || name != "florin-phone" || a.Text != "Yes, delete it.\nThen stop." {
		t.Fatalf("%q %+v %v", name, a, err)
	}
	refused(t, m, waits, time.Now(), "used already")
	m.ID = "m2" // the same answer in a new message is still the same answer
	refused(t, m, waits, time.Now(), "used already")
}

func TestOneAnswerReadManyTimesAtOnceIsTakenOnce(t *testing.T) {
	home(t)
	s := persontest.New(t)
	s.EnrolPasskey(t, "k")
	m := answerMsg(s.AnswerBody(t, persontest.NewAnswer(waits, "air", "yes"), nil))
	var taken atomic.Int32
	var wg sync.WaitGroup
	for range 12 {
		wg.Go(func() {
			if _, _, err := person.JudgeAnswer(m, waits, time.Now()); err == nil {
				taken.Add(1)
			}
		})
	}
	wg.Wait()
	if taken.Load() != 1 {
		t.Fatalf("taken %d times", taken.Load())
	}
}

func TestAForgedAnswerIsRefused(t *testing.T) {
	home(t)
	s, other := persontest.New(t), persontest.New(t)
	s.EnrolPasskey(t, "k")
	fresh := func() person.Answer { return persontest.NewAnswer(waits, "air", "no") }

	refused(t, answerMsg(other.AnswerBody(t, fresh(), nil)), waits, time.Now(), "not one the person enrolled")
	// another key's signature under the enrolled key's id
	raw, _ := s.Public()
	oraw, _ := other.Public()
	a := fresh()
	good := s.AnswerBody(t, a, nil)
	swapped := &persontest.Signer{Key: other.Key}
	forged := strings.Replace(decode(t, swapped.AnswerBody(t, a, nil)), person.KeyID(oraw), person.KeyID(raw), 1)
	refused(t, answerMsg(a.Text+"\n"+encode(forged)), waits, time.Now(), "does not verify")
	// changed words
	refused(t, answerMsg("yes"+strings.TrimPrefix(good, "no")), waits, time.Now(), "changed after it was signed")

	for name, c := range map[string]struct {
		edit func(*persontest.Assertion)
		want string
	}{
		"another page":    {func(x *persontest.Assertion) { x.Origin = "https://evil.example" }, "another page"},
		"in a frame":      {func(x *persontest.Assertion) { x.CrossOrigin = true }, "another page"},
		"another site":    {func(x *persontest.Assertion) { x.RPID = "evil.example" }, "another site"},
		"no finger":       {func(x *persontest.Assertion) { x.Flags = 0x01 }, "without the person"},
		"nobody there":    {func(x *persontest.Assertion) { x.Flags = 0x04 }, "without the person"},
		"a registration":  {func(x *persontest.Assertion) { x.Type = "webauthn.create" }, "not a signature"},
		"a login's nonce": {func(x *persontest.Assertion) { x.Challenge = []byte("a sign-in to the same site") }, "changed after"},
	} {
		t.Run(name, func(t *testing.T) { refused(t, answerMsg(s.AnswerBody(t, fresh(), c.edit)), waits, time.Now(), c.want) })
	}
	m := answerMsg(good)
	m.Verified = msg.VerifiedUnsigned
	refused(t, m, waits, time.Now(), "not signed by a machine")
}

// Each field is changed inside the mark after signing: none may pass.
func TestChangingAnySignedFieldBreaksTheSignature(t *testing.T) {
	home(t)
	s := persontest.New(t)
	s.EnrolPasskey(t, "k")
	a := persontest.NewAnswer(waits, "air", "yes")
	j := decode(t, s.AnswerBody(t, a, nil))
	for old, new := range map[string]string{
		`"turn":"t1"`: `"turn":"t2"`, `"machine":"air"`: `"machine":"lap"`, a.Session: strings.Replace(a.Session, "1", "2", 1),
		"Delete sample.txt?": "Deploy prod?", a.Nonce: strings.Repeat("A", 43),
	} {
		if !strings.Contains(j, old) {
			t.Fatalf("%s is not in %s", old, j)
		}
		refused(t, answerMsg("yes\n"+encode(strings.Replace(j, old, new, 1))), waits, time.Now(), "changed after it was signed")
	}
}

func TestAMisdirectedAnswerIsRefusedAndNotUsedUp(t *testing.T) {
	home(t)
	s := persontest.New(t)
	s.EnrolPasskey(t, "k")
	m := answerMsg(s.AnswerBody(t, persontest.NewAnswer(waits, "air", "yes"), nil))
	for want, edit := range map[string]func(w *person.Waiting){
		"another session":            func(w *person.Waiting) { w.Session = "a1b2ffff-0000-4000-8000-000000000002" }, // same short name
		"another machine or session": func(w *person.Waiting) { w.Me = "air/claude.ffff" },
		"moved on":                   func(w *person.Waiting) { w.Turn = "t2" },
		"not the one this session":   func(w *person.Waiting) { w.Question = "Deploy prod?" },
	} {
		w := waits
		edit(&w)
		refused(t, m, w, time.Now(), want)
	}
	moved := waits
	moved.Me = "lap/claude.a1b2"
	mm := m
	mm.To = moved.Me // a node or the hub readdresses it to another machine
	refused(t, mm, moved, time.Now(), "another machine")
	if _, _, err := person.JudgeAnswer(m, waits, time.Now()); err != nil {
		t.Fatalf("a refusal elsewhere must not use the answer up: %v", err)
	}
}

func TestAnExpiredOrOverlongAnswerIsRefused(t *testing.T) {
	home(t)
	s := persontest.New(t)
	s.EnrolPasskey(t, "k")
	a := persontest.NewAnswer(waits, "air", "yes")
	m := answerMsg(s.AnswerBody(t, a, nil))
	refused(t, m, waits, time.Unix(a.Exp, 0), "expired")
	a.Exp = time.Now().Add(48 * time.Hour).Unix()
	refused(t, answerMsg(s.AnswerBody(t, a, nil)), waits, time.Now(), "longer")
}

func TestAPasskeyIsNeverAFingerprintKeyNorTheOtherWayRound(t *testing.T) {
	home(t)
	s := persontest.New(t)
	s.EnrolPasskey(t, "k")
	if ks, _ := person.Trusted(); len(ks) != 0 {
		t.Fatalf("a passkey is among the fingerprint keys: %+v", ks)
	}
	m := answerMsg(s.AnswerBody(t, persontest.NewAnswer(waits, "air", "yes"), nil))
	if v := person.Judge(m); v.Name != "" {
		t.Fatalf("an ordinary read took a passkey answer for the person's mark: %+v", v)
	}
	if _, err := person.Trust("mac", persontest.New(t).B64()); err != nil {
		t.Fatal(err)
	}
	if ks, _ := person.Passkeys(); len(ks) != 1 {
		t.Fatalf("%+v", ks)
	}
}

func TestPasskeyEnrolmentRefusesBadPagesAndSecondKeys(t *testing.T) {
	home(t)
	s := persontest.New(t)
	for _, bad := range []string{"http://hub.example", "https://hub.example/", "https://hub.example/x", "hub.example", "https://Hub.example", "https://u@hub.example", ""} {
		if _, err := person.CheckPasskey("k", s.B64(), bad); err == nil {
			t.Errorf("page %q was taken", bad)
		}
	}
	if _, err := person.CheckPasskey("k", s.B64(), "http://localhost:8099"); err != nil {
		t.Error(err)
	}
	s.EnrolPasskey(t, "k")
	k, _ := person.CheckPasskey("k", persontest.New(t).B64(), persontest.Origin)
	if person.TrustPasskey(k) == nil {
		t.Error("a second key took the name of the first")
	}
	if ok, err := person.UntrustPasskey("k"); !ok || err != nil {
		t.Error(ok, err)
	}
	if ks, _ := person.Passkeys(); len(ks) != 0 {
		t.Errorf("%+v", ks)
	}
}
