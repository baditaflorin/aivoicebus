package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestATurnsStartIsFoundOnceAndOnlyOnce(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t0 := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	NoteTurnStart("claude\x00s1", t0)
	if _, ok := TakeTurnStart("claude\x00s2"); ok {
		t.Fatal("another session's start was found")
	}
	got, ok := TakeTurnStart("claude\x00s1")
	if !ok || !got.Equal(t0) {
		t.Fatalf("the start noted was not given back: %v %v", got, ok)
	}
	if _, ok := TakeTurnStart("claude\x00s1"); ok {
		t.Fatal("a turn is measured once: the record must be gone after it is taken")
	}
}

func TestANewPromptReplacesTheStartOfTheSameSession(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t0 := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	NoteTurnStart("k", t0)
	NoteTurnStart("k", t0.Add(time.Minute))
	if got, _ := TakeTurnStart("k"); !got.Equal(t0.Add(time.Minute)) {
		t.Fatalf("the latest prompt starts the turn: %v", got)
	}
}

func TestNoSessionMeansNoRecord(t *testing.T) {
	h := t.TempDir()
	t.Setenv("HOME", h)
	NoteTurnStart("", time.Now())
	if _, ok := TakeTurnStart(""); ok {
		t.Fatal("a hook told no session has nothing to pair a start with")
	}
	if _, err := os.Stat(filepath.Join(h, ".config", "aivoicebus", TurnsDir)); err == nil {
		t.Fatal("no directory should be made for a record that is not kept")
	}
}

// A session id is the tool's to choose, so it must never become a path.
func TestASessionIdNeverBecomesAPath(t *testing.T) {
	h := t.TempDir()
	t.Setenv("HOME", h)
	NoteTurnStart("claude\x00../../../etc/passwd", time.Now())
	es, err := os.ReadDir(filepath.Join(h, ".config", "aivoicebus", TurnsDir))
	if err != nil || len(es) != 1 {
		t.Fatalf("one file in the turns directory: %v %v", es, err)
	}
	if n := es[0].Name(); strings.ContainsAny(n, "./") || len(n) != 16 {
		t.Fatalf("the file is named by a hash, not by the id: %q", n)
	}
	if _, err := os.Stat(filepath.Join(h, "etc")); err == nil {
		t.Fatal("the id escaped the directory")
	}
}

func TestTheRecordOfATurnThatNeverEndedIsSweptWhenAnotherStarts(t *testing.T) {
	h := t.TempDir()
	t.Setenv("HOME", h)
	now := time.Now()
	NoteTurnStart("old", now.Add(-10*24*time.Hour))
	NoteTurnStart("recent", now.Add(-time.Hour))
	dir := filepath.Join(h, ".config", "aivoicebus", TurnsDir)
	es, _ := os.ReadDir(dir)
	for _, e := range es { // the files' own times are what the sweep reads
		mod := now.Add(-time.Hour)
		if p := turnPath("old"); filepath.Join(dir, e.Name()) == p {
			mod = now.Add(-10 * 24 * time.Hour)
		}
		if err := os.Chtimes(filepath.Join(dir, e.Name()), mod, mod); err != nil {
			t.Fatal(err)
		}
	}
	NoteTurnStart("new", now)
	if _, ok := TakeTurnStart("old"); ok {
		t.Fatal("a ten-day-old start should have been swept")
	}
	if _, ok := TakeTurnStart("recent"); !ok {
		t.Fatal("an hour-old start must stay")
	}
}

func TestAGapLetsOneTapThroughAndHoldsTheNextForItsLength(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t0 := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	if !ClaimGap("agent-done", 2*time.Second, t0) {
		t.Fatal("the first tap passes")
	}
	if ClaimGap("agent-done", 2*time.Second, t0.Add(1900*time.Millisecond)) {
		t.Fatal("a second tap inside the gap, from another process, is the same tap")
	}
	if !ClaimGap("agent-approval", 2*time.Second, t0.Add(time.Second)) {
		t.Fatal("another event has its own gap")
	}
	if !ClaimGap("agent-done", 2*time.Second, t0.Add(2*time.Second)) {
		t.Fatal("after the gap the next tap passes")
	}
	if !ClaimGap("agent-done", 2*time.Second, t0.Add(-time.Hour)) {
		t.Fatal("a clock that went back must not hold taps for an hour")
	}
}

func TestTheRecordsNeverFailForWhatTheyCannotKeep(t *testing.T) {
	home := filepath.Join(t.TempDir(), "a-file-not-a-home")
	if err := os.WriteFile(home, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home) // nothing can be created under it
	NoteTurnStart("k", time.Now())
	if _, ok := TakeTurnStart("k"); ok {
		t.Fatal("nothing could be written, so nothing can be found")
	}
	if !ClaimGap("done", time.Second, time.Now()) || !ClaimGap("done", time.Second, time.Now()) {
		t.Fatal("a gap that cannot be recorded lets the tap through: it is best effort")
	}
	if !ClaimGap("", time.Second, time.Now()) || !ClaimGap("../x", time.Second, time.Now()) {
		t.Fatal("an unusable name lets the tap through")
	}
}
