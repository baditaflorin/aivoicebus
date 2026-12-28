package wants

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/baditaflorin/aivoicebus/internal/msg"
)

func listTools(t *testing.T, home string, names string) {
	t.Helper()
	cfg := filepath.Join(home, ".config", "aivoicebus")
	if err := os.MkdirAll(cfg, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cfg, "tools"), []byte(names+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}

// compared is what this machine says of one desired condition.
func compared(t *testing.T, budget time.Duration, s string) Want {
	t.Helper()
	ws := Desired(LocalWithin(budget), []msg.Message{{ID: "0123456789", At: time.Now(), Body: msg.DesiredTag + " " + s}}, time.Now())
	if len(ws) != 1 {
		t.Fatalf("%q: %+v", s, ws)
	}
	return ws[0]
}

// A tool that only this session's PATH has (a virtualenv, a version manager) says nothing of the
// machine: what the machine's other sessions run is what counts.
func TestASessionsPathDoesNotSettleForTheMachine(t *testing.T) {
	home, dir := toolHome(t)
	local, venv := filepath.Join(home, ".local", "bin"), t.TempDir()
	if err := os.MkdirAll(local, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", venv+string(os.PathListSeparator)+dir)
	fakeTool(t, local, "python3", "Python 3.9.6")
	fakeTool(t, venv, "python3", "Python 3.13.1")
	if met(t, "tool:python3>=3.13") || !met(t, "tool:python3>=3.9") {
		t.Error("the machine's python3 is 3.9.6")
	}
	listTools(t, home, "onlyinvenv")
	ran := fakeTool(t, venv, "onlyinvenv", "onlyinvenv 2.0.0")
	if met(t, "tool:onlyinvenv>=1.0") {
		t.Error("settled on what one session's PATH has")
	}
	if w := compared(t, time.Minute, "tool:onlyinvenv>=1.0"); !w.Unchecked || w.Met {
		t.Errorf("it cannot say for the machine, which is not missing: %+v", w)
	}
	if runs(ran) != "" {
		t.Errorf("a tool outside the machine's directories was run: %q", runs(ran))
	}
}

// What could not be found out is not "not installed".
func TestAToolThatCouldNotBeAskedIsUncheckedNotMissing(t *testing.T) {
	_, dir := toolHome(t)
	if err := os.WriteFile(filepath.Join(dir, "gh"), []byte("#!/bin/sh\nexec /bin/sleep 5\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	fakeTool(t, dir, "git", "git: something is wrong")
	if err := os.WriteFile(filepath.Join(dir, "jq"), []byte("#!/bin/sh\nexit 3\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	fakeTool(t, dir, "node", "v20.0.0")
	probeMax = 100 * time.Millisecond
	for name, w := range map[string]Want{
		"slow":         compared(t, time.Minute, "tool:gh>=1.0"),
		"no version":   compared(t, time.Minute, "tool:git>=1.0"),
		"failed":       compared(t, time.Minute, "tool:jq>=1.0"),
		"no time left": compared(t, 0, "tool:node>=1.0"),
	} {
		if !w.Unchecked || w.Met || w.Found != "" {
			t.Errorf("%s: %+v", name, w)
		}
	}
	if w := compared(t, time.Minute, "tool:rg>=1.0"); w.Unchecked || w.Met || w.Found != "" {
		t.Errorf("not installed: %+v", w)
	}
}

// A pre-release is before the release it leads to, however it is written; what a packager or a platform
// adds to a finished version is not a pre-release.
func TestPreReleasesAreNotTheRelease(t *testing.T) {
	for out, want := range map[string]string{
		"Python 3.14.0a1": "3.14.0", "Python 3.14.0b2": "3.14.0", "Python 3.14.0rc1+": "3.14.0",
		"git version 2.50.0.rc0": "2.50.0", "git version 2.50.0-rc1": "2.50.0", "tool 2.50.0~rc1-1": "2.50.0",
		"v22.0.0-nightly20250101abc": "22.0.0", "19.0.0-canary.3": "19.0.0", "codex-cli 0.46.0-alpha.1": "0.46.0",
		"0.9.0-preview.0": "0.9.0", "1.0.0-beta": "1.0.0", "1.0.0-a.1": "1.0.0", "tool 0.9.0.dev0": "0.9.0",
		"go version devel go1.26-7f3cf0e linux/amd64": "1.26", "rustc 1.81.0-nightly (abc 2024-01-01)": "1.81.0",
		"2.0.0-SNAPSHOT": "2.0.0", "1.2.0-0.rc1": "1.2.0", "go version go1.22rc1 linux/amd64": "1.22",
	} {
		if have := versionIn(out); have == "" || atLeast(have, want) {
			t.Errorf("%q (%q) counts as %s", out, have, want)
		}
	}
	for out, want := range map[string]string{
		"git version 2.39.3 (Apple Git-146)": "2.39.3", "git version 2.50.0.windows.1": "2.50.0", "jq-1.7.1-apple": "1.7.1",
		"tool 2.50.0-1ubuntu2": "2.50.0", "tool 2.50.0-0ubuntu1~22.04.3": "2.50.0", "Docker version 24.0.7-ce, build afdd53b": "24.0.7",
		"tmux 3.3a": "3.3", "OpenSSL 1.1.1w": "1.1.1", "OpenSSH_9.6p1": "9.6", "tool 1.2.3.post1": "1.2.3",
		"tool 2.50.0+build.5": "2.50.0", "tool 1.2.3-r0": "1.2.3", "tool 1.2.3-x86_64-linux-gnu": "1.2.3",
		"tool 1.2.3+dfsg1-1": "1.2.3", "tool 1.2.3-1+deb12u1": "1.2.3", "v20.11.0.": "20.11.0",
	} {
		if have := versionIn(out); !atLeast(have, want) {
			t.Errorf("%q (%q) does not count as %s", out, have, want)
		}
	}
}
