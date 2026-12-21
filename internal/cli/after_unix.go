//go:build unix

package cli

import (
	"os"
	"os/signal"
	"syscall"
	"time"
)

// afterSignals are the signals this process catches while the command runs, to pass them on: the ones that ask
// it to end, and the two a program may take for its own use (dd prints its progress on SIGUSR1).
var afterSignals = []os.Signal{syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP, syscall.SIGQUIT, syscall.SIGUSR1, syscall.SIGUSR2}

// hasControllingTerminal says whether this process has a terminal of its own. A terminal delivers ^C and ^\ to
// every process in the foreground group, the command included, so passing them on would be a second ^C, which
// many programs take as "stop now, do not clean up".
func hasControllingTerminal() bool {
	f, err := os.OpenFile("/dev/tty", os.O_RDWR, 0)
	if err != nil {
		return false
	}
	f.Close()
	return true
}

// raiseOnSelf ends this process as sig does, so that whatever started it sees that it died of the signal: a shell
// that ran it in a loop ends the loop on ^C only then. If the signal is ignored here it comes to nothing and the
// caller exits with the code it has.
func raiseOnSelf(sig syscall.Signal) {
	signal.Reset(sig)
	_ = syscall.Kill(os.Getpid(), sig)
	time.Sleep(200 * time.Millisecond) // the signal is delivered to a thread of this process a moment after kill returns
}
