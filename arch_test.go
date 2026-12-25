package main

import (
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const internalPrefix = "github.com/baditaflorin/aivoicebus/internal/"

// allowed lists, per internal package, the internal packages it may import
// (production code only). Dependencies point one way: pure types at the
// bottom, transport and storage in the middle, commands on top. A new package
// must be added here, with the smallest set it needs.
var allowed = map[string][]string{
	"msg":        {},
	"attach":     {"config", "secrets"}, // config: the node list, so a link to a node is recognised; secrets: a sealed link must not read as one
	"secrets":    {},
	"credstore":  {},
	"transcript": {},
	"config":     {},
	"sound":      {"config"}, // config: the settings file, quiet hours, and where the trackpad helper is kept
	"assets":     {},
	"term":       {"view"}, // the one place that imports the colour library; only the program's own commands use it
	"version":    {},
	"release":    {"config"},
	"identity":   {"config", "msg", "release", "sound"}, // sound: where the trackpad helper lives, for the taps fact
	"person":     {"config", "msg"},                     // config: the person's key list and the helper's place; msg: what a mark is made over
	"view":       {"attach", "msg"},
	"store":      {"msg"},
	"sharestore": {"msg"},
	"sshkeys":    {"client", "config", "msg"},
	"share":      {"attach", "client", "config", "msg", "outbox"},
	"client":     {"config", "msg", "person", "sound", "view"}, // view: a node's words reach callers only as safe lines; sound: the person's trackpad taps for a send, an arrival (by what it is, in its sender's pitch) and a retraction
	"server":     {"client", "config", "msg", "release", "secrets", "sharestore", "store", "version"},
	"wants":      {"agentcfg", "config", "identity", "msg", "release", "version"},                                                                               // agentcfg: whether a hook is configured (hook: conditions); config: the tool list and cache
	"needs":      {"client", "msg", "release", "view"},                                                                                                          // client: the look at the person's inbox; view: every word of a peer's reaches a list only as a safe line
	"hook":       {"client", "config", "discovery", "identity", "msg", "myleases", "needs", "outbox", "person", "release", "tasks", "version", "view", "wants"}, // person: judging an answer the person signed with a passkey; tasks: telling the person about a task nobody took
	"agentcfg":   {"assets", "config", "version"},
	"listen":     {"client", "config", "msg", "sound", "view"}, // client: Peek, and the record of taps every session shares; sound: the tap; view: a node's words only as safe lines
	"discovery":  {"client", "config", "release"},
	"updater":    {"client", "release"},
	"mcp":        {"assets", "attach", "client", "config", "identity", "msg", "outbox", "share", "tasks", "view"},
	"myleases":   {"client", "config", "msg", "outbox", "view"},                     // the note of what a session holds, and its renewal; used by the commands and the hooks
	"tasks":      {"client", "config", "msg", "outbox", "release", "view", "wants"}, // view: alert times as a person reads them; wants: a task already done here is closed, not listed; release: whether a node applies that
	"status":     {"client", "config", "msg", "needs", "release", "view", "wants"},  // needs: what counts as waiting for the person
	"forward":    {"client", "config", "msg", "outbox", "tasks", "view"},
	"worker":     {"client", "config", "msg", "outbox", "tasks", "view"},
	"outbox":     {"client", "config", "identity", "msg", "release", "secrets", "view"},
	"cli":        {"agentcfg", "assets", "attach", "client", "config", "credstore", "discovery", "forward", "hook", "identity", "listen", "mcp", "msg", "myleases", "needs", "outbox", "person", "release", "secrets", "server", "share", "sound", "sshkeys", "status", "store", "tasks", "term", "transcript", "updater", "version", "view", "wants", "worker"},
}

func TestPackageDependenciesPointOneWay(t *testing.T) {
	dirs, err := os.ReadDir("internal")
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range dirs {
		if !d.IsDir() {
			continue
		}
		name := d.Name()
		allow, known := allowed[name]
		if !known {
			t.Errorf("internal/%s is not in the dependency table in arch_test.go", name)
			continue
		}
		files, _ := filepath.Glob(filepath.Join("internal", name, "*.go"))
		for _, f := range files {
			if strings.HasSuffix(f, "_test.go") {
				continue
			}
			af, err := parser.ParseFile(token.NewFileSet(), f, nil, parser.ImportsOnly)
			if err != nil {
				t.Fatal(err)
			}
			for _, imp := range af.Imports {
				dep, ok := strings.CutPrefix(strings.Trim(imp.Path.Value, `"`), internalPrefix)
				if ok && !slices.Contains(allow, dep) {
					t.Errorf("%s imports internal/%s; internal/%s may only import %v", f, dep, name, allow)
				}
			}
		}
	}
}

// publicAllowed is what each public package (outside internal/, so a dashboard can import it) may use: the viewer the
// read side only, the answers relay the wire and what the person signs, never the CLI, the hooks or the server.
var publicAllowed = map[string][]string{
	"viewer":  {"client", "msg", "needs", "store", "view"},
	"answers": {"client", "msg", "person"},
}

func TestThePublicPackagesDependOnLittle(t *testing.T) {
	for pkg, may := range publicAllowed {
		files, _ := filepath.Glob(filepath.Join(pkg, "*.go"))
		if len(files) == 0 {
			t.Fatalf("no %s package", pkg)
		}
		for _, f := range files {
			if strings.HasSuffix(f, "_test.go") {
				continue
			}
			af, err := parser.ParseFile(token.NewFileSet(), f, nil, parser.ImportsOnly)
			if err != nil {
				t.Fatal(err)
			}
			for _, imp := range af.Imports {
				if dep, ok := strings.CutPrefix(strings.Trim(imp.Path.Value, `"`), internalPrefix); ok && !slices.Contains(may, dep) {
					t.Errorf("%s imports internal/%s; %s may only import %v", f, dep, pkg, may)
				}
			}
		}
	}
}

// Third-party imports stay at explicit boundaries: terminal adapters and the
// rebuildable disk index. Other packages use this project's interfaces.
func TestThirdPartyCodeIsImportedInOnePlace(t *testing.T) {
	const module = "github.com/baditaflorin/aivoicebus"
	allowedThirdParty := map[string]string{
		"github.com/fatih/color":     "internal/term",
		"github.com/mattn/go-isatty": "internal/term",
		"go.etcd.io/bbolt":           "internal/store",
	}
	err := filepath.WalkDir(".", func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return err
		}
		af, perr := parser.ParseFile(token.NewFileSet(), path, nil, parser.ImportsOnly)
		if perr != nil {
			return perr
		}
		for _, imp := range af.Imports {
			p := strings.Trim(imp.Path.Value, `"`)
			if first, _, _ := strings.Cut(p, "/"); !strings.Contains(first, ".") || strings.HasPrefix(p, module) {
				continue // the standard library, or this module
			}
			if boundary, ok := allowedThirdParty[p]; !ok || filepath.Dir(path) != filepath.FromSlash(boundary) {
				t.Errorf("%s imports %s outside its explicit third-party boundary", path, p)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
