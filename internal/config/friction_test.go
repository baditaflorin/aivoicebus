package config

import (
	"os"
	"testing"
	"time"
)

// Only a plain cause word, a cli: or mcp: name and a message id are ever written: nothing free-form
// can reach the file, and AIVOICEBUS_USAGE=off stops it.
func TestNoteFrictionWritesWordsOnly(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("AIVOICEBUS_USAGE", "")
	NoteFriction("lap/claude.a1", "cli:send", "timeout", "") // not set up yet: no directory, nothing made
	if _, err := os.Stat(Dir()); !os.IsNotExist(err) {
		t.Fatalf("a failure on a machine that is not set up made %s (%v)", Dir(), err)
	}
	if err := os.MkdirAll(Dir(), 0o700); err != nil {
		t.Fatal(err)
	}
	NoteFriction("lap/claude.a1", "cli:send", "node:rate_sender", "0123456789")
	NoteFriction("lap/claude.a1", "cli:send", "timeout", "not an id")
	for _, bad := range [][2]string{
		{"cli:send", "could not send: the words"},
		{"cli:send", ""},
		{"cli:a b", "timeout"},
		{"send", "timeout"},
	} {
		NoteFriction("lap/claude.a1", bad[0], bad[1], "")
	}
	got := ReadUsage(time.Time{})
	if len(got) != 2 || got[0].Friction != "node:rate_sender" || got[0].Ref != "0123456789" || got[1].Ref != "" || got[0].Chars != 0 {
		t.Fatalf("lines = %+v", got)
	}
	t.Setenv("AIVOICEBUS_USAGE", "off")
	NoteFriction("lap/claude.a1", "cli:send", "timeout", "")
	if n := len(ReadUsage(time.Time{})); n != 2 {
		t.Errorf("wrote with the log off: %d lines", n)
	}
}
