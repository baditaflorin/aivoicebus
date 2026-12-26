package worker

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// A read-only run gets the three reading tools and none of the user's setup.
func TestReadOnlyArgv(t *testing.T) {
	argv := ReadOnlyArgv([]string{"/srv/one", "/srv/two"})
	line := " " + strings.Join(argv, " ") + " "
	for _, want := range []string{" --restricted ", " --strict-mcp-config ", " --tools Read,Grep,Glob ", " --permission-mode dontAsk ", " --add-dir /srv/one ", " --add-dir /srv/two "} {
		if !strings.Contains(line, want) {
			t.Errorf("missing %q in %s", want, line)
		}
	}
	for _, never := range []string{"--dangerously", "Bash", "Write", "Edit", "acceptEdits"} {
		if i := slices.Index(argv, "--tools"); strings.Contains(argv[i+1], never) || strings.Contains(line, "--permission-mode "+never) {
			t.Errorf("%q in %s", never, line)
		}
	}
}

func TestReadOnlyEnvDropsKeys(t *testing.T) {
	got := ReadOnlyEnv([]string{"HOME=/h", "PATH=/bin", "LC_ALL=C", "ANTHROPIC_API_KEY=x", "SSH_AUTH_SOCK=/s", "AWS_SECRET_ACCESS_KEY=y", "GH_TOKEN=z", "AIVOICEBUS_TOKEN=t"})
	want := []string{"HOME=/h", "PATH=/bin", "LC_ALL=C", "ANTHROPIC_API_KEY=x"}
	if !slices.Equal(got, want) {
		t.Errorf("env = %v, want %v", got, want)
	}
}

func TestCheckReadDir(t *testing.T) {
	root := t.TempDir()
	home := filepath.Join(root, "home")
	for _, d := range []string{"code/app", ".ssh/sub", ".config/aivoicebus", ".codex"} {
		if err := os.MkdirAll(filepath.Join(home, d), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	file := filepath.Join(home, "code", "notes")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(home, "code", "keys")
	if err := os.Symlink(filepath.Join(home, ".ssh"), link); err != nil {
		t.Fatal(err)
	}
	got, err := CheckReadDir(filepath.Join(home, "code", "app"), home)
	if err != nil || !strings.HasSuffix(got, filepath.Join("home", "code", "app")) {
		t.Errorf("a project folder: %q %v", got, err)
	}
	for name, dir := range map[string]string{
		"home":                     home,
		"above home":               root,
		"the root":                 "/",
		"a secret folder":          filepath.Join(home, ".ssh"),
		"inside a secret folder":   filepath.Join(home, ".ssh", "sub"),
		"a folder holding secrets": filepath.Join(home, ".config"),
		"a link to secrets":        link,
		"a file":                   file,
		"an agent's own folder":    filepath.Join(home, ".codex"),
		"nothing":                  filepath.Join(home, "nothing"),
	} {
		if got, err := CheckReadDir(dir, home); err == nil {
			t.Errorf("%s was accepted as %q", name, got)
		}
	}
}
