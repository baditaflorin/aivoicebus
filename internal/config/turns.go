package config

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Two tiny records the hooks of `aivoicebus sound hooks` keep between their runs. Each hook is a process of
// its own that ends at once, so what one run learns, the next finds in a file: when the turn of an agent's
// session began, and when a tap of an event last sounded. Both are best effort, like the sound itself: a
// file that cannot be read or written means "no record", never an error, and never a failed hook.

// TurnsDir is where the start of each running turn is kept, inside Dir(). `aivoicebus uninstall` removes it.
const TurnsDir = "turns"

// GapPrefix starts the name of each file ClaimGap keeps, inside Dir().
const GapPrefix = "gap-"

// turnKeep is how long the record of a turn that never ended is kept: a session closed in the middle of a
// turn leaves one behind, and the next prompt of any session sweeps what is older.
const turnKeep = 7 * 24 * time.Hour

func turnPath(key string) string {
	d := Dir()
	if d == "" || key == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(key)) // a session's id is the tool's to choose: only its hash becomes a file name
	return filepath.Join(d, TurnsDir, hex.EncodeToString(sum[:8]))
}

// NoteTurnStart records that the turn of the agent session key began at t, and sweeps the records of turns
// that never ended. A key that is empty (a hook told no session) is not recorded.
func NoteTurnStart(key string, t time.Time) {
	p := turnPath(key)
	if p == "" {
		return
	}
	dir := filepath.Dir(p)
	if os.MkdirAll(dir, 0o700) != nil {
		return
	}
	if es, err := os.ReadDir(dir); err == nil {
		for _, e := range es {
			if fi, err := e.Info(); err == nil && fi.Mode().IsRegular() && t.Sub(fi.ModTime()) > turnKeep {
				_ = os.Remove(filepath.Join(dir, e.Name()))
			}
		}
	}
	writeTime(dir, p, t)
}

// TakeTurnStart returns when the turn of session key began and removes the record, so that a turn is
// measured once: a turn nobody started with a prompt (a background task waking the session) has none and is
// not mistaken for the one before it. ok is false when there is no record.
func TakeTurnStart(key string) (t time.Time, ok bool) {
	p := turnPath(key)
	if p == "" {
		return time.Time{}, false
	}
	t, ok = readTime(p)
	if ok {
		_ = os.Remove(p)
	}
	return t, ok
}

// ClaimGap says whether the event name may sound at t: false when another process of this machine let it sound
// less than gap before, the one tap that several sessions finishing together are. When it is true the claim is
// recorded. Two processes that look at the same instant may both be told true.
func ClaimGap(name string, gap time.Duration, t time.Time) bool {
	d := Dir()
	if d == "" || name == "" || strings.ContainsAny(name, `/\`+"\x00") {
		return true
	}
	p := filepath.Join(d, GapPrefix+name)
	if last, ok := readTime(p); ok {
		if since := t.Sub(last); since >= 0 && since < gap {
			return false
		}
	}
	if os.MkdirAll(d, 0o700) == nil {
		writeTime(d, p, t)
	}
	return true
}

func readTime(path string) (time.Time, bool) {
	text, err := ReadSmall(path)
	if err != nil {
		return time.Time{}, false
	}
	ns, err := strconv.ParseInt(strings.TrimSpace(text), 10, 64)
	if err != nil {
		return time.Time{}, false
	}
	return time.Unix(0, ns), true
}

// writeTime stores t at path through a file of its own name and a rename, so two processes never write one file.
func writeTime(dir, path string, t time.Time) {
	f, err := os.CreateTemp(dir, ".time-*") // mode 0600
	if err != nil {
		return
	}
	_, werr := f.WriteString(strconv.FormatInt(t.UnixNano(), 10) + "\n")
	if cerr := f.Close(); werr != nil || cerr != nil || os.Rename(f.Name(), path) != nil {
		_ = os.Remove(f.Name())
	}
}
