// Package persontest is a software stand-in for the Secure Enclave key, for tests only: it signs
// the way the helper does (ECDSA P-256 over the SHA-256 of the payload, ASN.1 DER) with a key that is
// anywhere but a chip, and records what the dialog would have said.
package persontest

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"sync"
	"testing"
	"time"

	"github.com/baditaflorin/aivoicebus/internal/msg"
	"github.com/baditaflorin/aivoicebus/internal/person"
)

// Signer is a person.Signer with a software key.
type Signer struct {
	Key *ecdsa.PrivateKey

	mu      sync.Mutex
	reasons []string
	// Err, when set, is what Sign returns: the person did not touch the sensor.
	Err error
}

// New makes a signer with a fresh key.
func New(t testing.TB) *Signer {
	t.Helper()
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return &Signer{Key: k}
}

// Public is the 65-byte uncompressed point.
func (s *Signer) Public() ([]byte, error) { return s.Key.PublicKey.Bytes() }

// B64 is Public as `person show` prints it.
func (s *Signer) B64() string {
	raw, _ := s.Public()
	return base64.StdEncoding.EncodeToString(raw)
}

// Sign records the reason and signs.
func (s *Signer) Sign(reason string, payload []byte) ([]byte, error) {
	s.mu.Lock()
	s.reasons = append(s.reasons, reason)
	err := s.Err
	s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(payload)
	return ecdsa.SignASN1(rand.Reader, s.Key, sum[:])
}

// Reasons are the dialog texts of the signatures asked for so far.
func (s *Signer) Reasons() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.reasons...)
}

// Body is text with a valid mark by s for message m (whose ID, From, To, Re, Kind and Prio are set).
func (s *Signer) Body(t testing.TB, m msg.Message, text string) string {
	t.Helper()
	raw, _ := s.Public()
	at := time.Now().Unix()
	sig, err := s.Sign("test", person.Payload(m, text, at))
	if err != nil {
		t.Fatal(err)
	}
	return person.Attach(text, person.Mark(person.KeyID(raw), at, sig))
}
