package wants

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/baditaflorin/aivoicebus/internal/config"
	"github.com/baditaflorin/aivoicebus/internal/msg"
	"github.com/baditaflorin/aivoicebus/internal/version"
)

// What a tool: condition runs. The name must be one of msg.ToolCommands or a line of
// ~/.config/aivoicebus/tools, which only this machine's person writes; the arguments come from that table
// (--version for an added name), never from a message. The name is looked up in the machine's own
// directories (machineDirs) and run with those as its PATH, in the root directory with no input, so
// neither a project's files nor one session's environment choose what runs: the answer settles a
// message for every session on the machine. What cannot be worked out is no: the message is then shown
// as usual, and it is not said to be missing either.

const (
	// ProbeBudget bounds the time one reading of the conditions spends running tools; a hook gives less.
	ProbeBudget = 3 * time.Second
	versionTTL  = 10 * time.Minute // how long a tool's answer is reused while its file is unchanged
	toolsFile   = "tools"
	cacheFile   = "tool-versions.json"
)

// probeMax bounds one tool's run; a variable so that a test on a loaded machine does not depend on it.
var probeMax = time.Second

// Tool is what this machine knows of a tool: whether it may be checked, and the version it said ("" for
// one that is not installed, or when Unchecked says why the version could not be told).
type Tool struct {
	Listed    bool
	Version   string
	Unchecked string
}

// machineDirs are where a tool is installed for the machine rather than for one session, in the order
// they are searched: the person's own command directories, then the package managers' and the system's.
// A variable so that a test sees only the tools it made.
var machineDirs = func(home string) []string {
	var dirs []string
	if home != "" {
		for _, d := range []string{".local/bin", "go/bin", ".cargo/bin"} {
			dirs = append(dirs, filepath.Join(home, filepath.FromSlash(d)))
		}
	}
	return append(dirs, "/opt/homebrew/bin", "/home/linuxbrew/.linuxbrew/bin", "/usr/local/bin", "/usr/local/go/bin", "/snap/bin", "/usr/bin", "/bin")
}

// AddedTools are the names the person added in ~/.config/aivoicebus/tools, one a line (# starts a
// comment). A line that is not a plain name is ignored.
func AddedTools(dir string) []string {
	b, err := os.ReadFile(filepath.Join(dir, toolsFile))
	if err != nil || len(b) > 64<<10 {
		return nil
	}
	var out []string
	for _, line := range strings.Split(string(b), "\n") {
		line, _, _ = strings.Cut(line, "#")
		if line = strings.TrimSpace(line); msg.ValidToolName(line) && len(out) < 100 {
			out = append(out, line)
		}
	}
	return out
}

// prober reads tool versions within a budget.
type prober struct {
	home, dir string
	mu        sync.Mutex
	left      time.Duration
}

func (p *prober) tool(name string) Tool {
	if !msg.ValidToolName(name) {
		return Tool{}
	}
	switch name {
	case msg.ToolAiVoiceBus:
		return told(versionIn(version.Release), "this build has no release number")
	case msg.ToolFleetGuard:
		if p.home == "" {
			return Tool{Listed: true, Unchecked: "there is no home directory to look in"}
		}
		b, err := os.ReadFile(filepath.Join(p.home, ".fleet-guard", "VERSION"))
		if errors.Is(err, fs.ErrNotExist) {
			return Tool{Listed: true}
		}
		return told(versionIn(string(b[:min(len(b), 64)])), "its VERSION file says no version")
	}
	args, ok := msg.ToolCommands[name]
	if !ok {
		if !slices.Contains(AddedTools(p.dir), name) {
			return Tool{}
		}
		args = []string{"--version"}
	}
	path := p.find(name)
	if path == "" {
		if _, err := exec.LookPath(name); err == nil { // a virtualenv's, a version manager's
			return Tool{Listed: true, Unchecked: "only this session's PATH has it, no directory of the machine's"}
		}
		return Tool{Listed: true}
	}
	v, why := p.versionOf(path, args)
	return Tool{Listed: true, Version: v, Unchecked: why}
}

// told is a listed tool that is here and said v, or could not be read for why.
func told(v, why string) Tool {
	if v != "" {
		why = ""
	}
	return Tool{Listed: true, Version: v, Unchecked: why}
}

func (p *prober) find(name string) string {
	for _, dir := range machineDirs(p.home) {
		path := filepath.Join(dir, name)
		if fi, err := os.Stat(path); err == nil && fi.Mode().IsRegular() && fi.Mode().Perm()&0o111 != 0 {
			return path
		}
	}
	return ""
}

// cached is one tool's answer, kept while the file it was asked of is the same one.
type cached struct {
	At      time.Time `json:"at"`
	Mod     int64     `json:"mod"`
	Size    int64     `json:"size"`
	Version string    `json:"version"`
}

var cacheMu sync.Mutex

func (p *prober) cache() map[string]cached {
	out := map[string]cached{}
	if b, err := os.ReadFile(filepath.Join(p.dir, cacheFile)); err == nil && json.Unmarshal(b, &out) != nil {
		out = map[string]cached{}
	}
	return out
}

func (p *prober) keep(path string, c cached) {
	cacheMu.Lock()
	defer cacheMu.Unlock()
	all := p.cache()
	if len(all) > 200 {
		all = map[string]cached{}
	}
	all[path] = c
	b, err := json.Marshal(all)
	if err != nil || p.dir == "" || os.MkdirAll(p.dir, 0o700) != nil {
		return
	}
	f, err := os.CreateTemp(p.dir, ".tool-versions-*")
	if err != nil {
		return
	}
	_, werr := f.Write(b)
	if cerr := f.Close(); werr != nil || cerr != nil || os.Rename(f.Name(), filepath.Join(p.dir, cacheFile)) != nil {
		_ = os.Remove(f.Name())
	}
}

// versionOf is the version the tool at path says, or "" and why it could not be told.
func (p *prober) versionOf(path string, args []string) (v, why string) {
	const noVersion = "it said no version"
	fi, err := os.Stat(path)
	if err != nil {
		return "", "its file could not be read"
	}
	now := time.Now()
	if c, ok := p.cache()[path]; ok && c.Mod == fi.ModTime().UnixNano() && c.Size == fi.Size() && !c.At.After(now) && now.Sub(c.At) < versionTTL {
		if c.Version == "" {
			return "", noVersion
		}
		return c.Version, ""
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	limit := min(p.left, probeMax)
	if limit <= 0 {
		return "", "there was no time left to ask it"
	}
	ctx, cancel := context.WithTimeout(context.Background(), limit)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.Dir = string(filepath.Separator)
	// a script's "#!/usr/bin/env node" finds the machine's node too, not the session's
	cmd.Env = append(os.Environ(), "PATH="+strings.Join(machineDirs(p.home), string(os.PathListSeparator)))
	cmd.WaitDelay = 100 * time.Millisecond // a child of the tool that holds its output open is not waited for
	start := time.Now()
	out, err := cmd.Output()
	p.left -= time.Since(start)
	switch { // not kept: a slow or broken run is asked again
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		return "", "it did not answer in time"
	case err != nil:
		return "", "it failed when asked for its version"
	}
	v = versionIn(string(out))
	p.keep(path, cached{At: now, Mod: fi.ModTime().UnixNano(), Size: fi.Size(), Version: v})
	if v == "" {
		return "", noVersion
	}
	return v, ""
}

// versionRe finds a version where tools write one ("git version 2.39.3", "go1.25.1", "v20.11.0"), with
// whatever is written onto it.
var versionRe = regexp.MustCompile(`([0-9]{1,8}(?:\.[0-9]{1,8}){1,3})([0-9A-Za-z._~-]*)`)

// buildWords are what packagers and platforms write onto the number of a finished release. Any other
// word there marks a build that comes before it (rc, beta, a1, nightly, canary, dev, a commit), so one
// not thought of counts as not yet there: a message wrongly shown is a smaller harm than one wrongly
// closed.
var buildWords = []string{"amd", "apple", "arm", "aarch", "alpine", "amzn", "centos", "ce", "darwin", "deb", "debian", "desktop", "dfsg", "ds", "ee", "el", "fc", "final", "ga", "gnu", "homebrew", "linux", "lts", "macos", "mingw", "msvc", "musl", "p", "post", "r", "release", "stable", "u", "ubuntu", "vfs", "win", "windows", "x"}

var suffixWordRe = regexp.MustCompile(`[a-z]+`)

// preRelease reports whether what is written onto a version marks it as coming before that version.
func preRelease(suffix string) bool {
	s := strings.ToLower(suffix)
	if len(s) == 1 && s[0] >= 'a' && s[0] <= 'z' {
		return false // a lone letter is a fix release: tmux 3.3a, OpenSSL 1.1.1w
	}
	return slices.ContainsFunc(suffixWordRe.FindAllString(s, -1), func(w string) bool { return !slices.Contains(buildWords, w) })
}

// versionIn is the first version in the first lines of out, "" for none. What is written onto it is
// kept only when it marks a pre-release.
func versionIn(out string) string {
	lines := strings.SplitN(out, "\n", 6)
	for _, line := range lines[:min(len(lines), 5)] {
		if g := versionRe.FindStringSubmatch(line); g != nil {
			if !preRelease(g[2]) {
				return g[1]
			}
			return g[1] + strings.ToLower(strings.TrimRight(g[2], "._-~"))
		}
	}
	return ""
}

// atLeast reports whether have is want or later. A pre-release of want is before it.
func atLeast(have, want string) bool {
	num := versionRe.FindStringSubmatch(have)
	if num == nil {
		return false
	}
	h, w := strings.Split(num[1], "."), strings.Split(want, ".")
	for i := range max(len(h), len(w)) {
		var a, b int
		if i < len(h) {
			a, _ = strconv.Atoi(h[i])
		}
		if i < len(w) {
			b, _ = strconv.Atoi(w[i])
		}
		if a != b {
			return a > b
		}
	}
	return !preRelease(num[2])
}

// toolDir is where the list and the cache are kept.
func toolDir() string { return config.Dir() }
