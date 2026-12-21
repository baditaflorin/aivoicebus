//go:build !unix

package cli

import (
	"os"
	"syscall"
)

var afterSignals = []os.Signal{os.Interrupt, syscall.SIGTERM}

func hasControllingTerminal() bool { return false }

func raiseOnSelf(syscall.Signal) {}
