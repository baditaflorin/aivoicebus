package config

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestOnlyHeldMailThatWasLiveWaitsForThePerson(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	now := time.Now()
	NoteHeld("live", "x", now.Add(time.Hour))
	NoteHeld("no end", "x", time.Time{})
	NoteHeld("late", "x", now.Add(-time.Hour))
	NoteHeldShare("share", "x", "t", "n")
	if got := ids(HeldWaiting()); got != "live,no end,share" {
		t.Errorf("waiting: %s", got)
	}
	if got := ids(ReadHeld()); got != "live,no end,late,share" { // kept: a forged message must not be able to leave no trace
		t.Errorf("all: %s", got)
	}
	if err := Release("live"); err != nil {
		t.Fatal(err)
	}
	if got := ids(HeldWaiting()); got != "no end,share" {
		t.Errorf("after a release: %s", got)
	}
}

// A message noted while it was live keeps waiting however often it is listed after it expired; one noted before
// this was looked at leaves once its end shows that it was too late already.
func TestAHeldRecordIsJudgedByWhenItWasFirstNoted(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	old := `{"id":"seen live","reason":"x","at":"2026-10-17T20:00:00Z"}
{"id":"seen late","reason":"x","at":"2026-12-22T20:00:00Z"}
`
	if err := os.MkdirAll(Dir(), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(Dir(), heldFile), []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	end := time.Date(2026, 10, 18, 20, 0, 0, 0, time.UTC)
	for range 3 {
		NoteHeld("seen live", "x", end)
		NoteHeld("seen late", "x", end)
	}
	NoteHeld("seen late", "x", time.Now().Add(time.Hour)) // a later date does not bring it back
	if got := ids(HeldWaiting()); got != "seen live" {
		t.Errorf("waiting: %s", got)
	}
	if hs := ReadHeld(); len(hs) != 2 || !hs[1].Expired || hs[1].At.Month() != time.December {
		t.Errorf("records: %+v", hs)
	}
}

func ids(hs []Held) string {
	s := ""
	for i, h := range hs {
		if i > 0 {
			s += ","
		}
		s += h.ID
	}
	return s
}
