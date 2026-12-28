package hook

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/baditaflorin/aivoicebus/internal/person"
)

// A project that opted out sends the page nothing through any of the three hooks: no question, and without a
// passkey not the notice either.
func TestAnOptedOutProjectSendsNothingToThePage(t *testing.T) {
	l := newEndedLab(t)
	t.Chdir(t.TempDir())
	if err := os.WriteFile(OptOutFile, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	silent := func() {
		t.Helper()
		for _, in := range []string{call(colours), wrapUp("Cards or list?", "")} {
			if out := hookOn(t, in); out != "" {
				t.Fatal(out)
			}
		}
		l.stop(t, "Cards or list?")
		if ms, _ := l.c.Peek(person.PageDefault); len(ms) != 0 {
			t.Fatal("the page was told:", ms)
		}
	}
	silent()
	if ok, err := person.UntrustPasskey("test-key"); !ok || err != nil {
		t.Fatal(err)
	}
	silent()
}

// The file sits in the project's root; a session works, and its hooks are run, in a folder below it.
func TestAnOptOutAtTheRepositoryRootHoldsInItsFolders(t *testing.T) {
	l := newEndedLab(t)
	root := t.TempDir()
	sub := filepath.Join(root, "a", "b")
	for _, dir := range []string{filepath.Join(root, ".git"), sub} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, OptOutFile), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	in := func(cwd, s string) string {
		b, _ := json.Marshal(cwd)
		return `{"cwd":` + string(b) + `,` + strings.TrimPrefix(s, "{")
	}
	t.Chdir(t.TempDir()) // the input says where the session works, whatever the hook's own directory
	if out := hookOn(t, in(sub, wrapUp("Cards or list?", ""))); out != "" {
		t.Error("asked from an opted out project:", out)
	}
	t.Chdir(sub) // and the hook's own directory, when the input names none
	if out := hookOn(t, wrapUp("Cards or list?", "")); out != "" {
		t.Error("asked from a folder of an opted out project:", out)
	}
	var out strings.Builder
	Run([]string{"--tool", "codex"}, strings.NewReader("{}"), &out)
	if out.String() != "" {
		t.Error("the session hook ran in a folder of an opted out project:", out.String())
	}
	if ms, _ := l.c.Peek(person.PageDefault); len(ms) != 0 {
		t.Fatal("the page was told:", ms)
	}
}

// Above a repository nothing is looked at: a file in a parent folder opts out that folder, not every project in it.
func TestAnOptOutAboveTheRepositoryIsNotItsOwn(t *testing.T) {
	above := t.TempDir()
	repo := filepath.Join(above, "repo")
	if err := os.MkdirAll(filepath.Join(repo, ".git"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(above, OptOutFile), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for dir, want := range map[string]bool{above: true, repo: false, filepath.Join(repo, "sub"): false, t.TempDir(): false, "": false} {
		if got := optedOut(dir); got != want {
			t.Errorf("optedOut(%q) = %v", dir, got)
		}
	}
}
