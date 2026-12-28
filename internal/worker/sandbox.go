package worker

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

// The run's sandbox. An agent's own sandbox limits what it writes, not what it reads: Codex in its
// read-only sandbox listed ~/.ssh when asked (found live). A run that a peer's task can talk into
// anything must not read this user's secrets, so the worker runs it inside a profile of its own
// that denies the places secrets live: on macOS with sandbox-exec, on Linux with bubblewrap when
// installed. macOS refuses a sandbox inside a sandbox, so an agent that sandboxes each command of its
// own may fail to run them in this one. Network, the agent's own config (~/.codex, ~/.claude) and
// the rest of the disk stay as they were.

// configDir is aivoicebus's own directory under home. All of it is denied, not a list of the files
// that hold a credential today: the shared token and the one a rotation moves to, the machine and
// observer tokens, the machine, approver and release signing keys, and the files that say whom to
// trust and what to run (trusted-keys, worker-allow, owner-trust, auto-update, env) all live there,
// and a file added later is covered without anyone remembering this list. A run has no use for the
// directory: it cannot use aivoicebus itself, its answer goes back through the worker.
const configDir = ".config/aivoicebus"

// SecretPaths are the places, under home, a run may not read or write.
func SecretPaths(home string) []string {
	rel := []string{
		".ssh", ".gnupg", ".aws", ".azure", ".kube", ".docker/config.json", ".netrc", ".npmrc", ".pypirc",
		".config/gcloud", ".config/gh", ".config/hub", ".git-credentials", ".password-store",
		configDir,
		"Library/Keychains", "Library/Cookies",
		"Library/Application Support/Google/Chrome", "Library/Application Support/Firefox", "Library/Safari",
		".mozilla", ".config/google-chrome", ".config/chromium",
	}
	out := make([]string, len(rel))
	for i, r := range rel {
		out[i] = filepath.Join(home, r)
	}
	// a token kept outside the config directory: where the environment says, and where a link points
	for _, k := range []string{"AIVOICEBUS_TOKEN_FILE", "AIVOICEBUS_MACHINE_TOKENS_DIR"} {
		if p := os.Getenv(k); filepath.IsAbs(p) && filepath.Clean(p) != "/" {
			out = append(out, filepath.Clean(p))
		}
	}
	return append(out, linkedFiles(filepath.Join(home, configDir), 3)...)
}

// maxLinked bounds how many link targets are denied one by one; no real setup comes near it.
const maxLinked = 64

// linkedFiles are the files that symlinks in dir (and depth-1 levels below it) point to. A token
// kept in a password manager's directory and linked from the config directory is a usual setup,
// and both sandboxes go by the real path, so denying the directory alone would leave such a file
// open. Only links to files count: a link to a directory is not followed, since denying a whole
// directory of something else could take away what the run needs. run.d is left out, a run reads it.
func linkedFiles(dir string, depth int) []string {
	var out []string
	ents, err := os.ReadDir(dir)
	if err != nil || depth == 0 {
		return nil
	}
	for _, e := range ents {
		p := filepath.Join(dir, e.Name())
		switch {
		case len(out) >= maxLinked:
			return out
		case e.Type()&os.ModeSymlink != 0:
			real, err := filepath.EvalSymlinks(p)
			if err != nil {
				continue
			}
			if fi, err := os.Stat(real); err == nil && fi.Mode().IsRegular() {
				out = append(out, real)
			}
		case e.IsDir() && e.Name() != "run.d":
			out = append(out, linkedFiles(p, depth-1)...)
		}
	}
	return out
}

// ReadOnlyPaths are the places inside SecretPaths a run may still read, and never write: run.d,
// where a named command keeps the files it ships (its script, for one). It holds no credential,
// and a run that could write there could add a command for the next peer to call.
func ReadOnlyPaths(home string) []string {
	return []string{filepath.Join(home, configDir, "run.d")}
}

// realPath is p with its symlinks resolved, as far as it exists: sandbox-exec matches the real
// path, so a home reached through a symlink (/var is /private/var on macOS) would otherwise be
// left open (found by the test). A path that does not exist yet is resolved through its parent,
// so a file made later is denied under the name the system will know it by.
func realPath(p string) string {
	if real, err := filepath.EvalSymlinks(p); err == nil {
		return real
	}
	if dir := filepath.Dir(p); dir != p {
		return filepath.Join(realPath(dir), filepath.Base(p))
	}
	return p
}

// darwinProfile is the sandbox-exec profile: everything allowed, SecretPaths denied, ReadOnlyPaths
// readable again (a later rule wins).
func darwinProfile(home string) (profile string, denied int) {
	var deny, back []string
	for _, p := range SecretPaths(home) {
		deny = append(deny, fmt.Sprintf("(subpath %q)", realPath(p)))
	}
	for _, p := range ReadOnlyPaths(home) {
		back = append(back, fmt.Sprintf("(subpath %q)", realPath(p)))
	}
	return "(version 1)(allow default)(deny file-read* file-write* " + strings.Join(deny, " ") + ")(allow file-read* " + strings.Join(back, " ") + ")", len(deny)
}

// bwrapArgs are bubblewrap's arguments for the same thing: an empty directory over each secret
// directory, /dev/null over each secret file, and the ReadOnlyPaths bound back read-only (after
// the directory that hides them, so the order matters). What does not exist is skipped.
func bwrapArgs(home string) (args []string, hidden int) {
	args = []string{"--dev-bind", "/", "/", "--die-with-parent"}
	for _, p := range SecretPaths(home) {
		p = realPath(p) // bubblewrap mounts over the path it is given, not over what a link there points to
		fi, err := os.Stat(p)
		switch {
		case err != nil:
			continue
		case fi.IsDir():
			args = append(args, "--tmpfs", p)
		default:
			args = append(args, "--ro-bind", "/dev/null", p)
		}
		hidden++
	}
	for _, p := range ReadOnlyPaths(home) {
		p = realPath(p)
		if fi, err := os.Stat(p); err == nil && fi.IsDir() {
			args = append(args, "--ro-bind", p, p)
		}
	}
	return args, hidden
}

// Sandboxed wraps argv so it runs without access to SecretPaths, and says how; ok is false when
// this system has no way to (the run then goes as it is, and the caller says so).
func Sandboxed(argv []string, home string) (out []string, how string, ok bool) {
	switch runtime.GOOS {
	case "darwin":
		se, err := exec.LookPath("sandbox-exec")
		if err != nil {
			return argv, "", false
		}
		profile, n := darwinProfile(home)
		return append([]string{se, "-p", profile}, argv...), "sandbox-exec: no reading or writing of " + fmt.Sprint(n) + " secret locations", true
	case "linux":
		bw, err := exec.LookPath("bwrap")
		if err != nil {
			return argv, "", false
		}
		args, n := bwrapArgs(home)
		return append(append([]string{bw}, args...), argv...), fmt.Sprintf("bubblewrap: %d secret locations hidden", n), true
	}
	return argv, "", false
}
