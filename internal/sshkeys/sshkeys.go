// Package sshkeys exchanges public SSH keys as signed, expiring machine records.
package sshkeys

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/baditaflorin/aivoicebus/internal/client"
	"github.com/baditaflorin/aivoicebus/internal/config"
	"github.com/baditaflorin/aivoicebus/internal/msg"
)

const Prefix = msg.SSHKeyPrefix

var subjectRE = regexp.MustCompile(`^[a-zA-Z0-9._:\[\]-]{1,120}$`)

type Record struct {
	Kind    string    `json:"kind"`
	Subject string    `json:"subject"`
	Key     string    `json:"key"`
	By      string    `json:"by,omitempty"`
	ID      string    `json:"id,omitempty"`
	Until   time.Time `json:"until,omitempty"`
	Trusted bool      `json:"trusted"`
}

// ParseKey accepts only a bare public key, never authorized_keys options or private material.
func ParseKey(line string) (string, error) {
	f := strings.Fields(strings.TrimSpace(line))
	if len(f) < 2 {
		return "", errors.New("expected an SSH public key")
	}
	if f[0] != "ssh-ed25519" && f[0] != "ssh-rsa" && !strings.HasPrefix(f[0], "ecdsa-sha2-") && f[0] != "sk-ssh-ed25519@openssh.com" && f[0] != "sk-ecdsa-sha2-nistp256@openssh.com" {
		return "", errors.New("unsupported SSH public key type")
	}
	if _, err := base64.StdEncoding.DecodeString(f[1]); err != nil {
		return "", errors.New("invalid SSH public key encoding")
	}
	key := f[0] + " " + f[1]
	cmd := exec.Command("ssh-keygen", "-lf", "-")
	cmd.Stdin = strings.NewReader(key + "\n")
	if err := cmd.Run(); err != nil {
		return "", errors.New("invalid SSH public key")
	}
	return key, nil
}

func SubjectOK(kind, subject string) bool {
	return (kind == "user" || kind == "host") && subjectRE.MatchString(subject) && !strings.HasPrefix(subject, "-") && msg.ValidLeaseKey(Prefix+kind+":"+subject)
}

// Publish sends only one bare key. Its record is a lease addressed to the publisher, so it
// does not enter other sessions' inboxes. Older nodes already replicate these records.
func Publish(c *client.Client, me, kind, subject, key string) (msg.Message, error) {
	if !SubjectOK(kind, subject) {
		return msg.Message{}, errors.New("invalid kind or subject")
	}
	if kind == "user" && subject != msg.HostOf(me) {
		return msg.Message{}, errors.New("a machine may publish only its own user key")
	}
	key, err := ParseKey(key)
	if err != nil {
		return msg.Message{}, err
	}
	previous, err := c.Leases()
	if err != nil {
		return msg.Message{}, err
	}
	raw, _ := json.Marshal(Record{Kind: kind, Subject: subject, Key: key})
	id := msg.NewID()
	m := msg.Message{ID: id, From: me, To: me, Thread: id, Kind: msg.KindLease, Body: msg.LeaseBody(Prefix+kind+":"+subject, string(raw)), TTL: int64(msg.MaxTTL / time.Second)}
	out, err := c.Send(m)
	if err != nil {
		return out, err
	}
	signed, valid := out.VerifySig()
	if !signed || !valid {
		return out, errors.New("node did not retain the signed record; update nodes before using SSH key exchange")
	}
	// Retire older announcements by this machine only after the replacement is stored.
	for _, old := range previous {
		if old.Key == Prefix+kind+":"+subject && msg.HostOf(old.By) == msg.HostOf(me) && old.ID != out.ID {
			if _, err := c.Retract(old.ID, me, false, false); err != nil {
				return out, fmt.Errorf("published, but could not retire an older key: %w", err)
			}
		}
	}
	return out, nil
}

// Records validates the signed message itself rather than trusting the node's lease summary.
// A first-seen signer is shown but is not trusted for installation. Only a previously pinned
// machine key can authorize import, and the complete signed body must match the lease summary.
func Records(c *client.Client, kind, subject string) ([]Record, error) {
	ls, err := c.Leases()
	if err != nil {
		return nil, err
	}
	var result []Record
	for _, l := range ls {
		if l.Key != Prefix+kind+":"+subject || !l.Until.After(time.Now()) {
			continue
		}
		host := msg.HostOf(l.By)
		if kind == "user" && host != subject {
			continue
		}
		pin, _, pinned := config.KnownMachine(host)
		ms, err := c.ThreadUnverified(l.ID)
		if err != nil {
			return nil, err
		}
		for _, m := range ms {
			if m.ID != l.ID || m.Retracted != nil || !msg.ValidIdentity(m.From) || m.From != l.By || m.Kind != msg.KindLease || m.Exp == nil || !m.Exp.Equal(l.Until) || !m.Exp.After(time.Now()) || m.Body != msg.LeaseBody(l.Key, l.Note) {
				continue
			}
			signed, valid := m.VerifySig()
			if !signed || !valid {
				continue
			}
			var rec Record
			if json.Unmarshal([]byte(l.Note), &rec) != nil || rec.Kind != kind || rec.Subject != subject {
				continue
			}
			key, e := ParseKey(rec.Key)
			if e != nil || key != rec.Key {
				continue
			}
			rec.By = m.From
			rec.ID = m.ID
			rec.Until = l.Until
			rec.Trusted = pinned && pin == m.Key
			result = append(result, rec)
		}
	}
	return result, nil
}

// LocalPublicKey reads a public file only, with an explicit override for non-default identities.
func LocalPublicKey() (string, error) {
	path := os.Getenv("AIVOICEBUS_SSH_PUBLIC_KEY")
	if path == "off" {
		return "", errors.New("SSH public-key sharing is disabled")
	}
	if path == "" {
		h, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		path = filepath.Join(h, ".ssh", "id_ed25519.pub")
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	if len(b) > 16384 {
		return "", fmt.Errorf("public key file too large")
	}
	return ParseKey(string(b))
}
