package cli

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/baditaflorin/aivoicebus/internal/client"
	"github.com/baditaflorin/aivoicebus/internal/config"
	"github.com/baditaflorin/aivoicebus/internal/identity"
	"github.com/baditaflorin/aivoicebus/internal/msg"
	"github.com/baditaflorin/aivoicebus/internal/outbox"
	"github.com/baditaflorin/aivoicebus/internal/sshkeys"
)

func sshKeysCmd(args []string, s Streams) error {
	const usage = "usage: ssh-keys publish | publish-host HOST | list user|host SUBJECT | install-user MACHINE | install-host HOST MACHINE"
	if len(args) == 0 {
		return outbox.Usagef("%s", usage)
	}
	if wantsHelp(args) {
		fmt.Fprintln(s.Out, usage)
		return nil
	}
	c, err := client.FromEnv()
	if err != nil {
		return err
	}
	me := identity.Me()
	machine := msg.HostOf(me)
	switch args[0] {
	case "publish":
		auto := len(args) == 2 && args[1] == "--auto"
		if len(args) != 1 && !auto {
			return outbox.Usagef("%s", usage)
		}
		key, err := sshkeys.LocalPublicKey()
		if auto && errors.Is(err, fs.ErrNotExist) {
			return nil // no key to share: the session-start hook asks at every start, and that is not a failure
		}
		if err != nil {
			return err
		}
		if auto {
			return autoPublishSSHKey(c, me, key)
		}
		m, err := sshkeys.Publish(c, me, "user", machine, key)
		if err != nil {
			return err
		}
		fmt.Fprintf(s.Out, "published %s's SSH public key (record %s)\n", machine, m.ID)
		return nil
	case "publish-host":
		if len(args) != 2 || !sshkeys.SubjectOK("host", args[1]) {
			return outbox.Usagef("%s", usage)
		}
		lines, err := knownHostKeys(args[1])
		if err != nil {
			return err
		}
		if len(lines) == 0 {
			return fmt.Errorf("no trusted key for %s in this machine's known_hosts; establish it through SSH first, then try again", args[1])
		}
		// Prefer one Ed25519 key; otherwise require an unambiguous single key.
		selected := ""
		for _, key := range lines {
			if strings.HasPrefix(key, "ssh-ed25519 ") {
				if selected != "" && selected != key {
					return fmt.Errorf("multiple Ed25519 host keys for %s; resolve the known_hosts entries and try again", args[1])
				}
				selected = key
			}
		}
		if selected == "" {
			if len(lines) != 1 {
				return fmt.Errorf("multiple host keys for %s; select one in known_hosts and try again", args[1])
			}
			selected = lines[0]
		}
		if _, err = sshkeys.Publish(c, me, "host", args[1], selected); err != nil {
			return err
		}
		fmt.Fprintf(s.Out, "published known key for %s\n", args[1])
		return nil
	case "list":
		if len(args) != 3 || !sshkeys.SubjectOK(args[1], args[2]) {
			return outbox.Usagef("%s", usage)
		}
		records, err := sshkeys.Records(c, args[1], args[2])
		if err != nil {
			return err
		}
		if len(records) == 0 {
			fmt.Fprintln(s.Out, "(no signed records)")
			return nil
		}
		for _, r := range records {
			trust := "untrusted"
			if r.Trusted {
				trust = "pinned"
			}
			fmt.Fprintf(s.Out, "%s %s %s %s expires=%s %s\n", r.Kind, r.Subject, r.By, trust, r.Until.UTC().Format("2006-01-02T15:04:05Z"), r.Key)
		}
		return nil
	case "install-user":
		if len(args) != 2 || !sshkeys.SubjectOK("user", args[1]) {
			return outbox.Usagef("%s", usage)
		}
		key, err := oneTrusted(c, "user", args[1], args[1])
		if err != nil {
			return err
		}
		path, err := sshPath("authorized_keys")
		if err != nil {
			return err
		}
		if err = appendKey(path, key, key); err != nil {
			return err
		}
		fmt.Fprintf(s.Out, "installed public key from %s in %s\n", args[1], path)
		return nil
	case "install-host":
		if len(args) != 3 || !sshkeys.SubjectOK("host", args[1]) {
			return outbox.Usagef("%s", usage)
		}
		key, err := oneTrusted(c, "host", args[1], args[2])
		if err != nil {
			return err
		}
		old, err := knownHostKeys(args[1])
		if err != nil {
			return err
		}
		for _, k := range old {
			if k == key {
				return nil
			}
			if strings.Fields(k)[0] == strings.Fields(key)[0] {
				return fmt.Errorf("existing host key differs for %s: verify and resolve the conflict in known_hosts, then try again", args[1])
			}
		}
		path, err := sshPath("known_hosts")
		if err != nil {
			return err
		}
		if err = appendKey(path, args[1]+" "+key, key); err != nil {
			return err
		}
		fmt.Fprintf(s.Out, "installed %s host key from %s in %s\n", args[1], args[2], path)
		return nil
	}
	return outbox.Usagef("%s", usage)
}

// Every hook may start this, but at most one process publishes per machine at a time.
// The cache includes the key, so rotating it is advertised on the next session start.
func autoPublishSSHKey(c *client.Client, me, key string) error {
	dir := config.Dir()
	if dir == "" {
		return fmt.Errorf("no configuration directory; set HOME and try again")
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	lock := filepath.Join(dir, "ssh-publication.lock")
	f, err := os.OpenFile(lock, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if os.IsExist(err) {
		if st, e := os.Stat(lock); e == nil && time.Since(st.ModTime()) > 10*time.Minute {
			_ = os.Remove(lock)
		}
		return nil
	}
	if err != nil {
		return err
	}
	_ = f.Close()
	defer os.Remove(lock)
	digest := fmt.Sprintf("%x", sha256.Sum256([]byte(msg.HostOf(me)+"\n"+key)))
	stamp := filepath.Join(dir, "ssh-publication-stamp")
	if b, e := os.ReadFile(stamp); e == nil && strings.TrimSpace(string(b)) == digest {
		if st, e := os.Stat(stamp); e == nil && time.Since(st.ModTime()) < 12*time.Hour {
			return nil
		}
	}
	if _, err = sshkeys.Publish(c, me, "user", msg.HostOf(me), key); err != nil {
		return err
	}
	return os.WriteFile(stamp, []byte(digest+"\n"), 0600)
}

func oneTrusted(c *client.Client, kind, subject, machine string) (string, error) {
	rs, err := sshkeys.Records(c, kind, subject)
	if err != nil {
		return "", err
	}
	key := ""
	for _, r := range rs {
		if !r.Trusted || msg.HostOf(r.By) != machine {
			continue
		}
		if key != "" && key != r.Key {
			return "", fmt.Errorf("conflicting signed keys from %s; inspect `aivoicebus ssh-keys list` and resolve them before installing", machine)
		}
		key = r.Key
	}
	if key == "" {
		return "", fmt.Errorf("no record signed by the pinned key of %s; inspect `aivoicebus ssh-keys list %s %s`", machine, kind, subject)
	}
	return key, nil
}
func sshPath(name string) (string, error) {
	h, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(h, ".ssh", name), nil
}
func knownHostKeys(host string) ([]string, error) {
	path, err := sshPath("known_hosts")
	if err != nil {
		return nil, err
	}
	if _, err = os.Stat(path); os.IsNotExist(err) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	cmd := exec.Command("ssh-keygen", "-F", host, "-f", path)
	b, err := cmd.Output()
	if err != nil {
		if e, ok := err.(*exec.ExitError); ok && e.ExitCode() == 1 {
			return nil, nil
		}
		return nil, err
	}
	var out []string
	for _, l := range strings.Split(string(b), "\n") {
		f := strings.Fields(l)
		if len(f) < 3 || strings.HasPrefix(f[0], "#") {
			continue
		}
		if strings.HasPrefix(f[0], "@") {
			return nil, fmt.Errorf("known_hosts contains a special marker for %s; resolve it manually and try again", host)
		}
		key, e := sshkeys.ParseKey(f[1] + " " + f[2])
		if e != nil {
			return nil, e
		}
		out = append(out, key)
	}
	return out, nil
}
func appendKey(path, line, key string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	info, err := os.Lstat(path)
	if err == nil && (!info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0) {
		return fmt.Errorf("%s is not a regular file; fix the path and try again", path)
	}
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	b, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	for _, l := range strings.Split(string(b), "\n") {
		if strings.TrimSpace(l) == line {
			return nil
		}
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600)
	if err != nil {
		return err
	}
	defer f.Close()
	prefix := ""
	if len(b) > 0 && b[len(b)-1] != '\n' {
		prefix = "\n"
	}
	_, err = f.WriteString(prefix + line + "\n")
	return err
}
