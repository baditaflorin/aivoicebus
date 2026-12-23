package client_test

import (
	"bytes"
	"crypto/ed25519"
	"testing"

	"github.com/baditaflorin/aivoicebus/internal/msg"
)

// A client with a key of its own signs with it, also when the id had to be drawn again: the signature covers the id.
func TestAKeyOfItsOwnSignsUnderAFreshIdToo(t *testing.T) {
	c, s := seeded(t, "00aa11bb22", nil)
	c.Key = ed25519.NewKeyFromSeed(bytes.Repeat([]byte{7}, ed25519.SeedSize))
	c = c.WithLane() // a client made from it keeps the key
	out, err := c.Send(msg.Message{ID: "00aa11bb22", From: "hub/answers", To: "air/codex.b", Body: "words"})
	if err != nil || out.ID == "00aa11bb22" {
		t.Fatalf("%+v %v", out, err)
	}
	if got := s.Thread(out.ID); len(got) != 1 {
		t.Fatalf("%+v", got)
	} else if signed, valid := got[0].VerifySig(); !signed || !valid || got[0].Box != "" {
		t.Errorf("signed %v, valid %v, box %q", signed, valid, got[0].Box)
	}
}
