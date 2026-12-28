package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The empty folder a read-only run starts in may be removed under a worker that runs for weeks (macOS
// cleans $TMPDIR): each run gets its own.
func TestReadOnlyWorkerOutlivesItsWorkingFolder(t *testing.T) {
	workerSetup(t, "desk")
	bin, project := t.TempDir(), t.TempDir()
	script := `#!/bin/sh
if [ "$1" = --help ]; then echo --restricted; exit 0; fi
cat >/dev/null
files=$(ls -A | wc -l | tr -d ' ')
rmdir "$(pwd)"
printf '{"type":"result","result":"ran in an empty folder: files=%s"}\n' "$files"
`
	if err := os.WriteFile(filepath.Join(bin, "claude"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	old := secretsSandbox
	secretsSandbox = func(string) bool { return true }
	t.Cleanup(func() { secretsSandbox = old })
	sendTask(t, boss, "lap", "is the build green?")
	sendTask(t, boss, "lap", "is the deploy done?")
	code, _, e := runWorker(t, "--agent", "claude", "--read-only", "--read-dir", project)
	if code != 0 {
		t.Fatalf("worker: %d %s", code, e)
	}
	if in := inboxOf(t, boss); strings.Count(in, "ran in an empty folder: files=0") != 2 {
		t.Errorf("both tasks: %s\n%s", in, e)
	}
}
