package release

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/baditaflorin/aivoicebus/internal/config"
)

// ErrNoTrustedKeys means the binary carries no public key, so no release can
// be verified.
var ErrNoTrustedKeys = errors.New("this build trusts no release signing key")

// ErrBadSignature means no trusted key signed these manifest bytes.
var ErrBadSignature = errors.New("manifest signature does not match any trusted key")

// ErrSealedAlready is what SealKeyFile says of a key file that is sealed already.
var ErrSealedAlready = errors.New("the signing key is sealed already")

// GenerateKey makes a new signing key pair.
func GenerateKey() (ed25519.PrivateKey, ed25519.PublicKey, error) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	return priv, pub, err
}

// EncodeKey is the text form of a public key.
func EncodeKey(pub ed25519.PublicKey) string { return base64.StdEncoding.EncodeToString(pub) }

// ParseKey decodes the text form of a public key.
func ParseKey(s string) (ed25519.PublicKey, error) {
	b, err := base64.StdEncoding.DecodeString(strings.TrimSpace(s))
	if err != nil || len(b) != ed25519.PublicKeySize {
		return nil, errors.New("not a base64 ed25519 public key")
	}
	return ed25519.PublicKey(b), nil
}

// sealPurpose is bound into a sealed signing key, so a key sealed for another use (the approver
// key has the same file format) never opens as one.
const sealPurpose = "aivoicebus release signing key v1"

// SavePrivateKey writes the key unsealed (its 32-byte seed, base64) to path with mode 0600. Any
// process running as the user can read such a file and sign with it: SaveSealedKey is the default,
// this is for a fork's CI and for tests. Like SaveSealedKey it refuses to overwrite: losing a
// signing key by accident is worse than an error.
func SavePrivateKey(path string, priv ed25519.PrivateKey) error {
	return writeNewKeyFile(path, base64.StdEncoding.EncodeToString(priv.Seed())+"\n")
}

// SaveSealedKey writes the key to path sealed with pass (config.SealSeed), mode 0600, never
// overwriting. The file is one line of JSON: whole, it is one of the values a send refuses.
func SaveSealedKey(path string, priv ed25519.PrivateKey, pass string) error {
	text, err := sealedText(priv, pass)
	if err != nil {
		return err
	}
	return writeNewKeyFile(path, text)
}

func sealedText(priv ed25519.PrivateKey, pass string) (string, error) {
	j, err := config.SealSeed(priv.Seed(), pass, sealPurpose)
	if err != nil {
		return "", err
	}
	b, err := json.Marshal(j)
	if err != nil {
		return "", err
	}
	return string(b) + "\n", nil
}

func writeNewKeyFile(path, text string) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, werr := f.WriteString(text)
	if cerr := f.Close(); werr == nil {
		werr = cerr
	}
	return werr
}

// PublicKeyPath is where the public half of the private key at keyPath is kept: the same name with
// .pub in place of .key (release-signing.key -> release-signing.pub), or .pub appended.
func PublicKeyPath(keyPath string) string {
	return strings.TrimSuffix(keyPath, ".key") + ".pub"
}

// SavePublicKey writes pub (base64, one line) to path, mode 0644: it is public, and the facts probe
// reads it to tell whether this machine holds a key the project's binaries trust.
func SavePublicKey(path string, pub ed25519.PublicKey) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(EncodeKey(pub)+"\n"), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// readKeyFile returns the contents of a signing key file. It insists the file is not readable by
// others, sealed or not.
func readKeyFile(path string) ([]byte, error) {
	fi, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if fi.Mode().Perm()&0o077 != 0 {
		return nil, fmt.Errorf("%s is readable by other users (mode %04o); chmod 600 it", path, fi.Mode().Perm())
	}
	return os.ReadFile(path)
}

// isSealed tells the two formats apart: a sealed file is JSON, a plain one base64.
func isSealed(b []byte) bool { return len(b) > 0 && b[0] == '{' }

func parsePlainKey(b []byte) (ed25519.PrivateKey, error) {
	seed, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(b)))
	if err != nil || len(seed) != ed25519.SeedSize {
		return nil, errors.New("not a aivoicebus signing key file")
	}
	return ed25519.NewKeyFromSeed(seed), nil
}

func openSealedKey(path string, b []byte, pass string) (ed25519.PrivateKey, error) {
	var j config.SealedSeed
	if err := json.Unmarshal(b, &j); err != nil || j.V != 1 {
		return nil, errors.New(path + " is not a sealed signing key this release reads")
	}
	priv, err := j.Open(pass, sealPurpose)
	if errors.Is(err, config.ErrSealDamaged) {
		return nil, errors.New(path + " is damaged, or is not a signing key")
	}
	return priv, err
}

// KeyFileSealed reports whether the signing key file at path is sealed with a passphrase. It
// reads the file's first byte and nothing else.
func KeyFileSealed(path string) (bool, error) {
	f, err := os.Open(path)
	if err != nil {
		return false, err
	}
	defer f.Close()
	var b [1]byte
	n, _ := f.Read(b[:])
	return isSealed(b[:n]), nil
}

// LoadPrivateKey reads a signing key file in either format. A sealed one is opened with the
// passphrase ask returns (ask is not called otherwise); a plain one, as every release before sealing
// wrote, still loads, and sealed is false so the caller can say how to seal it.
func LoadPrivateKey(path string, ask func() (string, error)) (priv ed25519.PrivateKey, sealed bool, err error) {
	b, err := readKeyFile(path)
	if err != nil {
		return nil, false, err
	}
	if !isSealed(b) {
		priv, err = parsePlainKey(b)
		return priv, false, err
	}
	if ask == nil {
		return nil, true, errors.New(path + " is sealed: its passphrase is needed")
	}
	pass, err := ask()
	if err != nil {
		return nil, true, err
	}
	priv, err = openSealedKey(path, b, pass)
	return priv, true, err
}

// SealKeyFile seals the plain signing key file at path with pass, in place. The sealed text is
// written beside it, read back and opened to the same key, and only then renamed over the
// original, so at no point is the key lost and no plain copy or backup is left by this program.
// (The blocks the old file occupied, and any backup made of it before, are beyond its reach.)
func SealKeyFile(path, pass string) (ed25519.PublicKey, error) {
	// a symlinked key is sealed where it lives: renaming over the link would leave the plain target
	if real, err := filepath.EvalSymlinks(path); err == nil {
		path = real
	}
	b, err := readKeyFile(path)
	if err != nil {
		return nil, err
	}
	if isSealed(b) {
		return nil, ErrSealedAlready
	}
	priv, err := parsePlainKey(b)
	if err != nil {
		return nil, err
	}
	text, err := sealedText(priv, pass)
	if err != nil {
		return nil, err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".sealing-*") // mode 0600
	if err != nil {
		return nil, err
	}
	defer os.Remove(tmp.Name()) // gone already after the rename; it never holds the plain key
	_, werr := tmp.WriteString(text)
	if serr := tmp.Sync(); werr == nil {
		werr = serr
	}
	if cerr := tmp.Close(); werr == nil {
		werr = cerr
	}
	if werr != nil {
		return nil, werr
	}
	written, err := os.ReadFile(tmp.Name())
	if err != nil {
		return nil, err
	}
	back, err := openSealedKey(tmp.Name(), written, pass)
	if err != nil || !back.Equal(priv) {
		return nil, errors.New("the sealed key did not open to the same key: nothing was changed")
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return nil, err
	}
	if d, err := os.Open(filepath.Dir(path)); err == nil { // so the rename outlives a crash
		_ = d.Sync()
		d.Close()
	}
	return priv.Public().(ed25519.PublicKey), nil
}

// Sign returns the base64 signature of manifest.
func Sign(manifest []byte, priv ed25519.PrivateKey) string {
	return base64.StdEncoding.EncodeToString(ed25519.Sign(priv, manifest))
}

// Verify checks that one of keys signed manifest. sig is the contents of
// manifest.sig. Several keys are accepted so a key can be rotated: ship a
// release, signed by the old key, whose binary also trusts the new one.
func Verify(manifest, sig []byte, keys []ed25519.PublicKey) error {
	_, err := verifyIndex(manifest, sig, keys)
	return err
}

// verifyIndex is Verify that also says which key signed.
func verifyIndex(manifest, sig []byte, keys []ed25519.PublicKey) (int, error) {
	if len(keys) == 0 {
		return -1, ErrNoTrustedKeys
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(sig)))
	if err != nil || len(raw) != ed25519.SignatureSize {
		return -1, ErrBadSignature
	}
	for i, k := range keys {
		if len(k) == ed25519.PublicKeySize && ed25519.Verify(k, manifest, raw) {
			return i, nil
		}
	}
	return -1, ErrBadSignature
}
