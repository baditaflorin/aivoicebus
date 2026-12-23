//go:build !unix

package hook

import "errors"

const canRing = false // no named pipes to wait at: a turn that is over is answered in the app

func makeBell(string) error { return errors.ErrUnsupported }

var waitForBell = func(string) {}
var wakeNow = func(string) {}

func bellHeard(string) bool    { return false }
func ring(string, string) bool { return false }
func agentRuns(int) bool       { return false }
