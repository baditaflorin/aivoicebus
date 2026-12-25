package config

import (
	"encoding/json"
	"path/filepath"
	"time"
)

// NodeWatchFile records which of this machine's nodes stopped answering it while others did.
const NodeWatchFile = "node-watch.json"

const (
	// NodeCheckEvery is how often the nodes are looked at, at most.
	NodeCheckEvery = 15 * time.Minute
	// A node is down when it has been silent this long and through this many looks: a restart, an
	// update or one lost packet is not worth a person's attention.
	NodeDownAfter  = time.Hour
	NodeDownChecks = 3
)

// NodeWatch is what the looks at the nodes have found so far.
type NodeWatch struct {
	Checked time.Time              `json:"checked,omitzero"`
	Silent  map[string]NodeSilence `json:"silent,omitempty"` // by node URL
}

// NodeSilence is one node's silence: since when, and whether the person was told.
type NodeSilence struct {
	Since  time.Time `json:"since"`
	Checks int       `json:"checks"`
	Told   bool      `json:"told,omitempty"`
}

// LoadNodeWatch is the record; an empty one when there is none that can be read.
func LoadNodeWatch() NodeWatch {
	var w NodeWatch
	if d := Dir(); d != "" {
		if text, err := ReadSmall(filepath.Join(d, NodeWatchFile)); err == nil {
			_ = json.Unmarshal([]byte(text), &w)
		}
	}
	return w
}

// UpdateNodeWatch changes the record under its lock.
func UpdateNodeWatch(edit func(*NodeWatch)) error {
	return UpdateSmall(NodeWatchFile, func(old string) (string, error) {
		var w NodeWatch
		_ = json.Unmarshal([]byte(old), &w) // a damaged record starts again
		edit(&w)
		b, err := json.Marshal(w)
		return string(b) + "\n", err
	})
}

// Due reports whether the nodes are due for a look (a time in the future is no time at all).
func (w NodeWatch) Due(now time.Time) bool {
	return now.Sub(w.Checked) >= NodeCheckEvery || w.Checked.After(now)
}

// Note records one look: for each node, whether it answered. A silence ends when the node answers.
// When none answered, the fault is as likely this machine's network, and nothing is learned.
func (w *NodeWatch) Note(now time.Time, answered map[string]bool) {
	w.Checked = now
	anyUp := false
	for _, up := range answered {
		anyUp = anyUp || up
	}
	for u := range w.Silent {
		if up, asked := answered[u]; up || !asked {
			delete(w.Silent, u)
		}
	}
	if !anyUp {
		return
	}
	for u, up := range answered {
		if up {
			continue
		}
		if w.Silent == nil {
			w.Silent = map[string]NodeSilence{}
		}
		s := w.Silent[u]
		if s.Since.IsZero() {
			s.Since = now
		}
		s.Checks++
		w.Silent[u] = s
	}
}

// Untold are the nodes of urls that are down and that the person has not been told about, in the
// order of urls.
func (w NodeWatch) Untold(now time.Time, urls []string) []string {
	var out []string
	for _, u := range urls {
		if s, ok := w.Silent[u]; ok && !s.Told && s.Checks >= NodeDownChecks && now.Sub(s.Since) >= NodeDownAfter {
			out = append(out, u)
		}
	}
	return out
}
