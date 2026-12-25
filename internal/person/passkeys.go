package person

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/baditaflorin/aivoicebus/internal/config"
)

// passkeyFile is the list of passkeys this machine takes an answer from, one per line: NAME KID PUBLIC ORIGIN
// ADDED. Like person-keys it is written only by commands the person runs at a terminal. It is a list of its
// own, so a passkey can never pass for a fingerprint key.
const passkeyFile = "person-passkeys"

// Passkey is one enrolled passkey and the one page (origin) it signs on.
type Passkey struct {
	Key
	Origin string
}

func parsePasskeys(text string) []Passkey {
	var out []Passkey
	for _, l := range strings.Split(text, "\n") {
		fs := strings.Fields(l)
		if len(fs) != 5 || !ValidName(fs[0]) {
			continue
		}
		_, raw, err := ParsePublic(fs[2])
		if err != nil || KeyID(raw) != fs[1] {
			continue
		}
		if _, err := rpID(fs[3]); err != nil {
			continue
		}
		out = append(out, Passkey{Key: Key{Name: fs[0], ID: fs[1], Public: fs[2], Added: fs[4]}, Origin: fs[3]})
	}
	return out
}

// Passkeys returns the passkeys enrolled on this machine, in the order they were added.
func Passkeys() ([]Passkey, error) {
	dir := config.Dir()
	if dir == "" {
		return nil, errors.New("no home directory")
	}
	return PasskeysIn(dir)
}

// PasskeysIn is Passkeys for the config directory dir, for setup and doctor, which can look at another home.
func PasskeysIn(dir string) ([]Passkey, error) {
	text, err := config.ReadSmall(dir + "/" + passkeyFile)
	if err != nil {
		return nil, err
	}
	return parsePasskeys(text), nil
}

// CheckPasskey reads what the person is about to enrol, without enrolling it.
func CheckPasskey(name, public, origin string) (Passkey, error) {
	if !ValidName(name) {
		return Passkey{}, fmt.Errorf("%q is not a name: letters, digits and . _ - only, up to 40", name)
	}
	_, raw, err := ParsePublic(public)
	if err != nil {
		return Passkey{}, fmt.Errorf("the key is %v: copy it whole from the page", err)
	}
	if _, err := rpID(origin); err != nil {
		return Passkey{}, err
	}
	return Passkey{Key: Key{Name: name, ID: KeyID(raw), Public: strings.TrimSpace(public), Added: time.Now().UTC().Format("2006-01-02")}, Origin: origin}, nil
}

// TrustPasskey enrols k. A name or key in use is refused, as Trust does.
func TrustPasskey(k Passkey) error {
	return config.UpdateSmall(passkeyFile, func(old string) (string, error) {
		for _, e := range parsePasskeys(old) {
			if e.Name == k.Name || e.ID == k.ID {
				return "", fmt.Errorf("a passkey is enrolled already as %s (%s): `aivoicebus person passkey untrust %s` first if it was replaced", e.Name, e.ID, e.Name)
			}
		}
		if old != "" && !strings.HasSuffix(old, "\n") {
			old += "\n"
		}
		return old + strings.Join([]string{k.Name, k.ID, k.Public, k.Origin, k.Added}, " ") + "\n", nil
	})
}

// UntrustPasskey removes the passkey called name and reports whether there was one.
func UntrustPasskey(name string) (bool, error) {
	found := false
	err := config.UpdateSmall(passkeyFile, func(old string) (string, error) {
		var keep strings.Builder
		for _, l := range strings.Split(old, "\n") {
			fs := strings.Fields(l)
			if len(fs) > 0 && fs[0] == name {
				found = true
			} else if len(fs) > 0 {
				keep.WriteString(l + "\n")
			}
		}
		if !found {
			return old, nil
		}
		return keep.String(), nil
	})
	return found, err
}
