package cli

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// fakeSSH puts script in front of PATH as `ssh`, and shortens the deadline of a call.
func fakeSSH(t *testing.T, script string) (dir string) {
	t.Helper()
	dir = t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "ssh"), []byte("#!/bin/sh\n"+script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	old := sshDeadline
	sshDeadline = 200 * time.Millisecond
	t.Cleanup(func() { sshDeadline = old })
	return dir
}

// ssh -t has the terminal in raw mode and only ssh puts it back: a person who takes long to type is not cut off.
func TestTheSSHCallWithThePersonsTerminalHasNoDeadline(t *testing.T) {
	dir := fakeSSH(t, `printf '%s\n' "$@" > "$(dirname "$0")/args"; sleep 1`)
	if _, err := overSSH("air", "true", true, Streams{In: strings.NewReader(""), Out: io.Discard, Err: io.Discard}); err != nil {
		t.Fatal("cut off:", err)
	}
	args, err := os.ReadFile(filepath.Join(dir, "args"))
	if err != nil || !strings.HasPrefix(string(args), "-t\n") || !strings.Contains(string(args), "ServerAliveInterval=") {
		t.Fatalf("nothing ends a connection that died: %q %v", args, err)
	}
}

// The other call may be at a password prompt, with echo off: at its deadline ssh is asked to end, so it can restore that.
func TestTheSSHCallWithoutATerminalIsAskedToEndBeforeItIsKilled(t *testing.T) {
	dir := fakeSSH(t, `trap 'kill $p; : > "$(dirname "$0")/asked"; exit 1' TERM; sleep 30 & p=$!; wait`)
	start := time.Now()
	if _, err := overSSH("air", "true", false, Streams{In: strings.NewReader(""), Out: io.Discard, Err: io.Discard}); err == nil {
		t.Fatal("a call past its deadline succeeded")
	}
	if _, err := os.Stat(filepath.Join(dir, "asked")); err != nil {
		t.Fatal("ssh was killed without being asked to end:", err)
	}
	if d := time.Since(start); d > 15*time.Second {
		t.Fatal("the deadline did not hold:", d)
	}
}
