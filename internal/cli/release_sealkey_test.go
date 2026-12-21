package cli

import (
	"crypto/ed25519"
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/baditaflorin/aivoicebus/internal/agentcfg"
	"github.com/baditaflorin/aivoicebus/internal/release"
)

// keyPass is joined at run time, like every credential-shaped value in the tests.
var keyPass = strings.Join([]string{"correct", "horse", "battery"}, " ")

// atTerminal answers the passphrase prompts with answers, in order, and returns the prompts asked.
// With no answer left it fails as the real prompt does where there is no terminal.
func atTerminal(t *testing.T, answers ...string) *[]string {
	t.Helper()
	var prompts []string
	old := readPassphrase
	t.Cleanup(func() { readPassphrase = old })
	readPassphrase = func(prompt string) (string, error) {
		prompts = append(prompts, prompt)
		if len(answers) == 0 {
			return "", errors.New("no terminal here")
		}
		a := answers[0]
		answers = answers[1:]
		return a, nil
	}
	return &prompts
}

// keygen seals the new key with a passphrase typed twice at the terminal: the file a process
// running as the user can read no longer signs anything. Every command that signs then asks for
// the passphrase, and without a terminal, or with the wrong one, signs nothing.
func TestReleaseKeygenSealsTheKeyAndSigningAsksForThePassphrase(t *testing.T) {
	trust(t)
	keyPath := filepath.Join(t.TempDir(), "sub", "key")

	atTerminal(t) // nobody to ask
	if code, _, e := run(t, "", "release", "keygen", "--out", keyPath); code == 0 || !strings.Contains(e, "needs a person at a terminal") {
		t.Fatalf("keygen without a terminal: %d %s", code, e)
	}
	for why, answers := range map[string][]string{"differ": {keyPass, keyPass + "!"}, "at least 10 characters": {"short", "short"}} {
		atTerminal(t, answers...)
		if code, _, e := run(t, "", "release", "keygen", "--out", keyPath); code == 0 || !strings.Contains(e, why) {
			t.Fatalf("keygen with passphrases that %s: %d %s", why, code, e)
		}
	}
	if _, err := os.Stat(keyPath); err == nil {
		t.Fatal("a refused keygen left a key file")
	}

	prompts := atTerminal(t, keyPass, keyPass)
	code, out, e := run(t, "", "release", "keygen", "--out", keyPath)
	if code != 0 || len(*prompts) != 2 || !strings.Contains(out, "sealed with your passphrase") || strings.Contains(e, "warning") {
		t.Fatalf("keygen: %d (%d prompts)\n%s\n%s", code, len(*prompts), out, e)
	}
	pub := publicKeyIn(t, out)
	file, _ := os.ReadFile(keyPath)
	if fi, err := os.Stat(keyPath); err != nil || fi.Mode().Perm() != 0o600 || !strings.HasPrefix(string(file), "{") {
		t.Fatalf("the key file is not a sealed one, mode 600: %v", err)
	}
	if _, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(file))); err == nil {
		t.Fatal("the key file is the plain seed")
	}
	if sealed, err := release.KeyFileSealed(keyPath); err != nil || !sealed {
		t.Fatalf("KeyFileSealed: %v %v", sealed, err)
	}
	atTerminal(t, keyPass, keyPass)
	if code, _, e := run(t, "", "release", "keygen", "--out", keyPath); code != 1 || !strings.Contains(e, "exists") {
		t.Fatalf("keygen must never overwrite a key: %d %q", code, e)
	}

	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "aivoicebus-linux-amd64"), fakeBinary("1.0.0"), 0o755)
	pack := []string{"release", "pack", "--dir", dir, "--key", keyPath, "--version", "1.0.0", "--commit", "abc"}
	atTerminal(t)
	if code, _, e := run(t, "", pack...); code == 0 || !strings.Contains(e, "sealed with a passphrase, which needs a person at a terminal") {
		t.Fatalf("pack without a terminal: %d %s", code, e)
	}
	atTerminal(t, keyPass+"!")
	if code, _, e := run(t, "", pack...); code == 0 || !strings.Contains(e, "wrong passphrase") {
		t.Fatalf("pack with a wrong passphrase: %d %s", code, e)
	}
	if _, err := os.Stat(filepath.Join(dir, "manifest.sig")); err == nil {
		t.Fatal("a release was signed without the passphrase")
	}
	prompts = atTerminal(t, keyPass)
	if code, out, e := run(t, "", pack...); code != 0 || !strings.Contains(out, "packed and signed release 1.0.0") || strings.Contains(e, "warning") {
		t.Fatalf("pack: %d\n%s\n%s", code, out, e)
	}
	if len(*prompts) != 1 || !strings.Contains((*prompts)[0], keyPath) {
		t.Errorf("pack asks once, naming the key file: %q", *prompts)
	}
	if code, out, e := run(t, "", "release", "verify", "--dir", dir, "--pubkey", pub); code != 0 || !strings.Contains(out, "release 1.0.0 verified") {
		t.Fatalf("what the sealed key signed does not verify with its public half: %d\n%s\n%s", code, out, e)
	}

	// pubkey and the node list sign or derive with the same key, and ask the same way
	atTerminal(t, keyPass)
	if code, out, e := run(t, "", "release", "pubkey", "--key", keyPath); code != 0 || publicKeyIn(t, out) != pub {
		t.Fatalf("pubkey: %d\n%s\n%s", code, out, e)
	}
	conf := filepath.Join(t.TempDir(), "nodes.conf")
	os.WriteFile(conf, []byte("a:alias-a:100.64.0.1\n"), 0o600)
	nodes := []string{"release", "nodes", "--conf", conf, "--dir", t.TempDir(), "--key", keyPath}
	atTerminal(t)
	if code, _, e := run(t, "", nodes...); code == 0 || !strings.Contains(e, "needs a person at a terminal") {
		t.Fatalf("release nodes without a terminal: %d %s", code, e)
	}
	atTerminal(t, keyPass)
	if code, out, e := run(t, "", nodes...); code != 0 || !strings.Contains(out, "signed the node list") {
		t.Fatalf("release nodes: %d\n%s\n%s", code, out, e)
	}
}

// A key file from before sealing still signs, with one warning that names the command which seals
// it. seal-key then seals it in place: same key, no plain copy beside it, and only for a person at
// a terminal.
func TestReleaseSealKeySealsAPlainKeyInPlace(t *testing.T) {
	trust(t)
	keyDir := t.TempDir()
	keyPath := filepath.Join(keyDir, "release-signing.key")
	if code, _, e := run(t, "", "release", "keygen", "--no-passphrase", "--out", keyPath); code != 0 {
		t.Fatalf("keygen: %d %s", code, e)
	}
	plain, _ := os.ReadFile(keyPath)
	pubFile, _ := os.ReadFile(release.PublicKeyPath(keyPath))
	pub := strings.TrimSpace(string(pubFile))

	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "aivoicebus-linux-amd64"), fakeBinary("1.0.0"), 0o755)
	pack := []string{"release", "pack", "--dir", dir, "--key", keyPath, "--version", "1.0.0", "--commit", "abc"}
	prompts := atTerminal(t)
	code, out, e := run(t, "", pack...)
	if code != 0 || len(*prompts) != 0 || !strings.Contains(out, "packed and signed") {
		t.Fatalf("a plain key still signs, asking nothing: %d\n%s\n%s", code, out, e)
	}
	if strings.Count(e, "warning:") != 1 || !strings.Contains(e, "plain text") || !strings.Contains(e, "aivoicebus release seal-key --key "+keyPath) {
		t.Errorf("one warning that names the command which seals it:\n%s", e)
	}

	seal := []string{"release", "seal-key", "--key", keyPath}
	if code, _, e := run(t, "", seal...); code == 0 || !strings.Contains(e, "needs a person at a terminal") {
		t.Fatalf("seal-key without a terminal: %d %s", code, e)
	}
	atTerminal(t, keyPass, keyPass+"?")
	if code, _, e := run(t, "", seal...); code == 0 || !strings.Contains(e, "differ") {
		t.Fatalf("seal-key with two passphrases: %d %s", code, e)
	}
	if b, _ := os.ReadFile(keyPath); string(b) != string(plain) {
		t.Fatal("a refused seal-key changed the key file")
	}

	atTerminal(t, keyPass, keyPass)
	code, out, e = run(t, "", seal...)
	if code != 0 || !strings.Contains(out, "sealed "+keyPath) || !strings.Contains(out, "SHA256:") {
		t.Fatalf("seal-key: %d\n%s\n%s", code, out, e)
	}
	if strings.Contains(out+e, strings.TrimSpace(string(plain))) || strings.Contains(out+e, keyPass) {
		t.Fatal("seal-key printed the seed or the passphrase")
	}
	ents, _ := os.ReadDir(keyDir)
	for _, ent := range ents {
		b, _ := os.ReadFile(filepath.Join(keyDir, ent.Name()))
		if strings.Contains(string(b), strings.TrimSpace(string(plain))) || (ent.Name() != "release-signing.key" && ent.Name() != "release-signing.pub") {
			t.Errorf("%s: a plain copy, a backup or a temporary file is left beside the key", ent.Name())
		}
	}
	back, sealed, err := release.LoadPrivateKey(keyPath, func() (string, error) { return keyPass, nil })
	if err != nil || !sealed || release.EncodeKey(back.Public().(ed25519.PublicKey)) != pub {
		t.Fatalf("the sealed file is not the same key: %v", err)
	}

	prompts = atTerminal(t, keyPass)
	if code, _, e := run(t, "", pack...); code != 0 || len(*prompts) != 1 || strings.Contains(e, "warning") {
		t.Fatalf("pack with the sealed key asks once and warns of nothing: %d (%d prompts) %s", code, len(*prompts), e)
	}
	prompts = atTerminal(t)
	if code, out, _ := run(t, "", seal...); code != 0 || len(*prompts) != 0 || !strings.Contains(out, "sealed already") {
		t.Errorf("sealing a sealed key changes nothing and asks nothing: %d %s", code, out)
	}
	if code, _, _ := run(t, "", "release", "seal-key", "--key", filepath.Join(keyDir, "none")); code == 0 {
		t.Error("seal-key of a missing file succeeded")
	}
}

// doctor says so when the signing key at the default path is plain, with the command that fixes
// it; a machine with no key, or a sealed one, gets no line.
func TestDoctorWarnsOfAPlainSigningKey(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("AIVOICEBUS_URL", "http://127.0.0.1:1")
	t.Setenv("AIVOICEBUS_TOKEN", "tok")
	if _, ok := signingKeyCheck(); ok {
		t.Fatal("no key file, yet a line")
	}
	if code, _, e := run(t, "", "release", "keygen", "--no-passphrase"); code != 0 {
		t.Fatalf("keygen: %d %s", code, e)
	}
	c, ok := signingKeyCheck()
	if !ok || c.Level != agentcfg.LevelWarn || !strings.HasSuffix(c.Detail, "Fix: aivoicebus release seal-key") || !strings.Contains(c.Detail, defaultKeyPath()) {
		t.Fatalf("a plain key: %+v %v", c, ok)
	}
	_, out, _ := run(t, "", "doctor", "--offline")
	if !strings.Contains(out, "WARN  signing key ") || !strings.Contains(out, "aivoicebus release seal-key") {
		t.Errorf("doctor does not say it:\n%s", out)
	}
	atTerminal(t, keyPass, keyPass)
	if code, _, e := run(t, "", "release", "seal-key"); code != 0 {
		t.Fatalf("seal-key: %d %s", code, e)
	}
	if c, ok := signingKeyCheck(); ok {
		t.Errorf("a sealed key: %+v", c)
	}
	if _, out, _ := run(t, "", "doctor", "--offline"); strings.Contains(out, "signing key") {
		t.Errorf("doctor still has a line for a sealed key:\n%s", out)
	}
}
