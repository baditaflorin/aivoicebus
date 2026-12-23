package config

import (
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"os"
	"strconv"
	"strings"
)

// Deliver is the one setting for showing messages to a session while it works (internal/hook, moment.go):
// off (the default: there is no file), shadow (decide and write it down, show nothing) or on. Share is the
// percentage of sessions that `on` holds for, picked by a hash of the session id; the others stay in shadow.
type Deliver struct {
	Mode  string
	Share int
}

// The modes of Deliver.
const (
	DeliverOff    = "off"
	DeliverShadow = "shadow"
	DeliverOn     = "on"
)

const deliverFile = "deliver"

// DeliverDir is where the hooks keep what waits for each working session, and the log of what they decided.
func DeliverDir() string {
	if d := Dir(); d != "" {
		return d + "/deliver.d"
	}
	return ""
}

// LoadDeliver reads the setting. No file, or one that says nothing this release knows, is off.
func LoadDeliver() Deliver {
	d := Dir()
	if d == "" {
		return Deliver{Mode: DeliverOff}
	}
	return LoadDeliverFrom(d)
}

// LoadDeliverFrom is LoadDeliver for the config directory dir.
func LoadDeliverFrom(dir string) Deliver {
	b, _ := os.ReadFile(dir + "/" + deliverFile)
	d, err := ParseDeliver(strings.TrimSpace(string(b)))
	if err != nil {
		return Deliver{Mode: DeliverOff}
	}
	return d
}

// ParseDeliver reads "off", "shadow", "on" or "on 25".
func ParseDeliver(s string) (Deliver, error) {
	mode, share, has := strings.Cut(s, " ")
	d := Deliver{Mode: mode, Share: 100}
	switch mode {
	case DeliverOn:
		if has {
			n, err := strconv.Atoi(strings.TrimSpace(share))
			if err != nil || n < 1 || n > 100 {
				return Deliver{}, fmt.Errorf("%q is not a share of sessions from 1 to 100", share)
			}
			d.Share = n
		}
		return d, nil
	case DeliverOff, DeliverShadow:
		if !has {
			return Deliver{Mode: mode}, nil
		}
	}
	return Deliver{}, fmt.Errorf("%q is not off, shadow or on", s)
}

func (d Deliver) String() string {
	if d.Mode == DeliverOn && d.Share < 100 {
		return fmt.Sprintf("on %d", d.Share)
	}
	return d.Mode
}

// For is the mode session id works under.
func (d Deliver) For(id string) string {
	if d.Mode != DeliverOn || d.Share >= 100 {
		return d.Mode
	}
	h := sha256.Sum256([]byte("aivoicebus deliver " + id))
	if int(binary.BigEndian.Uint32(h[:4])%100) < d.Share {
		return DeliverOn
	}
	return DeliverShadow
}

// SaveDeliver stores the setting; off removes the file, which every hook looks for first.
func SaveDeliver(d Deliver) error {
	dir := Dir()
	if dir == "" {
		return fmt.Errorf("no home directory to keep settings in")
	}
	return writeOrRemove(dir+"/"+deliverFile, d.Mode != DeliverOff, d.String()+"\n")
}
