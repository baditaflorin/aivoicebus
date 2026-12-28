package hook

import (
	"os"
	"os/exec"
	"strings"
)

// startSSHKeyPublication is detached so an unavailable node never delays a session.
// publish --auto serializes and rate-limits the actual write on this machine.
func startSSHKeyPublication() {
	if os.Getenv("AIVOICEBUS_ME") != "" || os.Getenv("AIVOICEBUS_SSH_PUBLIC_KEY") == "off" {
		return
	}
	startSelf("ssh-keys", "publish", "--auto")
}

// startSelf runs this binary with args as a process of its own that nobody waits for. A test binary
// is not one to run.
func startSelf(args ...string) {
	exe, err := os.Executable()
	if err != nil || strings.HasSuffix(exe, ".test") {
		return
	}
	cmd := exec.Command(exe, args...)
	cmd.Stdin = nil
	cmd.Stdout = nil
	cmd.Stderr = nil
	detach(cmd)
	if cmd.Start() == nil {
		_ = cmd.Process.Release()
	}
}
