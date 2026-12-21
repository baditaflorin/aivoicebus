package config

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ed25519"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
)

// A key that must not be usable by whatever process can read its file is kept sealed: the ed25519
// seed encrypted with a passphrase only the person knows (PBKDF2-SHA256, 600000 rounds, then
// AES-256-GCM). The approver key and the release signing key are both stored this way.

const (
	sealRounds    = 600000
	minSealRounds = 100000 // a file that asks for fewer is not one this program wrote
	MinPassphrase = 10
)

// ErrSealDamaged means the sealed key is not in a shape this release reads; ErrWrongPassphrase
// that it did not open with the passphrase given.
var (
	ErrSealDamaged     = errors.New("the sealed key is damaged")
	ErrWrongPassphrase = errors.New("wrong passphrase")
)

// SealedSeed is the stored form of a sealed key.
type SealedSeed struct {
	V      int    `json:"v"`
	Rounds int    `json:"rounds"`
	Salt   string `json:"salt"`
	Nonce  string `json:"nonce"`
	Sealed string `json:"sealed"` // the ed25519 seed, encrypted
	Pub    string `json:"pub"`    // the public key, readable without the passphrase
}

func sealAEAD(pass string, salt []byte, rounds int) (cipher.AEAD, error) {
	k, err := pbkdf2.Key(sha256.New, pass, salt, rounds, 32)
	if err != nil {
		return nil, err
	}
	b, err := aes.NewCipher(k)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(b)
}

// SealSeed encrypts seed with pass. purpose says what the key is for and is bound into the
// encryption, so a key sealed for one use does not open as another.
func SealSeed(seed []byte, pass, purpose string) (SealedSeed, error) {
	if len(pass) < MinPassphrase {
		return SealedSeed{}, fmt.Errorf("the passphrase is at least %d characters", MinPassphrase)
	}
	if len(seed) != ed25519.SeedSize {
		return SealedSeed{}, errors.New("not an ed25519 seed")
	}
	salt, nonce := make([]byte, 16), make([]byte, 12)
	if _, err := rand.Read(salt); err != nil {
		return SealedSeed{}, err
	}
	if _, err := rand.Read(nonce); err != nil {
		return SealedSeed{}, err
	}
	aead, err := sealAEAD(pass, salt, sealRounds)
	if err != nil {
		return SealedSeed{}, err
	}
	enc := base64.StdEncoding.EncodeToString
	pub := ed25519.NewKeyFromSeed(seed).Public().(ed25519.PublicKey)
	return SealedSeed{V: 1, Rounds: sealRounds, Salt: enc(salt), Nonce: enc(nonce), Sealed: enc(aead.Seal(nil, nonce, seed, []byte(purpose))), Pub: enc(pub)}, nil
}

// Public is the key's public half, read without the passphrase. Nothing vouches for it until Open.
func (j SealedSeed) Public() (ed25519.PublicKey, error) {
	pub, err := base64.StdEncoding.DecodeString(j.Pub)
	if err != nil || len(pub) != ed25519.PublicKeySize {
		return nil, ErrSealDamaged
	}
	return pub, nil
}

// Open decrypts the key with pass. A key whose public half is not the one the file names is
// damaged: that field is outside the encryption, and whoever reads it must be able to rely on it.
func (j SealedSeed) Open(pass, purpose string) (ed25519.PrivateKey, error) {
	dec := base64.StdEncoding.DecodeString
	salt, err1 := dec(j.Salt)
	nonce, err2 := dec(j.Nonce)
	sealed, err3 := dec(j.Sealed)
	if j.V != 1 || err1 != nil || err2 != nil || err3 != nil || len(nonce) != 12 || j.Rounds < minSealRounds {
		return nil, ErrSealDamaged
	}
	aead, err := sealAEAD(pass, salt, j.Rounds)
	if err != nil {
		return nil, err
	}
	seed, err := aead.Open(nil, nonce, sealed, []byte(purpose))
	if err != nil {
		return nil, ErrWrongPassphrase
	}
	if len(seed) != ed25519.SeedSize {
		return nil, ErrSealDamaged
	}
	priv := ed25519.NewKeyFromSeed(seed)
	if pub, err := j.Public(); err != nil || !bytes.Equal(pub, priv.Public().(ed25519.PublicKey)) {
		return nil, ErrSealDamaged
	}
	return priv, nil
}
