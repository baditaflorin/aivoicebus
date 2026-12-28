package person

import (
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/baditaflorin/aivoicebus/internal/config"
)

// trustFile is the list of the person's public keys this machine accepts a mark from, one per line:
// NAME KID PUBLIC ADDED. It is written only by `aivoicebus person` commands run by the person at a
// terminal, never learnt from a message: a key that arrived over the bus proves nothing.
const trustFile = "person-keys"

// Key is one enrolled key of the person (one Mac's fingerprint key).
type Key struct {
	Name   string // what the person called it: the Mac it lives on
	ID     string // KeyID of Public
	Public string // base64 of the 65-byte uncompressed P-256 point
	Added  string // the day it was enrolled here (YYYY-MM-DD)
}

func parseKeys(text string) []Key {
	var out []Key
	for _, l := range strings.Split(text, "\n") {
		fs := strings.Fields(l)
		if len(fs) < 3 || strings.HasPrefix(fs[0], "#") || !ValidName(fs[0]) {
			continue
		}
		_, raw, err := ParsePublic(fs[2])
		if err != nil || KeyID(raw) != fs[1] { // a line whose id is not its key's was edited by hand: not trusted
			continue
		}
		k := Key{Name: fs[0], ID: fs[1], Public: fs[2]}
		if len(fs) > 3 {
			k.Added = fs[3]
		}
		out = append(out, k)
	}
	return out
}

// Trusted returns the keys enrolled on this machine, sorted by name; none when nothing is enrolled.
func Trusted() ([]Key, error) {
	dir := config.Dir()
	if dir == "" {
		return nil, errors.New("no home directory")
	}
	text, err := config.ReadSmall(dir + "/" + trustFile)
	if err != nil {
		return nil, err
	}
	ks := parseKeys(text)
	sort.Slice(ks, func(i, j int) bool { return ks[i].Name < ks[j].Name })
	return ks, nil
}

// Trust enrolls the key under name. A name or a key that is enrolled already is refused (a different
// key under a used name is a change the person must make explicit with Untrust first).
func Trust(name, public string) (Key, error) {
	if !ValidName(name) {
		return Key{}, fmt.Errorf("%q is not a name: letters, digits and . _ - only, up to 40", name)
	}
	_, raw, err := ParsePublic(public)
	if err != nil {
		return Key{}, fmt.Errorf("the key is %v: it is the base64 text `aivoicebus person show` prints", err)
	}
	k := Key{Name: name, ID: KeyID(raw), Public: strings.TrimSpace(public), Added: time.Now().UTC().Format("2006-01-02")}
	err = config.UpdateSmall(trustFile, func(old string) (string, error) {
		for _, e := range parseKeys(old) {
			switch {
			case e.ID == k.ID && e.Name == k.Name:
				return old, nil // already so
			case e.ID == k.ID:
				return "", fmt.Errorf("that key is enrolled already, as %s", e.Name)
			case e.Name == k.Name:
				return "", fmt.Errorf("the name %s is taken by another key (%s): `aivoicebus person untrust %s` first if it was replaced", k.Name, Fingerprint(mustRaw(e.Public)), k.Name)
			}
		}
		if old != "" && !strings.HasSuffix(old, "\n") {
			old += "\n"
		}
		return old + fmt.Sprintf("%s %s %s %s\n", k.Name, k.ID, k.Public, k.Added), nil
	})
	return k, err
}

func mustRaw(b64 string) []byte {
	_, raw, _ := ParsePublic(b64)
	return raw
}

// Untrust removes the key called name (or with that id) and reports whether there was one. What it was allowed to
// approve goes with it, first: enrolled again, it is allowed nothing.
func Untrust(name string) (bool, error) {
	ks, err := Trusted()
	if err != nil {
		return false, err
	}
	for _, k := range append(ks, Key{Name: name}) {
		if k.Name == name || k.ID == name {
			if _, err := DisallowDestroyer(TouchKey, k.Name); err != nil {
				return false, err
			}
		}
	}
	found := false
	err = config.UpdateSmall(trustFile, func(old string) (string, error) {
		var keep []string
		for _, l := range strings.Split(old, "\n") {
			fs := strings.Fields(l)
			if len(fs) >= 2 && (fs[0] == name || fs[1] == name) {
				found = true
				continue
			}
			if strings.TrimSpace(l) != "" {
				keep = append(keep, l)
			}
		}
		if !found {
			return old, nil
		}
		if len(keep) == 0 {
			return "", nil
		}
		return strings.Join(keep, "\n") + "\n", nil
	})
	return found, err
}
