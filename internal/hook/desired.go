package hook

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/baditaflorin/aivoicebus/internal/config"
	"github.com/baditaflorin/aivoicebus/internal/msg"
	"github.com/baditaflorin/aivoicebus/internal/view"
	"github.com/baditaflorin/aivoicebus/internal/wants"
)

// What each machine should have (msg/desired.go): the session start compares this machine with the
// records it read and, when something is missing, says it in one line. It installs and runs nothing a
// record names.

const (
	// desiredEvery is how often the same missing things are said again on one machine.
	desiredEvery = 24 * time.Hour
	desiredShown = 4
	// desiredNameRunes is the most of one condition the line shows.
	desiredNameRunes = 60
	desiredTold      = "desired-told"
)

// splitDesired takes the records out of ms.
func splitDesired(ms []msg.Message) (left, records []msg.Message) {
	for _, m := range ms {
		if _, ok := msg.DesiredOf(m); ok {
			records = append(records, m)
		} else {
			left = append(left, m)
		}
	}
	return left, records
}

// desiredLine is the line for what is missing here, or "": nothing is missing, quiet hours, or the same
// was said within desiredEvery. A record names only the fixed vocabulary, so the line holds none of a
// peer's prose.
func desiredLine(env wants.Env, records []msg.Message, now time.Time, quiet bool) string {
	if quiet || len(records) == 0 {
		return ""
	}
	var names, conds []string
	unchecked := 0
	for _, w := range wants.Desired(env, records, now) {
		switch {
		case w.Met:
			continue
		case w.Unchecked:
			unchecked++
			continue
		}
		conds = append(conds, w.Cond.String())
		name := w.Cond.String()
		if w.Cond.Kind == msg.CondTool {
			if w.Found == "" {
				name += " (not found)"
			} else {
				name += " (has " + w.Found + ")"
			}
		}
		names = append(names, view.OneLine(name, desiredNameRunes)) // a service label may be long
	}
	if len(names) == 0 || !desiredDue(conds, now) {
		return ""
	}
	n := len(names)
	if n > desiredShown {
		names = append(names[:desiredShown], fmt.Sprintf("+%d more", n-desiredShown))
	}
	line := fmt.Sprintf("[aivoicebus] This machine lacks %d thing(s) it should have: %s", n, strings.Join(names, ", "))
	if unchecked > 0 {
		line += fmt.Sprintf(" (and %d it cannot check)", unchecked)
	}
	return line + ". Tell the user in one line; install nothing unless they ask. `aivoicebus desired` lists them."
}

// desiredDue reports whether missing is news here, and notes that it was said. It is none while all of
// it was said within desiredEvery: a tool that could not be asked this time drops out of the list and
// comes back, which is no change to tell.
func desiredDue(missing []string, now time.Time) bool {
	dir := config.Dir()
	if dir == "" {
		return true
	}
	path := filepath.Join(dir, desiredTold)
	var prev struct {
		Missing string    `json:"missing"`
		At      time.Time `json:"at"`
	}
	if b, err := os.ReadFile(path); err == nil && json.Unmarshal(b, &prev) == nil && !prev.At.After(now) && now.Sub(prev.At) < desiredEvery {
		said := strings.Fields(prev.Missing)
		if !slices.ContainsFunc(missing, func(c string) bool { return !slices.Contains(said, c) }) {
			return false
		}
	}
	prev.Missing, prev.At = strings.Join(missing, " "), now
	if b, err := json.Marshal(prev); err == nil && os.MkdirAll(dir, 0o700) == nil {
		_ = os.WriteFile(path, b, 0o600)
	}
	return true
}
