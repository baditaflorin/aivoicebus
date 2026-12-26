package wants

import (
	"context"
	"encoding/json"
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
// (--version for an added name), never from a message. The name is looked up on PATH, then in
// ~/.local/bin, and run in the root directory with no input, so no project's files choose what runs.
// What cannot be worked out is no: the message is then shown as usual.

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
// one that is not installed or did not say).
type Tool struct {
	Listed  bool
	Version string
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
		return Tool{true, versionIn(version.Release)}
	case msg.ToolFleetGuard:
		b, _ := os.ReadFile(filepath.Join(p.home, ".fleet-guard", "VERSION"))
		return Tool{true, versionIn(string(b[:min(len(b), 64)]))}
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
		return Tool{Listed: true}
	}
	return Tool{true, p.versionOf(path, args)}
}

func (p *prober) find(name string) string {
	if path, err := exec.LookPath(name); err == nil && filepath.IsAbs(path) {
		return path
	}
	if p.home == "" {
		return ""
	}
	path := filepath.Join(p.home, ".local", "bin", name)
	if fi, err := os.Stat(path); err != nil || !fi.Mode().IsRegular() || fi.Mode().Perm()&0o111 == 0 {
		return ""
	}
	return path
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

func (p *prober) versionOf(path string, args []string) string {
	fi, err := os.Stat(path)
	if err != nil {
		return ""
	}
	now := time.Now()
	if c, ok := p.cache()[path]; ok && c.Mod == fi.ModTime().UnixNano() && c.Size == fi.Size() && !c.At.After(now) && now.Sub(c.At) < versionTTL {
		return c.Version
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	limit := min(p.left, probeMax)
	if limit <= 0 {
		return ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), limit)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.Dir = string(filepath.Separator)
	cmd.WaitDelay = 100 * time.Millisecond // a child of the tool that holds its output open is not waited for
	start := time.Now()
	out, err := cmd.Output()
	p.left -= time.Since(start)
	if err != nil {
		return "" // not kept: a slow or broken run is asked again
	}
	v := versionIn(string(out))
	p.keep(path, cached{At: now, Mod: fi.ModTime().UnixNano(), Size: fi.Size(), Version: v})
	return v
}

// versionRe finds a version where tools write one ("git version 2.39.3", "go1.25.1", "v20.11.0"), with
// the mark of a pre-release if it has one.
var versionRe = regexp.MustCompile(`([0-9]{1,8}(?:\.[0-9]{1,8}){1,3})((?i:-?(?:rc|alpha|beta)[0-9]*|-(?:pre|dev))?)`)

// versionIn is the first version in the first lines of out, "" for none.
func versionIn(out string) string {
	lines := strings.SplitN(out, "\n", 6)
	for _, line := range lines[:min(len(lines), 5)] {
		if g := versionRe.FindStringSubmatch(line); g != nil {
			return g[1] + strings.ToLower(g[2])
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
	return num[2] == ""
}

// toolDir is where the list and the cache are kept.
func toolDir() string { return config.Dir() }
