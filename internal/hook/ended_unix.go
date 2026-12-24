//go:build unix

package hook

import (
	"os"
	"syscall"
	"time"
)

// The bell is a named pipe. The hook that waits holds it open, so the listener can see that somebody listens, and a
// hundred idle sessions cost a hundred sleeping shells: nothing of them polls.

const canRing = true

// bellWait blocks on the pipe $1. An empty line ends it in silence; any other line is what the agent is woken with
// (exit status 2 of an asyncRewake hook).
const bellWait = `exec 3<>"$1" || exit 0; IFS= read -r t <&3 || exit 0; [ -n "$t" ] || exit 0; printf '%s\n' "$t" >&2; exit 2`

func makeBell(path string) error {
	if err := syscall.Mkfifo(path, 0o600); err != nil && err != syscall.EEXIST {
		return err
	}
	return nil
}

// waitForBell turns this process into the shell that waits; a variable so tests stay what they are.
var waitForBell = func(path string) {
	_ = syscall.Exec("/bin/sh", []string{"sh", "-c", bellWait, "aivoicebus-bell", path}, os.Environ())
}

// wakeNow wakes the agent from the hook itself, as the shell that waits does; a variable so tests go on.
var wakeNow = func(text string) {
	_, _ = os.Stderr.WriteString(text + "\n")
	os.Exit(2)
}

// openBell opens the pipe for writing; it fails when nobody holds the other end.
func openBell(path string) *os.File {
	fd, err := syscall.Open(path, syscall.O_WRONLY|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
	if err != nil {
		return nil
	}
	return os.NewFile(uintptr(fd), path)
}

func bellHeard(path string) bool {
	f := openBell(path)
	if f == nil {
		return false
	}
	f.Close()
	return true
}

// ring sends one line to whoever waits at path; "" sends them away.
func ring(path, line string) bool {
	f := openBell(path)
	if f == nil {
		return false
	}
	defer f.Close()
	_ = f.SetWriteDeadline(time.Now().Add(time.Second))
	_, err := f.WriteString(line + "\n")
	return err == nil
}

func agentRuns(pid int) bool { return pid > 1 && syscall.Kill(pid, 0) != syscall.ESRCH }
