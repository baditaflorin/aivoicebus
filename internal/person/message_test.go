package person_test

import (
	"encoding/base64"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/baditaflorin/aivoicebus/internal/config"
	"github.com/baditaflorin/aivoicebus/internal/msg"
	"github.com/baditaflorin/aivoicebus/internal/person"
	"github.com/baditaflorin/aivoicebus/internal/person/persontest"
)

const words = "Roll the search service,\nthen tell me what changed. Știi?"

// sent is a message as this machine reads it from a node, before it is given a mark.
func sent() msg.Message {
	return msg.Message{ID: "3f2a9c01de", Thread: "3f2a9c01de", From: person.SenderDefault, To: "air/claude.a1b2", Kind: msg.KindTask, Prio: msg.PrioAsk,
		At: time.Now(), Verified: msg.VerifiedSigned}
}

func withMark(t *testing.T, m msg.Message, text string, k person.PageMark) msg.Message {
	t.Helper()
	line, err := k.Line()
	if err != nil {
		t.Fatal(err)
	}
	m.Body = person.Attach(text, line)
	return m
}

func signedMessage(t *testing.T, k *persontest.Signer) msg.Message {
	t.Helper()
	m, now := sent(), time.Now()
	return withMark(t, m, words, k.PageMark(t, m, words, now, now.Add(time.Hour), nil))
}

func TestAMessageSignedOnThePageIsThePersons(t *testing.T) {
	m := signedMessage(t, enrolled(t))
	for range 3 { // reading it again is not using it twice
		if v := person.Judge(m); v.Name != "test-key" || v.Bad != "" || v.Text != words || v.By != person.ByPasskey || v.Over {
			t.Fatalf("%+v", v)
		}
	}
}

// A node in the middle: everything a reader is shown is covered.
func TestAChangedMessageIsNotThePersons(t *testing.T) {
	k := enrolled(t)
	for name, edit := range map[string]func(*msg.Message){
		"text":            func(m *msg.Message) { m.Body = strings.Replace(m.Body, "search", "billing", 1) },
		"a line added":    func(m *msg.Message) { m.Body = "Delete the old table.\n" + m.Body },
		"a blank added":   func(m *msg.Message) { m.Body = strings.Replace(m.Body, "\n[", " \n[", 1) },
		"sender":          func(m *msg.Message) { m.From = "hub/other" },
		"target":          func(m *msg.Message) { m.To = "all" },
		"another session": func(m *msg.Message) { m.To = "air/claude.ffff" },
		"id":              func(m *msg.Message) { m.ID = "ffffffffff" },
		"thread":          func(m *msg.Message) { m.Thread = "ffffffffff" },
		"reply-to":        func(m *msg.Message) { m.Re = "ffffffffff" },
		"kind":            func(m *msg.Message) { m.Kind = "" },
		"priority":        func(m *msg.Message) { m.Prio = msg.PrioUrgent },
	} {
		m := signedMessage(t, k)
		edit(&m)
		if v := person.Judge(m); v.Name != "" || !strings.Contains(v.Bad, "signed for something else") {
			t.Errorf("%s: %+v", name, v)
		}
	}
	if v := person.Judge(signedMessage(t, k)); v.Name == "" {
		t.Errorf("the real one still counts: %+v", v)
	}
}

func TestAForgedMarkIsNotThePersons(t *testing.T) {
	k, now := enrolled(t), time.Now()
	thief := persontest.New(t)
	mark := func(s *persontest.Signer, at, exp time.Time, edit func(*persontest.Assertion)) func() msg.Message {
		return func() msg.Message { m := sent(); return withMark(t, m, words, s.PageMark(t, m, words, at, exp, edit)) }
	}
	hour := now.Add(time.Hour)
	with := func(edit func(*person.PageMark)) func() msg.Message {
		return func() msg.Message {
			m := sent()
			p := k.PageMark(t, m, words, now, hour, nil)
			edit(&p)
			return withMark(t, m, words, p)
		}
	}
	for name, c := range map[string]struct {
		m    func() msg.Message
		want string
	}{
		"another passkey":    {mark(thief, now, hour, nil), "not enrolled on this machine"},
		"another page":       {mark(k, now, hour, func(a *persontest.Assertion) { a.Origin = "https://evil.example" }), "another page"},
		"another site":       {mark(k, now, hour, func(a *persontest.Assertion) { a.RPID = "evil.example" }), "another site"},
		"in a frame":         {mark(k, now, hour, func(a *persontest.Assertion) { a.CrossOrigin = true }), "another page"},
		"no finger":          {mark(k, now, hour, func(a *persontest.Assertion) { a.Flags = 1 }), "without the person"},
		"an enrolment":       {mark(k, now, hour, func(a *persontest.Assertion) { a.Type = "webauthn.create" }), "not a signature"},
		"too long a life":    {mark(k, now, now.Add(person.MessageTTL+time.Minute), nil), "longer than"},
		"no life":            {mark(k, now, now, nil), "longer than"},
		"from the future":    {mark(k, now.Add(time.Hour), now.Add(2*time.Hour), nil), "in the future"},
		"expired":            {mark(k, now.Add(-2*time.Hour), now.Add(-time.Hour), nil), "had expired"},
		"its expiry moved":   {with(func(p *person.PageMark) { p.Exp += 60 }), "something else"},
		"its date moved":     {with(func(p *person.PageMark) { p.At -= 60 }), "something else"},
		"no signature":       {with(func(p *person.PageMark) { p.Sig = nil }), "not enrolled on this machine"},
		"no client data":     {with(func(p *person.PageMark) { p.ClientData = nil }), "malformed"},
		"unsigned message":   {func() msg.Message { m := signedMessage(t, k); m.Verified = msg.VerifiedUnsigned; return m }, "not signed by a machine"},
		"a machine's forged": {func() msg.Message { m := signedMessage(t, k); m.Verified = msg.VerifiedChanged; return m }, "not signed by a machine"},
		"malformed": {func() msg.Message {
			m := sent()
			m.Body = words + "\n[person passkey v1 " + base64.RawURLEncoding.EncodeToString([]byte(`{"at":1,"more":2}`)) + "]"
			return m
		}, "malformed"},
	} {
		if v := person.Judge(c.m()); v.Name != "" || !strings.Contains(v.Bad, c.want) || !v.Marked || v.Unchecked {
			t.Errorf("%s: %+v", name, v)
		}
	}
	if b, _ := os.ReadFile(config.Dir() + "/person-messages-seen"); len(b) > 0 {
		t.Errorf("a refused message was recorded as used: %s", b)
	}
}

// None of the person's three signatures can be used as another.
func TestSignaturesOfOneKindDoNotCountAsAnother(t *testing.T) {
	k, now := enrolled(t), time.Now()
	in := k.SignInFor(t, 20*time.Minute, nil).SignIn
	m := sent()
	if v := person.Judge(withMark(t, m, words, person.PageMark{At: now.Unix(), Exp: in.Exp, ClientData: in.ClientData, AuthData: in.AuthData, Sig: in.Sig})); v.Name != "" {
		t.Errorf("a sign-in passed for a message: %+v", v)
	}
	p := k.PageMark(t, m, words, now, now.Add(10*time.Minute), nil)
	in.Exp, in.Hold, in.ClientData, in.AuthData, in.Sig = p.Exp, p.Exp, p.ClientData, p.AuthData, p.Sig
	if _, err := person.JudgeSignIn(in, now); err == nil {
		t.Error("a message passed for a sign-in")
	}
	// The same key enrolled for both: a fingerprint mark by a passkey, and the reverse.
	fm := m
	fm.Body = k.Body(t, m, words)
	if v := person.Judge(fm); v.Name != "" {
		t.Errorf("a passkey is no fingerprint key: %+v", v)
	}
	if _, err := person.Trust("mac", k.B64()); err != nil {
		t.Fatal(err)
	}
	if v := person.Judge(fm); v.By != person.ByFingerprint || v.Name != "mac" {
		t.Errorf("a fingerprint mark is still one: %+v", v)
	}
}

func TestAMessageCountsOnce(t *testing.T) {
	k := enrolled(t)
	m := signedMessage(t, k)
	other := m // another node's copy of the same posting, its clock a little off
	other.At = m.At.Add(-5 * time.Second)
	again := m // posted again, byte for byte
	again.At = m.At.Add(10 * time.Minute)
	if v := person.Judge(m); v.Name == "" {
		t.Fatalf("%+v", v)
	}
	if v := person.Judge(other); v.Name == "" {
		t.Errorf("the same posting on another node: %+v", v)
	}
	if v := person.Judge(again); v.Name != "" || !strings.Contains(v.Bad, "used already") {
		t.Errorf("a replay: %+v", v)
	}
}

func TestAnOldMessageStillReadsAsThePersonsButIsOver(t *testing.T) {
	k := enrolled(t)
	m := signedMessage(t, k)
	clock := time.Now()
	person.SetNow(t, func() time.Time { return clock })
	late := m
	late.ID, late.Thread = "0000000001", "0000000001"
	late = withMark(t, late, words, k.PageMark(t, late, words, clock, clock.Add(time.Hour), nil))
	if v := person.Judge(m); v.Name == "" || v.Over {
		t.Fatalf("%+v", v)
	}
	clock = clock.Add(2 * time.Hour)
	if v := person.Judge(m); v.Name == "" || !v.Over {
		t.Errorf("taken in time, read again later: %+v", v)
	}
	if v := person.Judge(late); v.Name != "" || !strings.Contains(v.Bad, "had expired") {
		t.Errorf("first read too late: %+v", v)
	}
	// Forgotten in the end, and then it is refused, never taken anew.
	clock = clock.Add(40 * 24 * time.Hour)
	if v := person.Judge(signedAt(t, k, clock)); v.Name == "" {
		t.Fatalf("%+v", v)
	}
	if v := person.Judge(m); v.Name != "" {
		t.Errorf("after a month: %+v", v)
	}
}

func signedAt(t *testing.T, k *persontest.Signer, at time.Time) msg.Message {
	m := sent()
	m.ID, m.Thread, m.At = "0000000002", "0000000002", at
	return withMark(t, m, words, k.PageMark(t, m, words, at, at.Add(time.Hour), nil))
}

func TestWhatCannotBeRecordedIsNotTaken(t *testing.T) {
	m := signedMessage(t, enrolled(t))
	if err := os.Mkdir(config.Dir()+"/person-messages-seen", 0o700); err != nil {
		t.Fatal(err)
	}
	if v := person.Judge(m); v.Name != "" || !strings.Contains(v.Bad, "cannot record") {
		t.Fatalf("%+v", v)
	}
}

func TestAMachineWithNoPasskeyCannotTell(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	m := signedMessage(t, persontest.New(t))
	if v := person.Judge(m); v.Name != "" || !v.Unchecked || v.Text != words {
		t.Fatalf("%+v", v)
	}
}

// The page signs with JavaScript: this value is pinned in its tests too.
func TestTheSignedMessageIsTheOneThePageSigns(t *testing.T) {
	m := msg.Message{ID: "3f2a9c01de", From: "hub/human", To: "air/claude.a1b2", Thread: "3f2a9c01de", Kind: "task", Prio: "ask"}
	if got := base64.RawURLEncoding.EncodeToString(person.MessageChallenge(m, "Știi?\nda", 1800000000, 1800003600)); got != messageVector {
		t.Errorf("message challenge %s", got)
	}
}

const messageVector = "VYrGikt5fnk8GreRBZTbeRuDYKz5AqiLxAlNRavUDyM"
