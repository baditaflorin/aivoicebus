package cli

import (
	"os"
	"os/exec"
	"strings"

	"github.com/baditaflorin/aivoicebus/internal/outbox"
	"github.com/baditaflorin/aivoicebus/internal/worker"
)

// The flags of `worker --read-only`, shared by `worker` and `worker install` (worker/readonly.go
// says what the mode is).

// dirList is a flag given once for each folder.
type dirList []string

func (d *dirList) String() string     { return strings.Join(*d, ", ") }
func (d *dirList) Set(v string) error { *d = append(*d, v); return nil }

const (
	readOnlyUsage = "answer only by reading: an agent with no tool that writes, runs commands or reaches the network, over the --read-dir folders, without your settings, MCP servers or keys (--agent claude only; signed tasks only)"
	readDirUsage  = "with --read-only: a folder the run may read (give it once for each); not your home directory, nor one that holds secrets"
)

// secretsSandbox reports whether this system can keep a run from the user's secrets; a variable so
// tests can say.
var secretsSandbox = func(home string) bool {
	_, _, ok := worker.Sandboxed([]string{"true"}, home)
	return ok
}

// readOnlyMode checks what was asked with --read-only and returns the folders by their real paths
// (nil when the mode is off).
func readOnlyMode(cmd string, on bool, dirs dirList, agent, execT string, write, allowUnsigned, sandbox bool) ([]string, error) {
	if !on {
		if len(dirs) > 0 {
			return nil, outbox.Usagef("--read-dir goes with --read-only")
		}
		return nil, nil
	}
	if err := personOnly(cmd + " --read-only"); err != nil {
		return nil, err
	}
	switch {
	case strings.ToLower(agent) != "claude" || execT != "":
		return nil, outbox.Usagef("--read-only takes --agent claude: it is the one whose tools can be cut down to reading, and --exec could be anything")
	case write || allowUnsigned || !sandbox:
		return nil, outbox.Usagef("--read-only does not go with --write, --allow-unsigned or --sandbox=false")
	case len(dirs) == 0:
		return nil, outbox.Usagef("--read-only needs --read-dir FOLDER (once for each): the run reads there and nowhere else")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	if !secretsSandbox(home) {
		return nil, outbox.Usagef("--read-only needs the secrets sandbox, and there is none here (sandbox-exec on macOS, bubblewrap on Linux)")
	}
	var out []string
	for _, d := range dirs {
		real, err := worker.CheckReadDir(d, home)
		if err != nil {
			return nil, outbox.Usagef("%v", err)
		}
		out = append(out, real)
	}
	return out, nil
}

// readOnlyAgent refuses an agent CLI too old to be cut down to reading: it must list the flag.
func readOnlyAgent(path string) error {
	out, err := exec.Command(path, "--help").CombinedOutput()
	if err != nil || !strings.Contains(string(out), worker.ReadOnlyFlag) {
		return outbox.Usagef("--read-only needs a Claude Code that has %s, and %s has none: ask the user to update it, or to put a newer claude first on PATH", worker.ReadOnlyFlag, path)
	}
	return nil
}
