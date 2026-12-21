package sshkeys

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/baditaflorin/aivoicebus/internal/client"
	"github.com/baditaflorin/aivoicebus/internal/config"
	"github.com/baditaflorin/aivoicebus/internal/server"
	"github.com/baditaflorin/aivoicebus/internal/store"
	"net/http/httptest"
)

func TestSignedRecordsRequireExistingPinAndFollowRotation(t *testing.T) {
	dir := t.TempDir()
	keyfile := filepath.Join(dir, "key")
	if b, err := exec.Command("ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-f", keyfile).CombinedOutput(); err != nil {
		t.Fatalf("ssh-keygen: %v %s", err, b)
	}
	pub, err := os.ReadFile(keyfile + ".pub")
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(t.TempDir(), "one")
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(server.NewHandler(st, "token", server.WithNode("one"), server.WithVersion("0.20.0")))
	defer srv.Close()
	c := &client.Client{URLs: []string{srv.URL}, Token: "token"}
	a, b := t.TempDir(), t.TempDir()
	t.Setenv("HOME", a)
	out, err := Publish(c, "alice/codex.1234", "user", "alice", string(pub))
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", b)
	records, err := Records(c, "user", "alice")
	if err != nil || len(records) != 1 || records[0].Trusted {
		t.Fatalf("untrusted: %+v %v", records, err)
	}
	if _, _, ok := config.KnownMachine("alice"); ok {
		t.Fatal("reading records pinned an untrusted key")
	}
	if err = config.PinMachine("alice", out.Key, out.Box); err != nil {
		t.Fatal(err)
	}
	records, err = Records(c, "user", "alice")
	if err != nil || len(records) != 1 || !records[0].Trusted {
		t.Fatalf("trusted: %+v %v", records, err)
	}
	// A different signer claiming the same machine is not trusted, even with a valid signature.
	t.Setenv("HOME", t.TempDir())
	if _, err = Publish(c, "alice/codex.9999", "user", "alice", string(pub)); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", b)
	records, err = Records(c, "user", "alice")
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range records {
		if r.Trusted {
			t.Fatalf("changed signer accepted: %+v", r)
		}
	}
}

func TestParseKeyRejectsPrivateAndOptions(t *testing.T) {
	for _, s := range []string{"-----BEGIN OPENSSH PRIVATE KEY-----", "command=evil ssh-ed25519 AAAA", "ssh-ed25519 AAAA"} {
		if _, err := ParseKey(s); err == nil {
			t.Fatalf("accepted %q", s)
		}
	}
}
