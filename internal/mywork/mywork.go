// Package mywork is this machine's note of which tasks its sessions took, and in which repository,
// so that the session that works there next can be told what was left unfinished. It holds ids only:
// what the task was and how far it got are read from the nodes, which may also say it is over.
package mywork

import (
	"encoding/json"
	"slices"
	"time"

	"github.com/baditaflorin/aivoicebus/internal/config"
	"github.com/baditaflorin/aivoicebus/internal/msg"
)

const (
	file = "my-work.json"
	// Keep is how long a note lives: a claim its session says nothing about for msg.ClaimLapse is open
	// again anyway, so this only bounds the file.
	Keep = 72 * time.Hour
	kept = 50
)

// Task is one task a session on this machine took.
type Task struct {
	Me     string    `json:"me"`
	Repo   string    `json:"repo"`
	Origin string    `json:"origin,omitempty"`
	ID     string    `json:"id"`
	At     time.Time `json:"at"`
}

// Tasks is the notes that are still young enough to matter, oldest first.
func Tasks() []Task {
	dir := config.Dir()
	if dir == "" {
		return nil
	}
	text, err := config.ReadSmall(dir + "/" + file)
	if err != nil {
		return nil
	}
	return slices.DeleteFunc(decode(text), func(t Task) bool { return time.Since(t.At) > Keep })
}

func decode(text string) (ts []Task) {
	_ = json.Unmarshal([]byte(text), &ts) // a note that cannot be read is no note
	return ts
}

func edit(change func([]Task) []Task) {
	_ = config.UpdateSmall(file, func(old string) (string, error) {
		ts := slices.DeleteFunc(change(decode(old)), func(t Task) bool { return time.Since(t.At) > Keep })
		if len(ts) == 0 && old == "" {
			return old, nil
		}
		b, err := json.Marshal(ts[max(0, len(ts)-kept):])
		return string(b) + "\n", err
	})
}

// Drop forgets me's note on the task id.
func Drop(me, id string) {
	if len(Tasks()) == 0 {
		return
	}
	edit(func(ts []Task) []Task {
		return slices.DeleteFunc(ts, func(t Task) bool { return t.Me == me && t.ID == id })
	})
}

// Sent notes what m, which a node just accepted, says about a task: a claim or a state that takes it
// on is noted, an answer, an end or a final state forgets it. labels are asked for only when needed
// (they cost a look at the repository).
func Sent(m msg.Message, labels func() msg.Labels) {
	if m.Re == "" || msg.IsHuman(m.From) {
		return
	}
	take := m.Kind == msg.KindClaim
	switch m.Kind {
	case msg.KindAnswer, msg.KindEnd:
		Drop(m.From, m.Re)
		return
	case msg.KindProgress:
		state, _, ok := msg.StateOf(m)
		if !ok {
			return
		}
		if msg.FinalState(state) {
			Drop(m.From, m.Re)
			return
		}
		take = state != msg.StateOffered
	}
	if !take {
		return
	}
	l := labels()
	if l["repo"] == "" {
		return
	}
	edit(func(ts []Task) []Task {
		ts = slices.DeleteFunc(ts, func(t Task) bool { return t.Me == m.From && t.ID == m.Re })
		return append(ts, Task{Me: m.From, Repo: l["repo"], Origin: l["origin"], ID: m.Re, At: time.Now().UTC()})
	})
}
