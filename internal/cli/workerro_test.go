package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// readOnlyHome is a home with the installed binary, one allowed sender, a claude of the given help
// text first on PATH, and a project folder to read.
func readOnlyHome(t *testing.T, help string) (project string) {
	t.Helper()
	mesh(t)
	home := os.Getenv("HOME")
	bin := filepath.Join(home, ".local", "bin")
	project = filepath.Join(home, "project")
	for _, d := range []string{bin, project} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for name, script := range map[string]string{"aivoicebus": "#!/bin/sh\n", "claude": "#!/bin/sh\necho '" + help + "'\n"} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	old := secretsSandbox
	secretsSandbox = func(string) bool { return true }
	t.Cleanup(func() { secretsSandbox = old })
	if code, _, e := run(t, "", "worker", "allow", "add", "laptop-b"); code != 0 {
		t.Fatal(e)
	}
	return project
}

func TestReadOnlyWorkerInstall(t *testing.T) {
	project := readOnlyHome(t, "--restricted --tools")
	code, out, e := run(t, "", "worker", "install", "--agent", "claude", "--read-only", "--read-dir", project, "--dry-run")
	if code != 0 || !strings.Contains(out, "--read-only") || !strings.Contains(out, "--read-dir") || !strings.Contains(out, "project") {
		t.Fatalf("install: %d %q %q", code, out, e)
	}
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"--agent", "codex", "--read-only", "--read-dir", project}, "takes --agent claude"},
		{[]string{"--exec", "/bin/cat", "--read-only", "--read-dir", project}, "takes --agent claude"},
		{[]string{"--agent", "claude", "--read-only"}, "needs --read-dir"},
		{[]string{"--agent", "claude", "--read-only", "--read-dir", os.Getenv("HOME")}, "whole home directory"},
		{[]string{"--agent", "claude", "--read-only", "--read-dir", project, "--write"}, "does not go with"},
		{[]string{"--agent", "claude", "--read-only", "--read-dir", project, "--allow-unsigned"}, "does not go with"},
		{[]string{"--agent", "claude", "--read-only", "--read-dir", project, "--sandbox=false"}, "does not go with"},
		{[]string{"--agent", "claude", "--read-dir", project}, "goes with --read-only"},
	} {
		code, out, e := run(t, "", append([]string{"worker", "install", "--dry-run"}, tc.args...)...)
		if code == 0 || out != "" || !strings.Contains(e, tc.want) {
			t.Errorf("%q: code %d, out %q, err %q, want %q", tc.args, code, out, e, tc.want)
		}
	}
	// an agent does not switch this on for itself
	t.Setenv("AIVOICEBUS_AGENT", "claude")
	if code, _, e := run(t, "", "worker", "install", "--agent", "claude", "--read-only", "--read-dir", project, "--dry-run"); code == 0 || !strings.Contains(e, "is for the user") {
		t.Errorf("from an agent's session: %d %q", code, e)
	}
}

func TestReadOnlyWorkerRefusesAnOldClaudeAndNoSandbox(t *testing.T) {
	project := readOnlyHome(t, "--print --permission-mode")
	args := []string{"worker", "install", "--agent", "claude", "--read-only", "--read-dir", project, "--dry-run"}
	if code, _, e := run(t, "", args...); code == 0 || !strings.Contains(e, "has --restricted") {
		t.Errorf("an old claude: %d %q", code, e)
	}
	secretsSandbox = func(string) bool { return false }
	if code, _, e := run(t, "", args...); code == 0 || !strings.Contains(e, "needs the secrets sandbox") {
		t.Errorf("no sandbox: %d %q", code, e)
	}
}

func TestLaunchdState(t *testing.T) {
	for _, tc := range []struct {
		out    string
		up     bool
		detail string
	}{
		{"\tstate = running\n\tpid = 41\n\tlast exit code = 78: EX_CONFIG\n", true, "pid 41"},
		{"\tstate = spawn scheduled\n\tlast exit code = 78: EX_CONFIG\n", false, "state spawn scheduled, last exit 78"},
		{"\tstate = spawn scheduled\n\tlast exit code = 1\n", false, "state spawn scheduled"},
	} {
		if up, detail := launchdState(tc.out); up != tc.up || detail != tc.detail {
			t.Errorf("%q: %v %q, want %v %q", tc.out, up, detail, tc.up, tc.detail)
		}
	}
}

// A read-only run starts in an empty directory, without the person's keys in its environment, as
// the agent cut down to reading.
func TestReadOnlyWorkerRunsTheAgentCutDown(t *testing.T) {
	workerSetup(t, "desk")
	bin, project := t.TempDir(), t.TempDir()
	script := `#!/bin/sh
if [ "$1" = --help ]; then echo --restricted; exit 0; fi
cat >/dev/null
printf '{"type":"result","result":"files=%s sock=%s args=%s"}\n' "$(ls -A | wc -l | tr -d ' ')" "${SSH_AUTH_SOCK:-none}" "$(echo "$@" | grep -c -- '--restricted .*--tools Read,Grep,Glob')"
`
	if err := os.WriteFile(filepath.Join(bin, "claude"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("SSH_AUTH_SOCK", "/tmp/agent.sock")
	old := secretsSandbox
	secretsSandbox = func(string) bool { return true }
	t.Cleanup(func() { secretsSandbox = old })
	sendTask(t, boss, "lap", "is the build green?")
	code, out, e := runWorker(t, "--agent", "claude", "--read-only", "--read-dir", project)
	if code != 0 || !strings.Contains(e, "[aivoicebus] read-only: the run can read ") || strings.Contains(e, "preset claude") {
		t.Fatalf("worker: %d\n%s\n%s", code, out, e)
	}
	if in := inboxOf(t, boss); !strings.Contains(in, "files=0 sock=none args=1") {
		t.Errorf("the answer: %s", in)
	}
}
