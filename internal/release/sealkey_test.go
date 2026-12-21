package release

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/baditaflorin/aivoicebus/internal/config"
)

// testPass is joined at run time, like every credential-shaped value in the tests.
var testPass = strings.Join([]string{"a", "test", "phrase", "nobody", "uses"}, " ")

func answer(pass string, asked *int) func() (string, error) {
	return func() (string, error) { *asked++; return pass, nil }
}

// A sealed signing key file does not hold the seed in any form a reader can use: it opens only
// with the passphrase, and what a process that reads the file gets signs nothing.
func TestASealedKeyFileOpensOnlyWithThePassphrase(t *testing.T) {
	priv, pub := newKey(t)
	path := filepath.Join(t.TempDir(), "key")
	if err := SaveSealedKey(path, priv, "too short"); err == nil {
		t.Fatal("a passphrase shorter than the minimum sealed a key")
	}
	if _, err := os.Stat(path); err == nil {
		t.Fatal("a refused passphrase left a key file behind")
	}
	if err := SaveSealedKey(path, priv, testPass); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(path)
	if fi, _ := os.Stat(path); fi.Mode().Perm() != 0o600 {
		t.Errorf("key file mode %04o", fi.Mode().Perm())
	}
	if strings.Contains(string(b), base64.StdEncoding.EncodeToString(priv.Seed())) || strings.Count(string(b), "\n") != 1 || !strings.HasSuffix(string(b), "}\n") {
		t.Fatalf("the sealed file holds the seed, or is not one line of JSON (the shape a send refuses whole)")
	}
	if err := SaveSealedKey(path, priv, testPass); err == nil {
		t.Error("an existing key file must not be overwritten")
	}
	if sealed, err := KeyFileSealed(path); err != nil || !sealed {
		t.Errorf("KeyFileSealed: %v %v", sealed, err)
	}

	asked := 0
	back, sealed, err := LoadPrivateKey(path, answer(testPass, &asked))
	if err != nil || !sealed || asked != 1 || !back.Equal(priv) {
		t.Fatalf("the right passphrase: %v (sealed %v, asked %d)", err, sealed, asked)
	}
	if sig := Sign([]byte("manifest"), back); Verify([]byte("manifest"), []byte(sig), []ed25519.PublicKey{pub}) != nil {
		t.Error("the opened key does not sign as the original")
	}
	if _, _, err := LoadPrivateKey(path, answer(testPass+"!", &asked)); !errors.Is(err, config.ErrWrongPassphrase) {
		t.Errorf("a wrong passphrase: %v", err)
	}
	if _, sealed, err := LoadPrivateKey(path, nil); err == nil || !sealed {
		t.Errorf("no way to ask: %v", err)
	}
	if _, _, err := LoadPrivateKey(path, func() (string, error) { return "", errors.New("no terminal") }); err == nil || err.Error() != "no terminal" {
		t.Errorf("the reason nobody could be asked is lost: %v", err)
	}
	os.Chmod(path, 0o644)
	if _, _, err := LoadPrivateKey(path, answer(testPass, &asked)); err == nil || !strings.Contains(err.Error(), "readable by other users") {
		t.Errorf("a world-readable sealed key must be refused too, got %v", err)
	}
}

// The approver key has the same file format. One sealed for that use, or a file whose public half
// was swapped, is not a signing key, whatever passphrase is typed.
func TestASealedFileOfAnotherKindIsNotASigningKey(t *testing.T) {
	priv, _ := newKey(t)
	other, otherPub := newKey(t)
	write := func(j config.SealedSeed) string {
		path := filepath.Join(t.TempDir(), "key")
		b, _ := json.Marshal(j)
		os.WriteFile(path, b, 0o600)
		return path
	}
	asked := 0
	foreign, err := config.SealSeed(priv.Seed(), testPass, "some other purpose")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := LoadPrivateKey(write(foreign), answer(testPass, &asked)); err == nil {
		t.Error("a key sealed for another purpose opened as a signing key")
	}
	swapped, _ := config.SealSeed(other.Seed(), testPass, sealPurpose)
	swapped.Pub = base64.StdEncoding.EncodeToString(priv.Public().(ed25519.PublicKey))
	if _, _, err := LoadPrivateKey(write(swapped), answer(testPass, &asked)); err == nil || !strings.Contains(err.Error(), "damaged") {
		t.Errorf("a file that names another public key than it holds (%s): %v", Fingerprint(otherPub), err)
	}
	junk := filepath.Join(t.TempDir(), "key")
	os.WriteFile(junk, []byte("{not json\n"), 0o600)
	if _, _, err := LoadPrivateKey(junk, answer(testPass, &asked)); err == nil || !strings.Contains(err.Error(), "not a sealed signing key") {
		t.Errorf("junk: %v", err)
	}
}

// seal-key's work: the plain file becomes a sealed one that opens to the same key, in place, with
// no plain copy, backup or temporary file left beside it. A failure changes nothing.
func TestSealKeyFileSealsInPlaceAndLeavesNoPlainCopy(t *testing.T) {
	priv, pub := newKey(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "release-signing.key")
	if err := SavePrivateKey(path, priv); err != nil {
		t.Fatal(err)
	}
	plain, _ := os.ReadFile(path)
	if sealed, err := KeyFileSealed(path); err != nil || sealed {
		t.Fatalf("a plain key reads as sealed: %v %v", sealed, err)
	}
	if _, err := SealKeyFile(path, "too short"); err == nil {
		t.Fatal("a short passphrase sealed the key")
	}
	if b, _ := os.ReadFile(path); string(b) != string(plain) {
		t.Fatal("a refused passphrase changed the key file")
	}

	got, err := SealKeyFile(path, testPass)
	if err != nil || !got.Equal(pub) {
		t.Fatalf("seal: %v", err)
	}
	ents, _ := os.ReadDir(dir)
	for _, e := range ents {
		b, _ := os.ReadFile(filepath.Join(dir, e.Name()))
		if e.Name() != "release-signing.key" || strings.Contains(string(b), strings.TrimSpace(string(plain))) {
			t.Errorf("%s is left in the directory, or still holds the plain seed", e.Name())
		}
	}
	if fi, _ := os.Stat(path); fi.Mode().Perm() != 0o600 {
		t.Errorf("sealed key file mode %04o", fi.Mode().Perm())
	}
	asked := 0
	back, sealed, err := LoadPrivateKey(path, answer(testPass, &asked))
	if err != nil || !sealed || !back.Equal(priv) {
		t.Fatalf("the sealed file does not open to the same key: %v", err)
	}
	if _, err := SealKeyFile(path, testPass); !errors.Is(err, ErrSealedAlready) {
		t.Errorf("sealing twice: %v", err)
	}

	// a key that is a link (kept in another directory) is sealed where it lives; the link stays
	real := filepath.Join(t.TempDir(), "kept-elsewhere")
	SavePrivateKey(real, priv)
	link := filepath.Join(dir, "linked.key")
	if err := os.Symlink(real, link); err != nil {
		t.Skip("no symlinks here")
	}
	if _, err := SealKeyFile(link, testPass); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Lstat(link); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Error("the link was replaced by a file, which leaves the plain key where it pointed")
	}
	if sealed, _ := KeyFileSealed(real); !sealed {
		t.Error("the file the link points to is still plain")
	}
	if _, err := SealKeyFile(filepath.Join(dir, "missing"), testPass); err == nil {
		t.Error("no file, no error")
	}
}
