package cli

import (
	"crypto/ed25519"
	"encoding/base64"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/baditaflorin/aivoicebus/internal/client"
	"github.com/baditaflorin/aivoicebus/internal/config"
	"github.com/baditaflorin/aivoicebus/internal/msg"
)

func TestSSHKeyExchangeInstallsPinnedPeerAndRefusesHostConflict(t *testing.T) {
	mesh(t)
	a := t.TempDir()
	b := t.TempDir()
	t.Setenv("HOME", a)
	t.Setenv("AIVOICEBUS_ME", "alice/codex.1")
	if err := os.MkdirAll(filepath.Join(a, ".ssh"), 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(a, ".ssh", "id_ed25519")
	if out, err := exec.Command("ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-f", path).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	pub, err := os.ReadFile(path + ".pub")
	if err != nil {
		t.Fatal(err)
	}
	fields := strings.Fields(string(pub))
	key := fields[0] + " " + fields[1]
	if code, _, e := run(t, "", "ssh-keys", "publish"); code != 0 {
		t.Fatal(e)
	}
	if err = os.WriteFile(filepath.Join(a, ".ssh", "known_hosts"), []byte("example.test "+key+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if code, _, e := run(t, "", "ssh-keys", "publish-host", "example.test"); code != 0 {
		t.Fatal(e)
	}
	priv, box, err := config.MachineKeys()
	if err != nil {
		t.Fatal(err)
	}
	signer := base64.StdEncoding.EncodeToString(priv.Public().(ed25519.PublicKey))
	boxPub := base64.StdEncoding.EncodeToString(msg.BoxPublic(box))
	t.Setenv("HOME", b)
	t.Setenv("AIVOICEBUS_ME", "bob/codex.1")
	if code, _, _ := run(t, "", "ssh-keys", "install-user", "alice"); code == 0 {
		t.Fatal("installed before pinning source")
	}
	if _, err = os.Stat(filepath.Join(b, ".ssh", "authorized_keys")); !os.IsNotExist(err) {
		t.Fatal("untrusted import modified authorized_keys")
	}
	if err = config.PinMachine("alice", signer, boxPub); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"ssh-keys", "install-user", "alice"}, {"ssh-keys", "install-user", "alice"}, {"ssh-keys", "install-host", "example.test", "alice"}} {
		if code, _, e := run(t, "", args...); code != 0 {
			t.Fatalf("%v: %s", args, e)
		}
	}
	authorized, _ := os.ReadFile(filepath.Join(b, ".ssh", "authorized_keys"))
	if strings.Count(string(authorized), key) != 1 {
		t.Fatalf("authorized_keys: %s", authorized)
	}
	known, _ := os.ReadFile(filepath.Join(b, ".ssh", "known_hosts"))
	if !strings.Contains(string(known), "example.test "+key) {
		t.Fatalf("known_hosts: %s", known)
	}
	other := filepath.Join(b, "other")
	if out, err := exec.Command("ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-f", other).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	bad, _ := os.ReadFile(other + ".pub")
	f := strings.Fields(string(bad))
	original := []byte("example.test " + f[0] + " " + f[1] + "\n")
	if err = os.WriteFile(filepath.Join(b, ".ssh", "known_hosts"), original, 0600); err != nil {
		t.Fatal(err)
	}
	if code, _, _ := run(t, "", "ssh-keys", "install-host", "example.test", "alice"); code == 0 {
		t.Fatal("accepted conflicting key")
	}
	after, _ := os.ReadFile(filepath.Join(b, ".ssh", "known_hosts"))
	if string(after) != string(original) {
		t.Fatal("conflict changed known_hosts")
	}
}

func TestSSHKeyAutoPublicationIsCachedAndRotates(t *testing.T) {
	mesh(t)
	t.Setenv("AIVOICEBUS_ME", "alice/codex.1")
	c, err := client.FromEnv()
	if err != nil {
		t.Fatal(err)
	}
	keyAt := func(name string) string {
		t.Helper()
		path := filepath.Join(t.TempDir(), name)
		if out, err := exec.Command("ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-f", path).CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
		b, err := os.ReadFile(path + ".pub")
		if err != nil {
			t.Fatal(err)
		}
		f := strings.Fields(string(b))
		return f[0] + " " + f[1]
	}
	first, second := keyAt("a"), keyAt("b")
	if err = autoPublishSSHKey(c, "alice/codex.1", first); err != nil {
		t.Fatal(err)
	}
	if err = autoPublishSSHKey(c, "alice/codex.2", first); err != nil {
		t.Fatal(err)
	}
	leases, err := c.Leases()
	if err != nil || len(leases) != 1 {
		t.Fatalf("cache: %d %v", len(leases), err)
	}
	if err = autoPublishSSHKey(c, "alice/codex.2", second); err != nil {
		t.Fatal(err)
	}
	leases, err = c.Leases()
	if err != nil || len(leases) != 1 || !strings.Contains(leases[0].Note, second) {
		t.Fatalf("rotation: %+v %v", leases, err)
	}
}

// The session-start hook runs `publish --auto` on every machine. One with no key at the default path has nothing to
// share: that must not be recorded as a failure (`retro` was 90% this on one Mac). A person who asks still hears why.
func TestSSHKeyAutoPublicationWithoutAKeyIsNotAFailure(t *testing.T) {
	mesh(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("AIVOICEBUS_ME", "alice/codex.1")
	t.Setenv("AIVOICEBUS_SSH_PUBLIC_KEY", "")
	if code, _, e := run(t, "", "ssh-keys", "publish", "--auto"); code != 0 || e != "" {
		t.Fatalf("publish --auto with no key: exit %d, %q; want a silent 0", code, e)
	}
	if b, _ := os.ReadFile(filepath.Join(config.Dir(), "usage.jsonl")); strings.Contains(string(b), `"friction"`) {
		t.Fatalf("a machine with no key was recorded as a failure: %s", b)
	}
	if code, _, e := run(t, "", "ssh-keys", "publish"); code == 0 || !strings.Contains(e, "id_ed25519.pub") {
		t.Fatalf("publish by hand with no key: exit %d, %q; want an error that names the file", code, e)
	}
	// A key that is there and cannot be read as one is still a failure.
	if err := os.MkdirAll(filepath.Join(home, ".ssh"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".ssh", "id_ed25519.pub"), []byte("not a key\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if code, _, _ := run(t, "", "ssh-keys", "publish", "--auto"); code == 0 {
		t.Fatal("publish --auto hid a broken key file")
	}
}
