package persontest

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/url"
	"testing"
	"time"

	"github.com/baditaflorin/aivoicebus/internal/msg"
	"github.com/baditaflorin/aivoicebus/internal/person"
)

// PageMark is the mark the page of Origin makes with the passkey s for m with the body text, good from at until exp; edit, when
// given, changes the assertion first.
func (s *Signer) PageMark(t testing.TB, m msg.Message, text string, at, exp time.Time, edit func(*Assertion)) person.PageMark {
	t.Helper()
	u, _ := url.Parse(Origin)
	as := Assertion{Type: "webauthn.get", Origin: Origin, RPID: u.Hostname(), Flags: 0x05, Challenge: person.MessageChallenge(m, text, at.Unix(), exp.Unix())}
	if edit != nil {
		edit(&as)
	}
	k := person.PageMark{At: at.Unix(), Exp: exp.Unix()}
	k.ClientData, k.AuthData, k.Sig = s.assert(t, as)
	return k
}

// assert signs as the way a browser and its authenticator do.
func (s *Signer) assert(t testing.TB, as Assertion) (clientData, authData, sig []byte) {
	t.Helper()
	clientData, _ = json.Marshal(map[string]any{"type": as.Type, "challenge": base64.RawURLEncoding.EncodeToString(as.Challenge), "origin": as.Origin, "crossOrigin": as.CrossOrigin})
	rp, sum := sha256.Sum256([]byte(as.RPID)), sha256.Sum256(clientData)
	authData = append(rp[:], as.Flags, 0, 0, 0, 0)
	sig, err := s.Sign("passkey", append(append([]byte(nil), authData...), sum[:]...))
	if err != nil {
		t.Fatal(err)
	}
	return clientData, authData, sig
}
