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
	exe, err := os.Executable()
	if err != nil || strings.HasSuffix(exe, ".test") {
		return
	}
	cmd := exec.Command(exe, "ssh-keys", "publish", "--auto")
	cmd.Stdin = nil
	cmd.Stdout = nil
	cmd.Stderr = nil
	detach(cmd)
	if cmd.Start() == nil {
		_ = cmd.Process.Release()
	}
}
