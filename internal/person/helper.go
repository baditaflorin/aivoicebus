package person

import (
	"bytes"
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/baditaflorin/aivoicebus/internal/config"
)

// The key is made and used by a small Swift program (helper/touchid.swift): the Secure Enclave is
// reached through CryptoKit, which a static Go binary cannot call. Like the trackpad helper, its
// source is embedded here and built on the Mac that needs it (`person init`), with the developer tools
// that are installed already; nothing is downloaded.

//go:embed helper/touchid.swift
var helperSource []byte

const (
	helperName = "aivoicebus-touchid"
	keyFile    = "person.key" // the Secure Enclave blob: useless on any other Mac
	// SignWait is how long a signature waits for the person's finger before it gives up.
	SignWait = 90 * time.Second
)

// Signer makes the person's signatures. The real one asks the Secure Enclave, which asks for the
// fingerprint; tests use a software key.
type Signer interface {
	// Public is the 65-byte uncompressed P-256 point of the key.
	Public() ([]byte, error)
	// Sign asks the person to touch the sensor, with reason in the dialog, and returns the ASN.1 DER
	// ECDSA signature over payload.
	Sign(reason string, payload []byte) ([]byte, error)
}

// Seams for tests: the platform, the developer-tools probe, the compiler, how the helper runs.
var (
	goos      = runtime.GOOS
	haveTools = func() error { return exec.Command("xcode-select", "-p").Run() }
	compile   = func(src, out string) ([]byte, error) {
		return exec.Command("swiftc", "-O", src, "-o", out).CombinedOutput()
	}
	execHelper = func(ctx context.Context, path string, stdin string, args ...string) (stdout, stderr []byte, code int, err error) {
		cmd := exec.CommandContext(ctx, path, args...)
		cmd.Stdin = strings.NewReader(stdin)
		var o, e bytes.Buffer
		cmd.Stdout, cmd.Stderr = &o, &e
		err = cmd.Run()
		code = 0
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			code = ee.ExitCode()
		}
		return o.Bytes(), e.Bytes(), code, err
	}
)

var (
	signerMu   sync.Mutex
	testSigner Signer
)

// SetSigner makes Open return s until the returned function is called. For tests.
func SetSigner(s Signer) (restore func()) {
	signerMu.Lock()
	defer signerMu.Unlock()
	old := testSigner
	testSigner = s
	return func() {
		signerMu.Lock()
		defer signerMu.Unlock()
		testSigner = old
	}
}

// Supported says whether this machine can hold the key at all.
func Supported() error {
	if goos != "darwin" {
		return fmt.Errorf("the fingerprint key lives in a Mac's Secure Enclave (this is %s): enrol the key of a Mac here with `aivoicebus person trust` to read its messages, but it cannot sign from here", goos)
	}
	return nil
}

// KeyPath is where this Mac's key blob lives.
func KeyPath() string {
	if d := config.Dir(); d != "" {
		return filepath.Join(d, keyFile)
	}
	return ""
}

// HasKey reports whether this machine has made its fingerprint key.
func HasKey() bool {
	p := KeyPath()
	if p == "" {
		return false
	}
	fi, err := os.Lstat(p)
	return err == nil && fi.Mode().IsRegular()
}

// HelperFile is where the helper of this release lives under the config directory dir: its name carries
// a hash of the source, so a release with a changed helper builds its own and never runs an old one.
func HelperFile(dir string) string {
	sum := sha256.Sum256(helperSource)
	return filepath.Join(dir, "bin", helperName+"-"+hex.EncodeToString(sum[:4]))
}

func helperPath() string {
	if d := config.Dir(); d != "" {
		return HelperFile(d)
	}
	return ""
}

// helperReady returns the helper's path when it is built and is the person's own, not writable by others.
func helperReady() (string, error) {
	p := helperPath()
	if p == "" {
		return "", errors.New("no home directory to keep the helper in")
	}
	fi, err := os.Lstat(p)
	switch {
	case err != nil:
		return "", errors.New("the fingerprint helper is not built yet: run `aivoicebus person init`")
	case !fi.Mode().IsRegular() || fi.Mode().Perm()&0o022 != 0 || fi.Mode().Perm()&0o100 == 0:
		return "", fmt.Errorf("%s is not a private executable file; remove it and run `aivoicebus person init`", p)
	}
	return p, nil
}

// Setup builds the helper from its embedded source unless this release's is there, and says which.
func Setup() (path string, built bool, err error) {
	if err := Supported(); err != nil {
		return "", false, err
	}
	if p, err := helperReady(); err == nil {
		return p, false, nil
	}
	target := helperPath()
	if target == "" {
		return "", false, errors.New("no home directory to keep the helper in")
	}
	if haveTools() != nil {
		return "", false, errors.New("building the fingerprint helper needs the Mac's developer tools (Xcode, or run `xcode-select --install`); nothing else is needed")
	}
	dir := filepath.Dir(target)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", false, err
	}
	src, err := os.CreateTemp(dir, ".touchid-*.swift")
	if err != nil {
		return "", false, err
	}
	defer os.Remove(src.Name())
	if _, err := src.Write(helperSource); err != nil {
		src.Close()
		return "", false, err
	}
	if err := src.Close(); err != nil {
		return "", false, err
	}
	tmp := target + ".build"
	defer os.Remove(tmp)
	if out, err := compile(src.Name(), tmp); err != nil {
		return "", false, fmt.Errorf("the Swift compiler failed: %s", strings.TrimSpace(string(out)))
	}
	if err := os.Chmod(tmp, 0o700); err != nil {
		return "", false, err
	}
	if err := os.Rename(tmp, target); err != nil {
		return "", false, err
	}
	if old, _ := filepath.Glob(filepath.Join(dir, helperName+"-*")); len(old) > 0 { // helpers of earlier releases
		for _, o := range old {
			if o != target {
				_ = os.Remove(o)
			}
		}
	}
	return target, true, nil
}

// helperSigner is the real Signer: the helper and this Mac's key blob.
type helperSigner struct{ helper, key string }

func (h helperSigner) run(ctx context.Context, stdin string, args ...string) (string, error) {
	out, errOut, code, err := execHelper(ctx, h.helper, stdin, args...)
	if err != nil {
		msg := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(string(errOut)), helperName+": "))
		switch {
		case ctx.Err() == context.DeadlineExceeded:
			return "", errors.New("nobody touched the sensor in time: nothing was signed")
		case code == 3:
			return "", errors.New(msg)
		case msg != "":
			return "", errors.New(msg)
		}
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

func (h helperSigner) Public() ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	out, err := h.run(ctx, "", "pub", h.key)
	if err != nil {
		return nil, err
	}
	_, raw, err := ParsePublic(out)
	return raw, err
}

func (h helperSigner) Sign(reason string, payload []byte) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), SignWait)
	defer cancel()
	in := base64.StdEncoding.EncodeToString([]byte(reason)) + "\n" + base64.StdEncoding.EncodeToString(payload) + "\n"
	out, err := h.run(ctx, in, "sign", h.key)
	if err != nil {
		return nil, err
	}
	sig, err := base64.StdEncoding.DecodeString(out)
	if err != nil || len(sig) == 0 {
		return nil, errors.New("the helper returned something that is not a signature")
	}
	return sig, nil
}

// Open is the signer for this Mac's key (HasKey must be true), or the one tests set.
func Open() (Signer, error) {
	signerMu.Lock()
	s := testSigner
	signerMu.Unlock()
	if s != nil {
		return s, nil
	}
	if err := Supported(); err != nil {
		return nil, err
	}
	if !HasKey() {
		return nil, errors.New("this Mac has no fingerprint key yet: run `aivoicebus person init`")
	}
	p, err := helperReady()
	if err != nil {
		return nil, err
	}
	return helperSigner{helper: p, key: KeyPath()}, nil
}

// Check asks the helper whether this Mac can use a fingerprint key at all ("ok" or the reason).
func Check() error {
	if err := Supported(); err != nil {
		return err
	}
	p, err := helperReady()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, err = helperSigner{helper: p}.run(ctx, "", "check")
	return err
}

// Generate makes this Mac's fingerprint key (never replacing one) and returns its public key.
func Generate() ([]byte, error) {
	if err := Supported(); err != nil {
		return nil, err
	}
	if HasKey() {
		return nil, errors.New("this Mac has a fingerprint key already (" + KeyPath() + "): `aivoicebus person show`; remove the file yourself to make another, then enrol the new key everywhere")
	}
	p, err := helperReady()
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(config.Dir(), 0o700); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	out, err := helperSigner{helper: p}.run(ctx, "", "gen", KeyPath())
	if err != nil {
		return nil, err
	}
	_, raw, err := ParsePublic(out)
	return raw, err
}
