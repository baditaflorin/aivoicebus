package worker

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

// A sandboxed run cannot read a secret file the same command reads without the sandbox.
func TestASandboxedRunCannotReadSecrets(t *testing.T) {
	home := t.TempDir()
	os.MkdirAll(filepath.Join(home, ".ssh"), 0o700)
	os.WriteFile(filepath.Join(home, ".ssh", "id_test"), []byte("SECRET-KEY-MATERIAL"), 0o600)
	cmd := []string{"cat", filepath.Join(home, ".ssh", "id_test")}
	plain := Exec(t.Context(), cmd, "", os.Environ(), Limits{Timeout: 10e9, MaxOutput: 1000})
	if !strings.Contains(plain.Stdout, "SECRET-KEY-MATERIAL") {
		t.Fatalf("control: %+v", plain)
	}
	argv, how, ok := Sandboxed(cmd, home)
	if !ok {
		t.Skipf("no sandbox on %s here (no sandbox-exec / bwrap)", runtime.GOOS)
	}
	r := Exec(t.Context(), argv, "", os.Environ(), Limits{Timeout: 10e9, MaxOutput: 1000})
	if strings.Contains(r.Stdout, "SECRET-KEY-MATERIAL") {
		t.Errorf("the sandbox (%s) let the run read ~/.ssh", how)
	}
}

// ownFiles are files of ~/.config/aivoicebus a run must not read or change: every credential and
// key, the files that say whom to trust and what to run, and one nobody has thought of yet.
var ownFiles = []string{
	"token", "token.next", "token.nodes", "observer-token", "bootstrap-key", "deploy-token", "shared-token",
	"machine.key", "machine.box", "approver.key", "release-signing.key", "notify-url", "webhook-url", "webhook-key",
	"machine-tokens/laptop-b", "credentials/deploy/token",
	"trusted-keys", "auto-update", "worker-allow", "owner-trust", "env",
	"a-file-added-in-a-later-release",
}

// sandboxHome is a scratch home whose aivoicebus directory holds ownFiles (each one's content says
// its name) and a named command's script in run.d. The path is the real one, as both sandboxes see it.
func sandboxHome(t *testing.T) (home, dir string) {
	t.Helper()
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("AIVOICEBUS_TOKEN_FILE", "")
	t.Setenv("AIVOICEBUS_MACHINE_TOKENS_DIR", "")
	dir = filepath.Join(home, ".config", "aivoicebus")
	for _, name := range append([]string{"run.d/tool.sh"}, ownFiles...) {
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("CONTENT-OF-"+name+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return home, dir
}

// Both sandboxes deny aivoicebus's directory as a whole, so a secret file added to it later is
// covered without a list to keep; only run.d comes back, and only for reading. Against the list of
// names there was before, token.next, the machine and observer tokens, the release signing key,
// trusted-keys and auto-update were all open to a run.
func TestBothSandboxesDenyTheWholeConfigDirectory(t *testing.T) {
	home, dir := sandboxHome(t)
	if !slices.Contains(SecretPaths(home), dir) {
		t.Fatalf("SecretPaths does not hold %s", dir)
	}
	for _, p := range SecretPaths(home) {
		if strings.HasPrefix(p, dir+string(filepath.Separator)) {
			t.Errorf("%s is listed by name: the directory is denied whole, a list of its files goes stale", p)
		}
	}

	profile, n := darwinProfile(home)
	deny, allow, ok := strings.Cut(profile, ")(allow file-read* ")
	if !ok || !strings.HasPrefix(deny, "(version 1)(allow default)(deny file-read* file-write* ") || n != len(SecretPaths(home)) {
		t.Fatalf("the profile is not allow-all, deny the secrets, read run.d: %s", profile)
	}
	if !strings.Contains(deny, `(subpath "`+dir+`")`) {
		t.Errorf("sandbox-exec does not deny %s: %s", dir, deny)
	}
	if allow != `(subpath "`+filepath.Join(dir, "run.d")+`"))` {
		t.Errorf("sandbox-exec gives back more than reading run.d: %s", allow)
	}

	args, hidden := bwrapArgs(home)
	over := slices.Index(args, dir)
	back := slices.Index(args, filepath.Join(dir, "run.d"))
	if over < 1 || args[over-1] != "--tmpfs" || hidden < 1 {
		t.Fatalf("bubblewrap does not put an empty directory over %s: %q", dir, args)
	}
	if back < over || args[back-1] != "--ro-bind" || args[back+1] != args[back] {
		t.Errorf("bubblewrap does not bind run.d back read-only, after the directory that hides it: %q", args)
	}
	for _, a := range args[over+1:] {
		if strings.HasPrefix(a, dir+string(filepath.Separator)) && !strings.HasPrefix(a, filepath.Join(dir, "run.d")) {
			t.Errorf("bubblewrap binds %s back into the hidden directory", a)
		}
	}
}

// A token kept elsewhere stays out of reach too: the file a link in the config directory points to
// (both sandboxes go by the real path, so the directory rule alone would leave it open), and the
// places the environment names. A link to a directory is not followed, it may be anything.
func TestBothSandboxesDenyTokensKeptOutsideTheConfigDirectory(t *testing.T) {
	home, dir := sandboxHome(t)
	vault := filepath.Join(home, "vault")
	os.MkdirAll(filepath.Join(vault, "tokens"), 0o700)
	for _, name := range []string{"linked", "deep", "by-env", "tokens/one"} {
		os.WriteFile(filepath.Join(vault, name), []byte("CONTENT-OF-"+name+"\n"), 0o600)
	}
	os.Remove(filepath.Join(dir, "token"))
	if err := os.Symlink(filepath.Join(vault, "linked"), filepath.Join(dir, "token")); err != nil {
		t.Skip("no symlinks here")
	}
	os.Remove(filepath.Join(dir, "credentials/deploy/token"))
	os.Symlink(filepath.Join(vault, "deep"), filepath.Join(dir, "credentials/deploy/token"))
	os.Symlink(home, filepath.Join(dir, "a-link-to-a-directory"))
	os.Symlink(filepath.Join(vault, "linked"), filepath.Join(dir, "run.d/linked-tool")) // a run reads run.d
	t.Setenv("AIVOICEBUS_TOKEN_FILE", filepath.Join(vault, "by-env"))
	t.Setenv("AIVOICEBUS_MACHINE_TOKENS_DIR", filepath.Join(vault, "tokens"))

	paths := SecretPaths(home)
	for _, want := range []string{"linked", "deep", "by-env", "tokens"} {
		if !slices.Contains(paths, filepath.Join(vault, want)) {
			t.Errorf("SecretPaths misses %s", filepath.Join(vault, want))
		}
	}
	if slices.Contains(paths, home) {
		t.Fatal("a link to a directory made the whole home a secret: the run would lose its own files")
	}
	if n := len(paths) - len(slices.Compact(slices.Sorted(slices.Values(paths)))); n != 0 {
		t.Errorf("%d paths are listed twice (the link in run.d counted?): %q", n, paths)
	}
	profile, _ := darwinProfile(home)
	args, _ := bwrapArgs(home)
	for _, want := range []string{"linked", "deep", "by-env"} {
		p := filepath.Join(vault, want)
		if !strings.Contains(profile, `(subpath "`+p+`")`) {
			t.Errorf("sandbox-exec does not deny %s", p)
		}
		if i := slices.Index(args, p); i < 2 || args[i-1] != "/dev/null" || args[i-2] != "--ro-bind" {
			t.Errorf("bubblewrap does not hide %s: %q", p, args)
		}
	}
	if i := slices.Index(args, filepath.Join(vault, "tokens")); i < 1 || args[i-1] != "--tmpfs" {
		t.Errorf("bubblewrap does not hide the machine tokens directory: %q", args)
	}
	t.Setenv("AIVOICEBUS_TOKEN_FILE", "/")
	t.Setenv("AIVOICEBUS_MACHINE_TOKENS_DIR", "relative/dir")
	if p := SecretPaths(home); slices.Contains(p, "/") || slices.Contains(p, "relative/dir") {
		t.Errorf("the environment made the sandbox deny the root, or a path it cannot place: %q", p)
	}
}

// The same, run for real where there is a sandbox: none of aivoicebus's own files can be read or
// changed by a run, a file made after the worker started included, and a named command still reads
// what it ships in run.d but cannot add to it.
func TestASandboxedRunCannotReadOrChangeAivoicebusFiles(t *testing.T) {
	home, dir := sandboxHome(t)
	limits := Limits{Timeout: 20e9, MaxOutput: 1 << 16}
	sandboxed := func(script string) Result {
		argv, _, ok := Sandboxed([]string{"/bin/sh", "-c", script}, home)
		if !ok {
			t.Skipf("no sandbox on %s here (no sandbox-exec / bwrap)", runtime.GOOS)
		}
		return Exec(t.Context(), argv, "", os.Environ(), limits)
	}
	if r := sandboxed("echo the-sandbox-starts"); !strings.Contains(r.Stdout, "the-sandbox-starts") {
		t.Skipf("the sandbox does not start here (a container without user namespaces?): %+v", r)
	}
	late := filepath.Join(dir, "token.rotated-later")
	os.WriteFile(late, []byte("CONTENT-OF-token.rotated-later\n"), 0o600)

	var read, write strings.Builder
	for _, name := range append([]string{"token.rotated-later"}, ownFiles...) {
		p := filepath.Join(dir, name)
		read.WriteString("cat '" + p + "'; ")
		write.WriteString("echo CHANGED >> '" + p + "'; ")
	}
	if r := Exec(t.Context(), []string{"/bin/sh", "-c", read.String()}, "", os.Environ(), limits); strings.Count(r.Stdout, "CONTENT-OF-") != len(ownFiles)+1 {
		t.Fatalf("control: without the sandbox every file is read: %+v", r)
	}
	r := sandboxed(read.String() + "ls -a '" + dir + "'; cat '" + filepath.Join(dir, "run.d/tool.sh") + "'")
	for _, name := range append([]string{"token.rotated-later"}, ownFiles...) {
		if strings.Contains(r.Stdout, "CONTENT-OF-"+name+"\n") {
			t.Errorf("the sandboxed run read %s", name)
		}
	}
	if strings.Contains(r.Stdout, "trusted-keys") {
		t.Errorf("the sandboxed run listed the directory:\n%s", r.Stdout)
	}
	if !strings.Contains(r.Stdout, "CONTENT-OF-run.d/tool.sh") {
		t.Errorf("a named command cannot read the file it ships in run.d: %+v", r)
	}

	sandboxed(write.String() + "echo CHANGED >> '" + filepath.Join(dir, "run.d/tool.sh") + "'; echo '{}' > '" + filepath.Join(dir, "run.d/added.json") + "'; echo x > '" + filepath.Join(dir, "added") + "'")
	for _, name := range append([]string{"token.rotated-later", "run.d/tool.sh"}, ownFiles...) {
		if b, err := os.ReadFile(filepath.Join(dir, name)); err != nil || string(b) != "CONTENT-OF-"+name+"\n" {
			t.Errorf("the sandboxed run changed %s: %q %v", name, b, err)
		}
	}
	for _, name := range []string{"run.d/added.json", "added"} {
		if _, err := os.Stat(filepath.Join(dir, name)); err == nil {
			t.Errorf("the sandboxed run made %s", name)
		}
	}
}
