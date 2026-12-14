package config

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// The approver key signs approvals of write-mode worker tasks. Any process on a machine can sign
// with the machine key, a prompt-injected agent included, so an approval signed only by the machine
// proves nothing about a person. This key is kept sealed with a passphrase only the person knows
// (see SealSeed), and `approve` asks for it on the terminal.

const (
	approverFile    = "approver.key"
	approverPurpose = "aivoicebus approver v1"
)

// ApproverPath is where the encrypted approver key lives.
func ApproverPath() string { return filepath.Join(Dir(), approverFile) }

// CreateApprover makes a new approver key sealed with pass. An existing one is never replaced.
func CreateApprover(pass string) (ed25519.PublicKey, error) {
	if len(pass) < MinPassphrase {
		return nil, fmt.Errorf("the passphrase is at least %d characters", MinPassphrase)
	}
	if _, err := os.Stat(ApproverPath()); err == nil {
		return nil, errors.New("an approver key exists already (" + ApproverPath() + "); remove it yourself to make a new one, and give workers the new public key")
	}
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	j, err := SealSeed(priv.Seed(), pass, approverPurpose)
	if err != nil {
		return nil, err
	}
	b, _ := json.MarshalIndent(j, "", "  ")
	if err := os.MkdirAll(Dir(), 0o700); err != nil {
		return nil, err
	}
	if err := os.WriteFile(ApproverPath(), append(b, '\n'), 0o600); err != nil {
		return nil, err
	}
	return pub, nil
}

func readApprover() (SealedSeed, error) {
	var j SealedSeed
	b, err := os.ReadFile(ApproverPath())
	if err != nil {
		return j, errors.New("no approver key on this machine: aivoicebus approver init")
	}
	if err := json.Unmarshal(b, &j); err != nil || j.V != 1 {
		return j, errors.New(ApproverPath() + " is not an approver key this release reads")
	}
	return j, nil
}

// ApproverPublic is the approver key's public half (no passphrase needed).
func ApproverPublic() (ed25519.PublicKey, error) {
	j, err := readApprover()
	if err != nil {
		return nil, err
	}
	pub, err := j.Public()
	if err != nil {
		return nil, errors.New(ApproverPath() + ": bad public key")
	}
	return pub, nil
}

// OpenApprover unseals the approver key with pass.
func OpenApprover(pass string) (ed25519.PrivateKey, error) {
	j, err := readApprover()
	if err != nil {
		return nil, err
	}
	priv, err := j.Open(pass, approverPurpose)
	if errors.Is(err, ErrSealDamaged) {
		return nil, errors.New(ApproverPath() + " is damaged")
	}
	return priv, err
}
