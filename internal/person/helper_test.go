package person

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func fakeHome(t *testing.T) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
}

func TestSetupBuildsTheEmbeddedSourceOnceAndOnlyOnAMac(t *testing.T) {
	fakeHome(t)
	oldOS, oldTools, oldCompile := goos, haveTools, compile
	t.Cleanup(func() { goos, haveTools, compile = oldOS, oldTools, oldCompile })

	goos = "linux"
	if _, _, err := Setup(); err == nil || !strings.Contains(err.Error(), "Secure Enclave") {
		t.Fatalf("setup on linux: %v", err)
	}
	goos = "darwin"
	haveTools = func() error { return errors.New("no tools") }
	if _, _, err := Setup(); err == nil || !strings.Contains(err.Error(), "developer tools") {
		t.Fatalf("setup without tools: %v", err)
	}
	haveTools = func() error { return nil }
	builds := 0
	compile = func(src, out string) ([]byte, error) {
		builds++
		b, err := os.ReadFile(src)
		if err != nil || !strings.Contains(string(b), "SecureEnclave") {
			t.Errorf("the compiler was not given the embedded source: %v", err)
		}
		return nil, os.WriteFile(out, []byte("binary"), 0o755)
	}
	p, built, err := Setup()
	if err != nil || !built || builds != 1 {
		t.Fatalf("first setup: %q %v %v %d", p, built, err, builds)
	}
	if fi, err := os.Stat(p); err != nil || fi.Mode().Perm() != 0o700 {
		t.Fatalf("helper file: %v %v", fi, err)
	}
	if _, built, err := Setup(); err != nil || built || builds != 1 {
		t.Fatalf("second setup rebuilt: %v %v %d", built, err, builds)
	}
	// a helper that others can write is not run
	if err := os.Chmod(p, 0o777); err != nil {
		t.Fatal(err)
	}
	if _, err := helperReady(); err == nil || !strings.Contains(err.Error(), "private executable") {
		t.Fatalf("a writable helper was accepted: %v", err)
	}
	// a helper of an older release is removed when this one is built
	old := filepath.Join(filepath.Dir(p), helperName+"-00000000")
	if err := os.WriteFile(old, []byte("old"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(p); err != nil {
		t.Fatal(err)
	}
	if _, built, err := Setup(); err != nil || !built {
		t.Fatalf("%v %v", built, err)
	}
	if _, err := os.Stat(old); err == nil {
		t.Error("the helper of an older release was left behind")
	}
	// a compiler failure says what the compiler said
	_ = os.Remove(p)
	compile = func(src, out string) ([]byte, error) { return []byte("error: boom"), errors.New("exit 1") }
	if _, _, err := Setup(); err == nil || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("%v", err)
	}
}

// The helper speaks a small protocol: the dialog text and the bytes to sign go in on stdin as two
// base64 lines, a DER signature comes out as base64.
func TestHelperSignerSpeaksTheProtocol(t *testing.T) {
	fakeHome(t)
	k, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	oldExec := execHelper
	t.Cleanup(func() { execHelper = oldExec })
	var gotArgs []string
	var gotStdin string
	execHelper = func(ctx context.Context, path, stdin string, args ...string) ([]byte, []byte, int, error) {
		gotArgs, gotStdin = args, stdin
		switch args[0] {
		case "pub":
			raw, _ := k.PublicKey.Bytes()
			return []byte(base64.StdEncoding.EncodeToString(raw) + "\n"), nil, 0, nil
		case "sign":
			lines := strings.Split(strings.TrimSpace(stdin), "\n")
			payload, _ := base64.StdEncoding.DecodeString(lines[1])
			sum := sha256.Sum256(payload)
			sig, _ := ecdsa.SignASN1(rand.Reader, k, sum[:])
			return []byte(base64.StdEncoding.EncodeToString(sig) + "\n"), nil, 0, nil
		}
		return nil, nil, 2, errors.New("unexpected")
	}
	h := helperSigner{helper: "/x/helper", key: "/x/person.key"}
	pub, err := h.Public()
	want, _ := k.PublicKey.Bytes()
	if err != nil || string(pub) != string(want) || gotArgs[0] != "pub" || gotArgs[1] != "/x/person.key" {
		t.Fatalf("public: %v %v", err, gotArgs)
	}
	payload := []byte("the bytes")
	sig, err := h.Sign("send to desk: hello", payload)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(gotStdin), "\n")
	reason, _ := base64.StdEncoding.DecodeString(lines[0])
	if len(lines) != 2 || string(reason) != "send to desk: hello" {
		t.Fatalf("stdin: %q", gotStdin)
	}
	pk, _, _ := ParsePublic(base64.StdEncoding.EncodeToString(want))
	if !Verify(pk, payload, sig) || Verify(pk, []byte("other"), sig) {
		t.Fatal("the signature does not verify, or verifies for other bytes")
	}
	// the reason never goes in argv, where `ps` would show it
	for _, a := range gotArgs {
		if strings.Contains(a, "hello") {
			t.Errorf("the text is in argv: %v", gotArgs)
		}
	}
}

func TestHelperSignerSaysWhyNothingWasSigned(t *testing.T) {
	oldExec := execHelper
	t.Cleanup(func() { execHelper = oldExec })
	h := helperSigner{helper: "/x/helper", key: "/x/person.key"}
	execHelper = func(ctx context.Context, path, stdin string, args ...string) ([]byte, []byte, int, error) {
		return nil, []byte("aivoicebus-touchid: not signed: Canceled by user.\n"), 3, errors.New("exit status 3")
	}
	if _, err := h.Sign("r", []byte("p")); err == nil || err.Error() != "not signed: Canceled by user." {
		t.Fatalf("%v", err)
	}
	execHelper = func(ctx context.Context, path, stdin string, args ...string) ([]byte, []byte, int, error) {
		return []byte("!!!not base64!!!\n"), nil, 0, nil
	}
	if _, err := h.Sign("r", []byte("p")); err == nil || !strings.Contains(err.Error(), "not a signature") {
		t.Fatalf("%v", err)
	}
}

func TestOpenAsksForAKeyBeforeAnythingElse(t *testing.T) {
	fakeHome(t)
	oldOS := goos
	t.Cleanup(func() { goos = oldOS })
	goos = "darwin"
	if _, err := Open(); err == nil || !strings.Contains(err.Error(), "person init") {
		t.Fatalf("%v", err)
	}
	restore := SetSigner(nil)
	restore()
}
