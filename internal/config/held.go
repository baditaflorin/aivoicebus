package config

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"time"
)

// Messages held back from agents (msg.HoldReason), and the ones the person released. Ids and
// reasons only; the text stays on the nodes.

const (
	heldFile     = "held.jsonl"
	releasedFile = "released"
)

// Held is one message held back from agents.
type Held struct {
	ID     string    `json:"id"`
	Reason string    `json:"reason"`
	At     time.Time `json:"at"`
	// Expired: its life had ended before anything here read it, so it was only met in a list of old mail.
	// It is kept from agents all the same, and nothing waits for the person.
	Expired bool `json:"expired,omitempty"`
	// A version in a thread's shared space (Kind "share"): its thread and name. ID is then the
	// first ten hex digits of the version's id.
	Kind   string `json:"kind,omitempty"`
	Thread string `json:"thread,omitempty"`
	Name   string `json:"name,omitempty"`
}

// NoteHeld records that message id, whose life ends at end (zero: it has none), was held back. Once: a
// later look at the same message changes only a record that end shows was too late when it was made.
func NoteHeld(id, reason string, end time.Time) { noteHeld(Held{ID: id, Reason: reason}, end) }

// NoteHeldShare records that a version of name in thread's shared space was held back, once.
func NoteHeldShare(id, reason, thread, name string) {
	noteHeld(Held{ID: id, Reason: reason, Kind: "share", Thread: thread, Name: name}, time.Time{})
}

func noteHeld(h Held, end time.Time) {
	h.At = time.Now().UTC()
	known := false
	for _, old := range ReadHeld() {
		if old.ID == h.ID {
			h, known = old, true
		}
	}
	// Against the moment it was first noted, by this machine's own clock: one that was live then keeps
	// waiting for the person however old it is now.
	late := !end.IsZero() && end.Before(h.At)
	if known && (h.Expired || !late) {
		return
	}
	h.Expired = late
	if os.MkdirAll(Dir(), 0o700) != nil {
		return
	}
	f, err := os.OpenFile(filepath.Join(Dir(), heldFile), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	b, _ := json.Marshal(h)
	_, _ = f.Write(append(b, '\n'))
}

// ReadHeld lists what was held, oldest first, each once: a later line about the same id replaces the first.
func ReadHeld() []Held {
	f, err := os.Open(filepath.Join(Dir(), heldFile))
	if err != nil {
		return nil
	}
	defer f.Close()
	var out []Held
	at := map[string]int{}
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		var h Held
		if json.Unmarshal(sc.Bytes(), &h) != nil {
			continue
		}
		if i, ok := at[h.ID]; ok {
			out[i] = h
			continue
		}
		at[h.ID] = len(out)
		out = append(out, h)
	}
	return out
}

// HeldWaiting is what was held and still waits for the person: neither released nor expired before
// anything here read it.
func HeldWaiting() []Held {
	var out []Held
	for _, h := range ReadHeld() {
		if !h.Expired && !Released(h.ID) {
			out = append(out, h)
		}
	}
	return out
}

// Released reports whether the person released id.
func Released(id string) bool {
	b, _ := os.ReadFile(filepath.Join(Dir(), releasedFile))
	for _, line := range splitLines(string(b)) {
		if line == id {
			return true
		}
	}
	return false
}

// Release lets agents see id.
func Release(id string) error {
	if err := os.MkdirAll(Dir(), 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(filepath.Join(Dir(), releasedFile), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = f.WriteString(id + "\n")
	return err
}
