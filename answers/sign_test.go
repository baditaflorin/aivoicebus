package answers

import (
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"strings"
	"testing"
	"time"

	"github.com/baditaflorin/aivoicebus/internal/client"
	"github.com/baditaflorin/aivoicebus/internal/config"
	"github.com/baditaflorin/aivoicebus/internal/msg"
	"github.com/baditaflorin/aivoicebus/internal/person"
)

func key(b byte) string {
	return base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{b}, ed25519.SeedSize)) + "\n"
}

// first is what the relay sends a machine that asks whether questions are kept, as that machine reads it.
func (l *lab) first(t *testing.T) msg.Message {
	t.Helper()
	c, err := client.FromEnv()
	if err != nil {
		t.Fatal(err)
	}
	body, _ := person.Wire(person.WireHeld, person.Held{})
	me := "air/claude." + msg.NewID()
	if _, err := c.Send(msg.Message{ID: msg.NewID(), From: me, To: person.PageDefault, Body: body}); err != nil {
		t.Fatal(err)
	}
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(2 * time.Millisecond) {
		if ms, _ := c.Peek(me); len(ms) > 0 {
			return ms[0]
		}
	}
	t.Fatal("no answer")
	return msg.Message{}
}

func TestTheRelaySignsWithItsOwnMachineKey(t *testing.T) {
	l := newLab(t)
	if m := l.first(t); m.Verified != msg.VerifiedUnsigned {
		t.Fatalf("without a key: %q", m.Verified)
	}
	l.stop()
	k, err := ParseKey(key(7))
	if err != nil {
		t.Fatal(err)
	}
	l.o.Key = k
	l.start(t)
	m := l.first(t)
	if pub := base64.StdEncoding.EncodeToString(k.Public().(ed25519.PublicKey)); m.Verified != msg.VerifiedSigned || m.Key != pub {
		t.Fatalf("with a key: %q %q", m.Verified, m.Key)
	}
	if priv, _, _ := config.MachineKeys(); m.Key == base64.StdEncoding.EncodeToString(priv.Public().(ed25519.PublicKey)) {
		t.Error("it signed with the key of the account it runs in")
	}

	// From now on this machine takes no other word for it: not an unsigned one, not another key's.
	l.stop()
	l.o.Key = nil
	l.start(t)
	if m := l.first(t); m.Verified != msg.VerifiedMissing || msg.HoldReason(m) == "" {
		t.Errorf("unsigned after a signed one: %q", m.Verified)
	}
	l.stop()
	l.o.Key, _ = ParseKey(key(8))
	l.start(t)
	if m := l.first(t); m.Verified != msg.VerifiedChanged || msg.HoldReason(m) == "" {
		t.Errorf("another key: %q", m.Verified)
	}
}

func TestParseKeyRefusesWhatIsNotAKey(t *testing.T) {
	for _, s := range []string{"", "x", key(0), key(7)[:20], strings.Repeat("A", 88), "-----BEGIN PRIVATE KEY-----"} {
		if k, err := ParseKey(s); err == nil || k != nil {
			t.Errorf("%q was taken", s)
		}
	}
}
