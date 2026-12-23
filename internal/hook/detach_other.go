//go:build !unix

package hook

import "os/exec"

func detach(*exec.Cmd) {}

// alive cannot be told here: the watcher's lock keeps it to one.
func alive(int) bool { return false }
