package cli

import (
	"encoding/json"
	"errors"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/baditaflorin/aivoicebus/internal/agentcfg"
	"github.com/baditaflorin/aivoicebus/internal/client"
	"github.com/baditaflorin/aivoicebus/internal/identity"
	"github.com/baditaflorin/aivoicebus/internal/listen"
	"github.com/baditaflorin/aivoicebus/internal/msg"
	"github.com/baditaflorin/aivoicebus/internal/server"
	"github.com/baditaflorin/aivoicebus/internal/store"
)

// listenRig is one real node, a HOME of its own with taps on (the helper is not built in it, so no real
// trackpad is ever tapped), and the listener's seams held: it may run on any system, and launchctl is a
// recorder that never reaches the real one.
type listenRig struct {
	t        *testing.T
	home     string
	store    *store.Store
	launchd  []string // every launchctl call, as one string
	running  bool     // what `launchctl print` says
	hostname string
}

func newListenRig(t *testing.T) *listenRig {
	t.Helper()
	s, err := store.Open(t.TempDir(), "n1")
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(server.NewHandler(s, "tok"))
	t.Cleanup(srv.Close)
	// The machine name in an identity is the label (hostname plus chip, or a pinned AIVOICEBUS_HOST), never the plain
	// hostname: a label that differs from it is what makes a listener watching the wrong inbox fail these tests.
	t.Setenv("AIVOICEBUS_HOST", "mac-under-test")
	r := &listenRig{t: t, home: t.TempDir(), store: s, hostname: identity.Label()}
	t.Setenv("HOME", r.home)
	t.Setenv("AIVOICEBUS_URL", srv.URL)
	t.Setenv("AIVOICEBUS_TOKEN", "tok")
	t.Setenv("AIVOICEBUS_AGENT", "")
	t.Setenv("AIVOICEBUS_SOUND", "1")

	oldSupported, oldGOOS, oldLaunchctl, oldPause := listenSupported, listenGOOS, launchctlRun, listenPause
	t.Cleanup(func() {
		listenSupported, listenGOOS, launchctlRun, listenPause = oldSupported, oldGOOS, oldLaunchctl, oldPause
	})
	listenSupported = func() error { return nil }
	listenGOOS = "darwin"
	listenPause = func(_ time.Duration) {}
	launchctlRun = func(args ...string) ([]byte, error) {
		r.launchd = append(r.launchd, strings.Join(args, " "))
		if len(args) > 0 && args[0] == "print" {
			if !r.running {
				return []byte("Could not find service"), errors.New("exit status 113")
			}
			return []byte("org.aivoicebus.listen = {\n\tstate = running\n\tpid = 4242\n}"), nil
		}
		if len(args) > 0 && args[0] == "bootstrap" {
			r.running = true
		}
		if len(args) > 0 && args[0] == "bootout" {
			r.running = false
		}
		return nil, nil
	}
	return r
}

// bin makes the installed binary `listen install` points the agent at.
func (r *listenRig) bin() string {
	p := agentcfg.Paths{Home: r.home}.Binary()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		r.t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte("#!/bin/sh\n"), 0o755); err != nil {
		r.t.Fatal(err)
	}
	return p
}

func (r *listenRig) plist() string { return agentcfg.Paths{Home: r.home}.ListenerPlist() }

// toThePerson sends a message from another Mac to this one's person, as a node would be given it.
func (r *listenRig) toThePerson(id string) {
	r.t.Helper()
	if _, err := r.store.Send(msg.Message{ID: id, From: "air/claude.a1", To: r.hostname + "/human", Body: "BODY-" + id, Prio: msg.PrioAsk}); err != nil {
		r.t.Fatal(err)
	}
}

func (r *listenRig) once(extra ...string) (code int, out, errOut string) {
	r.t.Helper()
	return run(r.t, "", append([]string{"listen", "--once"}, extra...)...)
}

func (r *listenRig) state() listen.State {
	r.t.Helper()
	st, ok := listen.LoadState()
	if !ok {
		r.t.Fatal("no state was saved")
	}
	return st
}

func TestListenTapsOnceForMailToThePersonWithNoSessionAndALaterReadMakesNone(t *testing.T) {
	r := newListenRig(t)
	r.toThePerson("aaaaaaaaaa")

	code, out, e := r.once("--json")
	var st listen.State
	if code != 0 || json.Unmarshal([]byte(out), &st) != nil {
		t.Fatalf("%d %q %q", code, out, e)
	}
	if st.Fresh != 1 || st.Taps != 1 || !strings.Contains(strings.Join(st.Watching, " "), r.hostname+"/human") {
		t.Fatalf("one message, one tap, the person's inbox read: %+v", st)
	}
	if strings.Contains(out, "BODY-") || strings.Contains(out, "aaaaaaaaaa") {
		t.Fatalf("what it prints holds no message: %s", out)
	}

	// no session was made of the person or of the listener: the roster is empty
	c, err := client.FromEnv()
	if err != nil {
		t.Fatal(err)
	}
	es, err := c.RosterAll()
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range es {
		if msg.HostOf(e.Me) == r.hostname {
			t.Fatalf("a look that makes a session of this machine (or its person) would show here: %v", es)
		}
	}
	// and nothing was acknowledged: the message still waits for whoever reads it
	if ms, err := c.Peek(r.hostname + "/human"); err != nil || len(ms) != 1 {
		t.Fatalf("still unread: %v %v", ms, err)
	}

	// a second look finds nothing that is news; a session reading the mail is silent as well
	if code, out, _ := r.once("--json"); code != 0 || json.Unmarshal([]byte(out), &st) != nil || st.Fresh != 0 || st.Taps != 0 {
		t.Fatalf("%d %q", code, out)
	}
	if _, err := c.Inbox(r.hostname+"/human", false); err != nil {
		t.Fatal(err)
	}
	if code, out, _ := r.once("--json"); code != 0 || json.Unmarshal([]byte(out), &st) != nil || st.Fresh != 0 {
		t.Fatalf("%d %q", code, out)
	}

	// the plain output says what it did, in words, without a message in it
	r.toThePerson("bbbbbbbbbb")
	if code, out, _ := r.once(); code != 0 || !strings.Contains(out, "1 new message(s), 1 tap(s) asked for") || strings.Contains(out, "BODY-") {
		t.Fatalf("%d %q", code, out)
	}
}

func TestListenReadsNothingWhileTapsAreOff(t *testing.T) {
	r := newListenRig(t)
	t.Setenv("AIVOICEBUS_SOUND", "0")
	r.toThePerson("aaaaaaaaaa")
	code, out, _ := r.once()
	if code != 0 || !strings.Contains(out, "taps are off") {
		t.Fatalf("%d %q", code, out)
	}
	c, _ := client.FromEnv()
	if es, _ := c.RosterAll(); len(es) != 1 || msg.HostOf(es[0].Me) == r.hostname { // only the sender of the mail is there
		t.Fatalf("%v", es)
	}
	t.Setenv("AIVOICEBUS_SOUND", "1")
	if code, out, _ := r.once("--json"); code != 0 || !strings.Contains(out, `"fresh": 1`) {
		t.Fatalf("what arrived while taps were off taps when they are turned on: %d %q", code, out)
	}
}

func TestListenSaysWhatIsWrongWithTheMeshAndTheTokenAndExitsWithTheRightCode(t *testing.T) {
	r := newListenRig(t)

	t.Setenv("AIVOICEBUS_TOKEN", "not-the-token")
	code, _, e := r.once()
	if code != exitRejected || !strings.Contains(e, "refus") {
		t.Fatalf("a refused token is exit %d: %d %q", exitRejected, code, e)
	}
	if st := r.state(); st.Problem != listen.ProblemToken || st.Mode != listen.ModeStopped {
		t.Fatalf("%+v", st)
	}

	t.Setenv("AIVOICEBUS_TOKEN", "")
	if code, _, e := r.once(); code == 0 || !strings.Contains(e, "no token") {
		t.Fatalf("no token: %d %q", code, e)
	}

	t.Setenv("AIVOICEBUS_TOKEN", "tok")
	t.Setenv("AIVOICEBUS_URL", "http://127.0.0.1:1")
	if code, _, e := r.once(); code != exitUnreachable || !strings.Contains(e, "no node reachable") {
		t.Fatalf("no node answering is exit %d: %d %q", exitUnreachable, code, e)
	}
	if st := r.state(); st.LastError == "" || st.Failures == 0 {
		t.Fatalf("it is in the status: %+v", st)
	}
}

func TestListenRefusesAThingThatIsNotAMac(t *testing.T) {
	r := newListenRig(t)
	listenSupported = func() error { return errors.New("the trackpad can be tapped on macOS only (this is linux)") }
	if code, _, e := r.once(); code != exitUsage || !strings.Contains(e, "macOS only") {
		t.Fatalf("%d %q", code, e)
	}
	listenGOOS = "linux"
	if code, _, e := run(t, "", "listen", "install"); code == 0 || !strings.Contains(e, "launchd agent, which is a Mac's") {
		t.Fatalf("%d %q", code, e)
	}
	if _, err := os.Stat(filepath.Join(r.home, "Library")); err == nil {
		t.Fatal("nothing was written")
	}
}

func TestListenUsage(t *testing.T) {
	newListenRig(t)
	for _, args := range [][]string{{"listen", "frobnicate"}, {"listen", "--json"}, {"listen", "install", "now"}, {"listen", "uninstall", "x"}, {"listen", "status", "x"}, {"listen", "--once", "extra"}} {
		if code, _, e := run(t, "", args...); code != exitUsage || !strings.Contains(e, "usage: aivoicebus listen") && !strings.Contains(e, "flag") {
			t.Errorf("%v: %d %q", args, code, e)
		}
	}
}

func TestOnlyOneListenerRunsAtATimeAndOnceSaysSo(t *testing.T) {
	r := newListenRig(t)
	release, err := listen.Acquire()
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if code, _, e := r.once(); code == 0 || !strings.Contains(e, "already running") {
		t.Fatalf("%d %q", code, e)
	}
}

func TestListenInstallWritesTheAgentStartsItAndIsIdempotent(t *testing.T) {
	r := newListenRig(t)
	if code, _, e := run(t, "", "listen", "install"); code == 0 || !strings.Contains(e, "run `aivoicebus setup` first") {
		t.Fatalf("no installed binary yet: %d %q", code, e)
	}
	bin := r.bin()

	// a dry run shows the file and writes nothing
	if code, out, _ := run(t, "", "listen", "install", "--dry-run"); code != 0 || !strings.Contains(out, "would write") || !strings.Contains(out, bin) {
		t.Fatalf("%d %q", code, out)
	}
	if _, err := os.Stat(r.plist()); err == nil || len(r.launchd) != 0 {
		t.Fatal("a dry run changed something")
	}

	code, out, e := run(t, "", "listen", "install")
	if code != 0 || !strings.Contains(out, "running:") || !strings.Contains(out, "listen status") {
		t.Fatalf("%d %q %q", code, out, e)
	}
	b, err := os.ReadFile(r.plist())
	if err != nil || !agentcfg.IsListenerAgent(string(b)) || !strings.Contains(string(b), bin) {
		t.Fatalf("%v %s", err, b)
	}
	if got := strings.Join(r.launchd, "\n"); !strings.Contains(got, "bootstrap gui/") || !strings.Contains(got, r.plist()) || !strings.Contains(got, "bootout gui/") {
		t.Fatalf("an older copy is unloaded, then this one loaded: %q", got)
	}
	if !strings.Contains(out, "running") {
		t.Fatal("it says it runs")
	}

	// again: nothing to do, and launchd is not asked to load it a second time
	r.launchd = nil
	code, out, _ = run(t, "", "listen", "install")
	if code != 0 || !strings.Contains(out, "already installed and running") {
		t.Fatalf("%d %q", code, out)
	}
	for _, c := range r.launchd {
		if strings.HasPrefix(c, "bootstrap") {
			t.Fatalf("loaded again: %q", r.launchd)
		}
	}
	if after, _ := os.ReadFile(r.plist()); string(after) != string(b) {
		t.Fatal("the file changed")
	}

	// installed but not running (the person stopped it by hand): install starts it
	r.running = false
	r.launchd = nil
	if code, out, _ = run(t, "", "listen", "install"); code != 0 || !strings.Contains(out, "running:") {
		t.Fatalf("%d %q", code, out)
	}
}

func TestListenInstallWithTapsOffSaysTheyAreOffAndLeavesAFileThatIsNotItsOwn(t *testing.T) {
	r := newListenRig(t)
	t.Setenv("AIVOICEBUS_SOUND", "0")
	r.bin()
	if code, out, _ := run(t, "", "listen", "install"); code != 0 || !strings.Contains(out, "taps are off") || !strings.Contains(out, "sound on") {
		t.Fatalf("%d %q", code, out)
	}
	run(t, "", "listen", "uninstall")

	mine := "<plist>somebody else's agent</plist>\n"
	if err := os.MkdirAll(filepath.Dir(r.plist()), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(r.plist(), []byte(mine), 0o644); err != nil {
		t.Fatal(err)
	}
	r.launchd = nil
	if code, _, e := run(t, "", "listen", "install"); code == 0 || !strings.Contains(e, "was not written by") {
		t.Fatalf("%d %q", code, e)
	}
	if code, _, e := run(t, "", "listen", "uninstall"); code == 0 || !strings.Contains(e, "left alone") {
		t.Fatalf("%d %q", code, e)
	}
	if got, _ := os.ReadFile(r.plist()); string(got) != mine {
		t.Fatalf("overwritten: %q", got)
	}
	for _, c := range r.launchd {
		if strings.HasPrefix(c, "bootstrap") {
			t.Fatalf("a file that is not its own was loaded: %q", r.launchd)
		}
	}
}

func TestListenUninstallStopsRemovesAndIsIdempotent(t *testing.T) {
	r := newListenRig(t)
	r.bin()
	if code, out, _ := run(t, "", "listen", "uninstall"); code != 0 || !strings.Contains(out, "nothing to remove") {
		t.Fatalf("nothing installed: %d %q", code, out)
	}
	run(t, "", "listen", "install")
	r.toThePerson("aaaaaaaaaa")
	r.once() // leaves a state and a lock file

	r.launchd = nil
	code, out, _ := run(t, "", "listen", "uninstall")
	if code != 0 || !strings.Contains(out, "removed") {
		t.Fatalf("%d %q", code, out)
	}
	if _, err := os.Stat(r.plist()); err == nil {
		t.Fatal("the file is still there")
	}
	if got := strings.Join(r.launchd, "\n"); !strings.Contains(got, "bootout gui/") {
		t.Fatalf("it is stopped: %q", got)
	}
	if _, ok := listen.LoadState(); ok {
		t.Fatal("its state went with it")
	}
	if code, out, _ := run(t, "", "listen", "uninstall"); code != 0 || !strings.Contains(out, "nothing to remove") {
		t.Fatalf("%d %q", code, out)
	}
}

func TestSetupDoesNotInstallTheListenerAndUninstallAndPurgeRemoveIt(t *testing.T) {
	r := newListenRig(t)
	t.Setenv("AIVOICEBUS_URL", "")
	if code, _, e := run(t, "", "setup", "--yes", "--url", "http://127.0.0.1:7777"); code != 0 {
		t.Fatalf("%d %q", code, e)
	}
	if _, err := os.Stat(r.plist()); err == nil {
		t.Fatal("setup installed the listener: it is opt-in")
	}
	if len(r.launchd) != 0 {
		t.Fatalf("setup asked launchd for something: %v", r.launchd)
	}
	for _, purge := range []bool{false, true} {
		if code, out, _ := run(t, "", "listen", "install"); code != 0 {
			t.Fatalf("%d %q", code, out)
		}
		args := []string{"uninstall", "--yes"}
		if purge {
			args = append(args, "--purge")
		}
		r.launchd = nil
		code, out, e := run(t, "", args...)
		if code != 0 || !strings.Contains(out, "listener") {
			t.Fatalf("%v: %d %q %q", args, code, out, e)
		}
		if _, err := os.Stat(r.plist()); err == nil {
			t.Fatalf("%v left the agent's file", args)
		}
		if got := strings.Join(r.launchd, "\n"); !strings.Contains(got, "bootout gui/") {
			t.Fatalf("%v: it is stopped, not just deleted: %q", args, got)
		}
		r.bin() // the purge removed the binary; the next round needs it
	}
	// a dry run changes nothing and says it would
	run(t, "", "listen", "install")
	r.launchd = nil
	if code, out, _ := run(t, "", "uninstall", "--dry-run"); code != 0 || !strings.Contains(out, "listener") {
		t.Fatalf("%d %q", code, out)
	}
	if _, err := os.Stat(r.plist()); err != nil || len(r.launchd) != 0 {
		t.Fatalf("a dry run removed it or stopped it: %v", r.launchd)
	}
}

func TestListenStatusSaysWhatTheListenerIsDoing(t *testing.T) {
	r := newListenRig(t)
	code, out, _ := run(t, "", "listen", "status")
	if code != 0 || !strings.Contains(out, "not installed") || !strings.Contains(out, "never ran here") || !strings.Contains(out, "taps:     on") {
		t.Fatalf("%d %q", code, out)
	}
	if _, err := os.Stat(filepath.Join(r.home, ".config", "aivoicebus", "listen.lock")); err == nil {
		t.Fatal("asking changed something")
	}

	r.bin()
	run(t, "", "listen", "install")
	r.toThePerson("aaaaaaaaaa")
	r.once() // a listener ran once and left its state; none is running now

	code, out, _ = run(t, "", "listen", "status")
	for _, want := range []string{"service:  running (pid 4242)", "taps:     on", "not running", "last look:", "last tap:", "watching:", r.hostname + "/human"} {
		if code != 0 || !strings.Contains(out, want) {
			t.Fatalf("missing %q in %d:\n%s", want, code, out)
		}
	}
	if strings.Contains(out, "BODY-") || strings.Contains(out, "aaaaaaaaaa") {
		t.Fatalf("a message in the status: %s", out)
	}

	// a listener that runs, with an error
	release, err := listen.Acquire()
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	t.Setenv("AIVOICEBUS_TOKEN", "wrong")
	l := listen.New(r.hostname, openListenSource)
	l.Step()
	st := l.State()
	if err := listen.SaveState(st); err != nil {
		t.Fatal(err)
	}
	code, out, _ = run(t, "", "listen", "status")
	if code != 0 || !strings.Contains(out, "listener: backoff") || !strings.Contains(out, "last error:") || !strings.Contains(out, "token") {
		t.Fatalf("%d:\n%s", code, out)
	}

	code, out, _ = run(t, "", "listen", "status", "--json")
	var v struct {
		Installed bool          `json:"installed"`
		Loaded    bool          `json:"loaded"`
		Running   bool          `json:"running"`
		TapsOn    bool          `json:"taps_on"`
		State     *listen.State `json:"state"`
	}
	if code != 0 || json.Unmarshal([]byte(out), &v) != nil || !v.Installed || !v.Loaded || !v.Running || !v.TapsOn || v.State == nil || v.State.Problem != listen.ProblemToken {
		t.Fatalf("%d %s %+v", code, out, v)
	}

	t.Setenv("AIVOICEBUS_SOUND", "0")
	if _, out, _ := run(t, "", "listen", "status"); !strings.Contains(out, "taps:     off") {
		t.Fatalf("%s", out)
	}
}

func TestListenIsInTheHelpAndCompletion(t *testing.T) {
	newListenRig(t)
	code, out, _ := run(t, "", "help")
	if code != 0 || !strings.Contains(out, "listen") {
		t.Fatalf("%d", code)
	}
	if code, out, _ := run(t, "", "help", "listen"); code != 0 || !strings.Contains(out, "aivoicebus listen -h") {
		t.Fatalf("help listen: %d %q", code, out)
	}
	if code, _, e := run(t, "", "listen", "-h"); code != 0 || !strings.Contains(e, "-once") || !strings.Contains(e, "-json") {
		t.Fatalf("listen -h shows its flags: %d %q", code, e)
	}
}
