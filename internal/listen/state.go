package listen

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/baditaflorin/aivoicebus/internal/config"
)

const (
	stateFile = "listen-state" // in the config directory
	lockFile  = "listen.lock"
)

// ErrRunning means another listener of this person already runs on this Mac.
var ErrRunning = errors.New("a listener is already running on this Mac (`aivoicebus listen status` shows it)")

// LoadState reads what the listener last saved; ok is false when it never did (or the file is not
// readable as a state, which counts the same).
func LoadState() (st State, ok bool) {
	d := config.Dir()
	if d == "" {
		return State{}, false
	}
	text, err := config.ReadSmall(filepath.Join(d, stateFile))
	if err != nil || strings.TrimSpace(text) == "" || json.Unmarshal([]byte(text), &st) != nil {
		return State{}, false
	}
	return st, true
}

// SaveState replaces the saved state (mode 0600, one small file).
func SaveState(st State) error {
	b, err := json.Marshal(st)
	if err != nil {
		return err
	}
	return config.UpdateSmall(stateFile, func(string) (string, error) { return string(b) + "\n", nil })
}

// ClearState removes the saved state and the lock file, for a listener that was uninstalled.
func ClearState() {
	if d := config.Dir(); d != "" {
		_ = os.Remove(filepath.Join(d, stateFile))
		_ = os.Remove(filepath.Join(d, lockFile))
	}
}

// Acquire takes the right to be this Mac's listener: two at once would tap twice for one message. The lock
// goes with the process, so one that crashed does not leave it held. release lets it go.
func Acquire() (release func(), err error) {
	d := config.Dir()
	if d == "" {
		return nil, errors.New("no home directory")
	}
	if err := os.MkdirAll(d, 0o700); err != nil {
		return nil, err
	}
	unlock, ok := config.Lock(filepath.Join(d, lockFile), 0)
	if !ok {
		return nil, ErrRunning
	}
	return unlock, nil
}

// Running reports whether a listener holds the lock now. It changes nothing: with no lock file there is none.
func Running() bool {
	d := config.Dir()
	if d == "" {
		return false
	}
	p := filepath.Join(d, lockFile)
	if _, err := os.Stat(p); err != nil {
		return false
	}
	unlock, ok := config.Lock(p, 0)
	if ok {
		unlock()
	}
	return !ok
}

// Age is how long ago st was written, and whether that is recent enough for the listener to be alive.
func (s State) Age(now time.Time) (time.Duration, bool) {
	age := now.Sub(s.Updated)
	return age, age <= 3*time.Minute
}
