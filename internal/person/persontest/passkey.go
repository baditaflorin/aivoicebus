package persontest

import (
	"crypto/ecdsa"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"net/url"
	"testing"
	"time"

	"github.com/baditaflorin/aivoicebus/internal/person"
)

// Origin is the page the software passkeys sign on.
const Origin = "https://answers.example"

// Assertion is what a browser and its authenticator put into one WebAuthn signature. Tests change one part at a time.
type Assertion struct {
	Type, Origin, RPID string
	CrossOrigin        bool
	Flags              byte
	Challenge          []byte
}

// EnrolPasskey enrols s on this machine as a passkey of Origin.
func (s *Signer) EnrolPasskey(t testing.TB, name string) {
	t.Helper()
	k, err := person.CheckPasskey(name, s.B64(), Origin)
	if err == nil {
		err = person.TrustPasskey(k)
	}
	if err != nil {
		t.Fatal(err)
	}
}

// Nonce is a fresh one.
func Nonce() string {
	var n [32]byte
	_, _ = rand.Read(n[:])
	return base64.RawURLEncoding.EncodeToString(n[:])
}

// Browser is a signed-in page: a temporary key and the passkey's word for it.
type Browser struct {
	Key    *Signer
	SignIn person.SignIn
}

// SignInFor signs a new browser in with the passkey s for ttl, with a hold as long; edit, when given, changes the
// assertion first.
func (s *Signer) SignInFor(t testing.TB, ttl time.Duration, edit func(*Assertion)) Browser {
	t.Helper()
	return s.HoldFor(t, ttl, ttl, edit)
}

// HoldFor is SignInFor with a hold of its own length.
func (s *Signer) HoldFor(t testing.TB, ttl, hold time.Duration, edit func(*Assertion)) Browser {
	t.Helper()
	b := Browser{Key: New(t)}
	in := person.SignIn{Nonce: Nonce(), Key: b.Key.B64(), Exp: time.Now().Add(ttl).Unix(), Hold: time.Now().Add(hold).Unix()}
	u, _ := url.Parse(Origin)
	as := Assertion{Type: "webauthn.get", Origin: Origin, RPID: u.Hostname(), Flags: 0x05, Challenge: in.Challenge()}
	if edit != nil {
		edit(&as)
	}
	in.ClientData, in.AuthData, in.Sig = s.assert(t, as)
	b.SignIn = in
	return b
}

// Answer is the browser's signed answer to q, good for a minute; edit, when given, changes it before it is signed.
func (b Browser) Answer(t testing.TB, q person.Question, edit func(*person.Answer), answers ...string) person.Answer {
	t.Helper()
	a := person.Answer{Nonce: Nonce(), Machine: q.Machine, Session: q.Session, Question: q.ID, Asked: q.Asked,
		Exp: time.Now().Add(time.Minute).Unix(), Answers: answers, SignIn: b.SignIn}
	if edit != nil {
		edit(&a)
	}
	sum := sha256.Sum256(a.SignedBytes())
	r, s, err := ecdsa.Sign(rand.Reader, b.Key.Key, sum[:])
	if err != nil {
		t.Fatal(err)
	}
	a.Sig = append(r.FillBytes(make([]byte, 32)), s.FillBytes(make([]byte, 32))...)
	return a
}

// Touch is a touched answer to q signed with the passkey s, good for a minute; edit, when given, changes it before the
// passkey signs, and change changes the assertion.
func (s *Signer) Touch(t testing.TB, q person.Question, edit func(*person.Touched), change func(*Assertion), answers ...string) person.Touched {
	t.Helper()
	a := person.Touched{Nonce: Nonce(), Machine: q.Machine, Session: q.Session, Question: q.ID, Exp: time.Now().Add(time.Minute).Unix(), Answers: answers}
	if edit != nil {
		edit(&a)
	}
	u, _ := url.Parse(Origin)
	as := Assertion{Type: "webauthn.get", Origin: Origin, RPID: u.Hostname(), Flags: 0x05, Challenge: a.Challenge(q.Asked)}
	if change != nil {
		change(&as)
	}
	a.ClientData, a.AuthData, a.Sig = s.assert(t, as)
	return a
}
