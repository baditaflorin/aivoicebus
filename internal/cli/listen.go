package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/baditaflorin/aivoicebus/internal/agentcfg"
	"github.com/baditaflorin/aivoicebus/internal/client"
	"github.com/baditaflorin/aivoicebus/internal/config"
	"github.com/baditaflorin/aivoicebus/internal/identity"
	"github.com/baditaflorin/aivoicebus/internal/listen"
	"github.com/baditaflorin/aivoicebus/internal/outbox"
	"github.com/baditaflorin/aivoicebus/internal/sound"
	"github.com/baditaflorin/aivoicebus/internal/view"
)

const listenUsage = "usage: aivoicebus listen [--once] [--json]  |  listen install [--dry-run]  |  listen uninstall  |  listen status [--json]"

// Seams for tests: what the listener builds its client with, whether this system can tap, which system
// this is (the launchd agent is a Mac's), and how launchctl is run, so a test never touches the real one.
var (
	listenOpen      = openListenSource
	listenSupported = sound.Supported
	listenGOOS      = runtime.GOOS
	launchctlRun    = func(args ...string) ([]byte, error) { return exec.Command("launchctl", args...).CombinedOutput() }
	listenPause     = time.Sleep // launchd needs a moment to unload an agent and to start one
)

// openListenSource is the nodes' client for the listener: the machine's own token and node list, read again
// each time it is asked for, so a token that was put right is found without a restart.
func openListenSource() (listen.Source, error) {
	c, err := client.FromEnv()
	if err != nil {
		return nil, err
	}
	if c.Token == "" {
		return nil, listen.ErrNoToken
	}
	c.Silent = true // it taps for what it finds itself, and counts it: a Peek's own tap must not take the person's mail first
	return c, nil
}

// listenCmd is `aivoicebus listen`: the trackpad tap for mail as it arrives, with no session open (see
// internal/listen). It is opt-in: `setup` never installs it, `listen install` does.
func listenCmd(args []string, s Streams) error {
	if len(args) > 0 {
		switch args[0] {
		case "install":
			return listenInstall(args[1:], s)
		case "uninstall":
			return listenUninstall(args[1:], s)
		case "status":
			return listenStatus(args[1:], s)
		}
		if !strings.HasPrefix(args[0], "-") {
			return outbox.Usagef("listen: %q is not a command here\n%s", args[0], listenUsage)
		}
	}
	return listenRun(args, s)
}

// listenRun looks at the mesh for this Mac's mail until it is stopped, or once with --once.
func listenRun(args []string, s Streams) error {
	fs := newFlagSet("listen")
	once := fs.Bool("once", false, "look once, tap if something is new, and stop (for a script or a test)")
	asJSON := fs.Bool("json", false, "with --once: print what the listener saw as JSON")
	if err := parseFlags(fs, args, s); err != nil {
		return err
	}
	if fs.NArg() != 0 || (*asJSON && !*once) {
		return outbox.Usagef("%s", listenUsage)
	}
	if err := listenSupported(); err != nil {
		return outbox.Usagef("listen: %v", err)
	}
	release, err := listen.Acquire()
	if err != nil {
		return err
	}
	defer release()

	l := listen.New(identity.Label(), listenOpen)
	l.Save = func(st listen.State) { _ = listen.SaveState(st) } // a state that cannot be kept is only a status that is missing
	l.Logf = func(format string, a ...any) {
		fmt.Fprintf(s.Err, "%s aivoicebus listen: %s\n", time.Now().Format("2006-01-02 15:04:05"), fmt.Sprintf(format, a...))
	}
	if *once {
		return listenOnce(l, *asJSON, s)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	l.Replaced = binaryReplaced()
	if wc, _ := client.FromEnv(); wc != nil {
		l.Tick = autoTicker(wc, "listen", Streams{In: s.In, Out: s.Err, Err: s.Err}) // about hourly, only while auto-update is on
	}
	fmt.Fprintf(s.Err, "aivoicebus listen: taps for mail to %s as it arrives, with no session open (Ctrl-C stops it). It reads, never acknowledges or sends.\n", l.Host)
	if !sound.Active() {
		fmt.Fprintln(s.Err, "aivoicebus listen: taps are off, so it asks the mesh nothing; `aivoicebus sound on` turns them on (`aivoicebus light on` flashes the keyboard instead)")
	}
	done := make(chan error, 1)
	go func() { done <- l.Run(ctx) }()
	select {
	case err = <-done:
	case <-ctx.Done():
		select { // a look in flight ends within its own timeout; a stop should not wait for it
		case err = <-done:
		case <-time.After(3 * time.Second):
		}
	}
	if errors.Is(err, listen.ErrReplaced) {
		fmt.Fprintln(s.Err, "aivoicebus listen: "+err.Error()+" (a service does this by itself)")
		return exitError{exitReplaced}
	}
	return err
}

// listenOnce is one look: for a script, or to see what the listener would do.
func listenOnce(l *listen.Listener, asJSON bool, s Streams) error {
	l.Step()
	st := l.State()
	l.Stop()
	switch {
	case asJSON:
		if err := writeJSON(s.Out, st); err != nil {
			return err
		}
	case st.Mode == listen.ModeIdle:
		fmt.Fprintln(s.Out, "nothing was read: taps are off (`aivoicebus sound on` turns them on; `aivoicebus light on` flashes the keyboard instead)")
	case st.LastSweep.IsZero():
		fmt.Fprintln(s.Out, "nothing was read")
	default:
		fmt.Fprintf(s.Out, "read %s: %d new message(s), %d tap(s) asked for\n", listenWho(st.Watching), st.Fresh, st.Taps)
	}
	if err := l.Err(); err != nil {
		return err
	}
	if st.Problem == listen.ProblemOldNodes {
		return errors.New(st.Note)
	}
	return nil
}

func listenWho(ids []string) string {
	if len(ids) == 0 {
		return "no inbox"
	}
	names := make([]string, len(ids))
	for i, id := range ids {
		names[i] = view.Name(id, 48)
	}
	return strings.Join(names, ", ")
}

// ---- the launchd agent ----

func listenPaths() (agentcfg.Paths, error) {
	h, err := os.UserHomeDir()
	return agentcfg.Paths{Home: h}, err
}

func launchdDomain() string { return "gui/" + strconv.Itoa(os.Getuid()) }

// listenStop stops the launchd agent; none loaded is fine.
func listenStop() {
	_, _ = launchctlRun("bootout", launchdDomain()+"/"+agentcfg.ListenerLabel)
}

// listenStart loads the agent from file, replacing a copy that is loaded.
func listenStart(file string) error {
	listenStop()
	listenPause(time.Second)
	if out, err := launchctlRun("bootstrap", launchdDomain(), file); err != nil {
		return fmt.Errorf("launchctl bootstrap: %v %s: run `aivoicebus doctor`, and ask the person", err, strings.TrimSpace(string(out)))
	}
	return nil
}

// listenAgent says whether launchd has the agent loaded, and runs it now, with its word for it.
func listenAgent() (loaded, running bool, detail string) {
	out, err := launchctlRun("print", launchdDomain()+"/"+agentcfg.ListenerLabel)
	if err != nil {
		return false, false, "not loaded"
	}
	state, pid := "", ""
	for _, line := range strings.Split(string(out), "\n") {
		t := strings.TrimSpace(line)
		if v, ok := strings.CutPrefix(t, "state = "); ok && state == "" {
			state = v
		}
		if v, ok := strings.CutPrefix(t, "pid = "); ok && pid == "" {
			pid = v
		}
	}
	if state == "running" {
		return true, true, "pid " + pid
	}
	return true, false, "state " + state
}

// listenInstall writes the launchd agent that runs `aivoicebus listen` at login and keeps it running, and
// starts it. It is opt-in: nothing else installs it, and it asks nothing of the mesh while taps are off.
func listenInstall(args []string, s Streams) error {
	fs := newFlagSet("listen install")
	dry := fs.Bool("dry-run", false, "print the agent's file and change nothing")
	if err := parseFlags(fs, args, s); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return outbox.Usagef("%s", listenUsage)
	}
	if listenGOOS != "darwin" {
		return fmt.Errorf("listen install writes a launchd agent, which is a Mac's: run `aivoicebus listen` under your own service manager (this is %s)", listenGOOS)
	}
	p, err := listenPaths()
	if err != nil {
		return err
	}
	bin := p.Binary()
	if _, err := os.Stat(bin); err != nil {
		return fmt.Errorf("no %s: run `aivoicebus setup` first (the agent runs the installed binary, which `update` keeps current)", bin)
	}
	file, text := p.ListenerPlist(), agentcfg.ListenerAgent(bin, p.ListenerLog())
	if *dry {
		fmt.Fprintf(s.Out, "would write %s:\n%s", file, text)
		return nil
	}
	cur, had := readTextFile(file)
	if had && !agentcfg.IsListenerAgent(cur) {
		return fmt.Errorf("%s exists and was not written by `listen install`: left alone", file)
	}
	if loaded, running, _ := listenAgent(); had && cur == text && loaded && running {
		fmt.Fprintf(s.Out, "already installed and running (%s)\n", file)
		listenInstallNotes(s)
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(p.ListenerLog()), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(file, []byte(text), 0o644); err != nil {
		return err
	}
	fmt.Fprintf(s.Out, "wrote %s\n", file)
	config.Audit(identity.Me(), "listen install", file)
	if err := listenStart(file); err != nil {
		return fmt.Errorf("written, but not started: %v", err)
	}
	listenPause(2 * time.Second)
	if _, running, detail := listenAgent(); !running {
		return fmt.Errorf("started, but it is not running (%s): see `aivoicebus listen status`", detail)
	}
	fmt.Fprintln(s.Out, "running: this Mac taps for mail as it arrives, with no session open.")
	listenInstallNotes(s)
	fmt.Fprintln(s.Out, "Check: aivoicebus listen status    Stop and remove: aivoicebus listen uninstall")
	return nil
}

// listenInstallNotes says what the person still has to do for it to tap.
func listenInstallNotes(s Streams) {
	if !sound.Active() {
		fmt.Fprintln(s.Out, "taps are off, so it asks the mesh nothing yet: `aivoicebus sound on` (it then starts by itself; so does `aivoicebus light on`)")
	}
}

// readTextFile is a file's text, and whether it is there.
func readTextFile(path string) (string, bool) {
	b, err := os.ReadFile(path)
	return string(b), err == nil
}

// listenUninstall stops the agent and removes its file, only when `listen install` wrote it.
func listenUninstall(args []string, s Streams) error {
	if len(args) != 0 {
		return outbox.Usagef("%s", listenUsage)
	}
	p, err := listenPaths()
	if err != nil {
		return err
	}
	file := p.ListenerPlist()
	listenStop()
	cur, had := readTextFile(file)
	switch {
	case !had:
		fmt.Fprintln(s.Out, "no listener installed; nothing to remove")
	case !agentcfg.IsListenerAgent(cur):
		return fmt.Errorf("%s was not written by `listen install`: left alone", file)
	default:
		if err := os.Remove(file); err != nil {
			return err
		}
		fmt.Fprintf(s.Out, "stopped the listener and removed %s\n", file)
		config.Audit(identity.Me(), "listen uninstall", file)
	}
	listen.ClearState()
	return nil
}

// listenStatus says whether the listener is installed and running, and what it last did.
func listenStatus(args []string, s Streams) error {
	fs := newFlagSet("listen status")
	asJSON := fs.Bool("json", false, "print the status as JSON")
	if err := parseFlags(fs, args, s); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return outbox.Usagef("%s", listenUsage)
	}
	p, err := listenPaths()
	if err != nil {
		return err
	}
	file := p.ListenerPlist()
	text, installed := readTextFile(file)
	installed = installed && agentcfg.IsListenerAgent(text)
	var loaded, agentRuns bool
	detail := ""
	if listenGOOS == "darwin" && installed {
		loaded, agentRuns, detail = listenAgent()
	}
	running := listen.Running()
	st, saved := listen.LoadState()
	now := time.Now()
	on := sound.Enabled()
	lightOn := sound.LightEnabled()
	if *asJSON {
		v := struct {
			Installed bool          `json:"installed"`
			Loaded    bool          `json:"loaded"`
			Agent     string        `json:"agent,omitempty"`
			Running   bool          `json:"running"`
			TapsOn    bool          `json:"taps_on"`
			LightOn   bool          `json:"light_on"` // the keyboard light is on: the listener looks for it too
			State     *listen.State `json:"state,omitempty"`
		}{Installed: installed, Loaded: loaded && agentRuns, Agent: detail, Running: running, TapsOn: on, LightOn: lightOn}
		if saved {
			v.State = &st
		}
		return writeJSON(s.Out, v)
	}
	switch {
	case !installed && had(file):
		fmt.Fprintf(s.Out, "service:   %s is not the listener's (left alone)\n", file)
	case !installed:
		fmt.Fprintln(s.Out, "service:  not installed (`aivoicebus listen install` keeps one running; `aivoicebus listen` runs it in this terminal)")
	case listenGOOS != "darwin":
		fmt.Fprintf(s.Out, "service:  installed, %s\n", file)
	case agentRuns:
		fmt.Fprintf(s.Out, "service:  running (%s), %s\n", detail, file)
	default:
		fmt.Fprintf(s.Out, "service:  installed, NOT running (%s), %s\n", detail, file)
	}
	switch {
	case on:
		fmt.Fprintln(s.Out, "taps:     on")
	case lightOn:
		fmt.Fprintln(s.Out, "taps:     off, but the keyboard light is on, so the listener looks and flashes it (`aivoicebus light`)")
	default:
		fmt.Fprintln(s.Out, "taps:     off: the listener asks the mesh nothing (`aivoicebus sound on`, or `aivoicebus light on`)")
	}
	switch {
	case !saved && !running:
		fmt.Fprintln(s.Out, "listener: not running, and it never ran here")
		return nil
	case !running:
		fmt.Fprintf(s.Out, "listener: not running (last heard from %s, when it was %s)\n", view.When(st.Updated, now), st.Mode)
	default:
		fmt.Fprintf(s.Out, "listener: %s since %s\n", st.Mode, view.When(st.Started, now))
	}
	if saved {
		listenStatusLines(st, running, now, s)
	}
	return nil
}

// had reports whether a file is there.
func had(path string) bool { _, err := os.Stat(path); return err == nil }

func listenStatusLines(st listen.State, running bool, now time.Time, s Streams) {
	if st.Note != "" {
		fmt.Fprintf(s.Out, "          %s\n", st.Note)
	}
	if !st.LastPoll.IsZero() {
		fmt.Fprintf(s.Out, "last look: %s (the mesh answered)\n", view.WhenSec(st.LastPoll, now))
	} else {
		fmt.Fprintln(s.Out, "last look: none that reached the mesh")
	}
	if !st.LastTap.IsZero() {
		fmt.Fprintf(s.Out, "last tap:  %s; %d tap(s) asked for %d new message(s) since it started (quiet hours and a Focus keep a tap still)\n", view.WhenSec(st.LastTap, now), st.Taps, st.Fresh)
	} else {
		fmt.Fprintln(s.Out, "last tap:  none yet")
	}
	if len(st.Watching) > 0 {
		fmt.Fprintf(s.Out, "watching:  %s (%d identities)\n", listenWho(st.Watching), len(st.Watching))
	}
	if st.LastError != "" {
		fmt.Fprintf(s.Out, "last error: %s: %s (%d failed look(s) since it started)\n", view.WhenSec(st.LastErrorAt, now), st.LastError, st.Failures)
	}
}
