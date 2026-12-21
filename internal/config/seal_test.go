package config

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/ed25519"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
)

// sealPass is joined at run time, like every credential-shaped value in the tests.
var sealPass = strings.Join([]string{"only", "the", "person", "knows", "this"}, " ")

func TestASealedSeedOpensWithItsPassphraseAndPurposeOnly(t *testing.T) {
	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	if _, err := SealSeed(priv.Seed(), sealPass[:MinPassphrase-1], "a purpose"); err == nil {
		t.Error("a passphrase under the minimum was accepted")
	}
	if _, err := SealSeed(priv.Seed()[:8], sealPass, "a purpose"); err == nil {
		t.Error("something that is not a seed was sealed")
	}
	j, err := SealSeed(priv.Seed(), sealPass, "a purpose")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(j)
	if strings.Contains(string(b), base64.StdEncoding.EncodeToString(priv.Seed())) {
		t.Fatal("the sealed form holds the seed")
	}
	if pub, err := j.Public(); err != nil || !pub.Equal(priv.Public()) {
		t.Errorf("the public half, read without the passphrase: %v", err)
	}
	if back, err := j.Open(sealPass, "a purpose"); err != nil || !back.Equal(priv) {
		t.Fatalf("open: %v", err)
	}
	if _, err := j.Open(sealPass+".", "a purpose"); !errors.Is(err, ErrWrongPassphrase) {
		t.Errorf("a wrong passphrase: %v", err)
	}
	if _, err := j.Open(sealPass, "another purpose"); !errors.Is(err, ErrWrongPassphrase) {
		t.Errorf("a key sealed for one purpose opened for another: %v", err)
	}
	again, _ := SealSeed(priv.Seed(), sealPass, "a purpose")
	if again.Salt == j.Salt || again.Nonce == j.Nonce || again.Sealed == j.Sealed {
		t.Error("two seals of one key share a salt, a nonce or the ciphertext")
	}
	for name, damage := range map[string]func(*SealedSeed){
		"few rounds":   func(d *SealedSeed) { d.Rounds = 1000 },
		"a version":    func(d *SealedSeed) { d.V = 2 },
		"a bad salt":   func(d *SealedSeed) { d.Salt = "*" },
		"a cut nonce":  func(d *SealedSeed) { d.Nonce = d.Nonce[:8] }, // would panic inside the cipher
		"another pub":  func(d *SealedSeed) { d.Pub = base64.StdEncoding.EncodeToString(make([]byte, ed25519.PublicKeySize)) },
		"no pub":       func(d *SealedSeed) { d.Pub = "" },
		"empty sealed": func(d *SealedSeed) { d.Sealed = "" },
	} {
		d := j
		damage(&d)
		if _, err := d.Open(sealPass, "a purpose"); err == nil {
			t.Errorf("%s: opened", name)
		}
	}
}

// The approver key moved onto the shared sealing code. A key file written before that, built here
// from the primitives alone, still opens, so no one has to make a new approver key.
func TestAnApproverKeyFromBeforeTheSharedSealStillOpens(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	salt, nonce := make([]byte, 16), make([]byte, 12)
	rand.Read(salt)
	rand.Read(nonce)
	k, err := pbkdf2.Key(sha256.New, sealPass, salt, 600000, 32)
	if err != nil {
		t.Fatal(err)
	}
	block, _ := aes.NewCipher(k)
	aead, _ := cipher.NewGCM(block)
	enc := base64.StdEncoding.EncodeToString
	old, _ := json.MarshalIndent(map[string]any{"v": 1, "rounds": 600000, "salt": enc(salt), "nonce": enc(nonce),
		"sealed": enc(aead.Seal(nil, nonce, priv.Seed(), []byte("aivoicebus approver v1"))), "pub": enc(pub)}, "", "  ")
	if err := os.MkdirAll(Dir(), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(ApproverPath(), append(old, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := ApproverPublic(); err != nil || !got.Equal(pub) {
		t.Errorf("public half: %v", err)
	}
	if back, err := OpenApprover(sealPass); err != nil || !back.Equal(priv) {
		t.Fatalf("the old file does not open: %v", err)
	}
	if _, err := OpenApprover(sealPass + "."); err == nil || err.Error() != "wrong passphrase" {
		t.Errorf("a wrong passphrase: %v", err)
	}
	// and a new one is written in the same shape, and opens
	os.Remove(ApproverPath())
	made, err := CreateApprover(sealPass)
	if err != nil {
		t.Fatal(err)
	}
	if back, err := OpenApprover(sealPass); err != nil || !made.Equal(back.Public()) {
		t.Fatalf("a new approver key: %v", err)
	}
	var j map[string]any
	b, _ := os.ReadFile(ApproverPath())
	if json.Unmarshal(b, &j) != nil || len(j) != 6 || j["v"] != float64(1) || j["rounds"] != float64(600000) {
		t.Errorf("the approver file changed shape: %s", b)
	}
}
