package worker

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// A folder has more than one name: a filesystem that ignores case (macOS) takes any spelling, and a
// bind mount gives one more. Every name of a forbidden folder is forbidden. The test needs one of the
// two: a filesystem that ignores case, or the right to mount (run it under `unshare -rm`).
func TestCheckReadDirKnowsAFolderByAnyName(t *testing.T) {
	root := t.TempDir()
	home := filepath.Join(root, "home")
	for _, d := range []string{"code", ".ssh/sub", ".config/aivoicebus"} {
		if err := os.MkdirAll(filepath.Join(home, d), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	other := filepath.Join(root, "HOME") // the same folder where case is ignored
	if _, err := os.Stat(other); err != nil {
		if err := os.Mkdir(other, 0o700); err != nil {
			t.Fatal(err)
		}
		if out, err := exec.Command("mount", "--bind", home, other).CombinedOutput(); err != nil {
			t.Skipf("no second name for a folder here: %v %s", err, strings.TrimSpace(string(out)))
		}
		t.Cleanup(func() { _ = exec.Command("umount", other).Run() })
	}
	for name, dir := range map[string]string{
		"home":                     other,
		"a secret folder":          filepath.Join(other, ".ssh"),
		"inside a secret folder":   filepath.Join(other, ".ssh", "sub"),
		"a folder holding secrets": filepath.Join(other, ".config"),
	} {
		if got, err := CheckReadDir(dir, home); err == nil {
			t.Errorf("%s was accepted as %q", name, got)
		}
	}
	if _, err := CheckReadDir(filepath.Join(other, "code"), home); err != nil {
		t.Errorf("a project folder by its other name: %v", err)
	}
}
