package persontest

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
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
	if err != nil {
		t.Fatal(err)
	}
	if err := person.TrustPasskey(k); err != nil {
		t.Fatal(err)
	}
}

// NewAnswer is an answer to w that is good for an hour.
func NewAnswer(w person.Waiting, machine, text string) person.Answer {
	var n [32]byte
	_, _ = rand.Read(n[:])
	return person.Answer{Nonce: base64.RawURLEncoding.EncodeToString(n[:]), Machine: machine, Session: w.Session, Turn: w.Turn,
		Question: w.Question, Exp: time.Now().Add(time.Hour).Unix(), Text: text}
}

// AnswerBody signs a as a browser on Origin does; edit, when given, changes the assertion before it is signed.
func (s *Signer) AnswerBody(t testing.TB, a person.Answer, edit func(*Assertion)) string {
	t.Helper()
	u, _ := url.Parse(Origin)
	as := Assertion{Type: "webauthn.get", Origin: Origin, RPID: u.Hostname(), Flags: 0x05, Challenge: a.Challenge()}
	if edit != nil {
		edit(&as)
	}
	cd, _ := json.Marshal(map[string]any{"type": as.Type, "challenge": base64.RawURLEncoding.EncodeToString(as.Challenge), "origin": as.Origin, "crossOrigin": as.CrossOrigin})
	rp, sum := sha256.Sum256([]byte(as.RPID)), sha256.Sum256(cd)
	ad := append(rp[:], as.Flags, 0, 0, 0, 0)
	sig, err := s.Sign("passkey", append(append([]byte(nil), ad...), sum[:]...))
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := s.Public()
	body, err := person.AnswerBody(a, person.KeyID(raw), cd, ad, sig)
	if err != nil {
		t.Fatal(err)
	}
	return body
}
