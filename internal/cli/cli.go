// Package cli maps `aivoicebus <command>` onto the other packages. It owns
// argument parsing, output wording and exit codes, and nothing else.
package cli

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"slices"
	"time"

	"github.com/baditaflorin/aivoicebus/internal/client"
	"github.com/baditaflorin/aivoicebus/internal/config"
	"github.com/baditaflorin/aivoicebus/internal/identity"
	"github.com/baditaflorin/aivoicebus/internal/msg"
	"github.com/baditaflorin/aivoicebus/internal/myleases"
	"github.com/baditaflorin/aivoicebus/internal/outbox"
	"github.com/baditaflorin/aivoicebus/internal/version"
	"github.com/baditaflorin/aivoicebus/internal/view"
)

// Streams are the process's standard streams, injectable for tests.
type Streams struct {
	In       io.Reader
	Out, Err io.Writer
}

// command runs one subcommand. A returned error is reported as "error: ..."
// with the exit code exitCode gives it (1 unless it is a kind a script can act on), unless it is an
// exitError or client.ErrNoURL. With --json the failure is one JSON object on stderr instead.
type command func(args []string, s Streams) error

var commands map[string]command

func init() {
	commands = map[string]command{
		"serve":   serve,
		"send":    send,
		"inbox":   inbox,
		"news":    newsCmd,
		"ack":     ack,
		"retract": retractCmd,
		"amend":   amendCmd,
		"thread":  thread,
		"who":     who,
		"whoami":  whoami,
		"name":    nameCmd,
		"role":    roleCmd,
		"owner":   ownerCmd,
		"hook":    hookCmd,
		"setup":   setup,
		"doctor":  doctor,
		"join":    join,
		"start":   startCmd,
		"mesh":    meshCmd,
		"nodes":   nodesCmd,
		"quiet":   quietCmd,
		"sound":   soundCmd,
		"tap":     tapCmd,
		"light":   lightCmd,
		"listen":  listenCmd,
		"reply":   reply,
		"mcp":     mcpCmd,
		"export":  exportCmd,
		"import":  importCmd,
		"usage":   usageCmd,
		"version": versionCmd,
		"update":  updateCmd,
		"release": releaseCmd,
		"secret":  secretCmd,
		"get":     getCmd,
		"tail":    tailCmd,

		"uninstall": uninstallCmd,
		"trust-key": trustKeyCmd,
		"help":      helpCmd,
		"view":      viewCmd,
		"demo":      demoCmd,
		"task":      taskCmd,
		"ask":       askCmd,
		"claim":     claimCmd,
		"decline":   declineCmd,
		"deliver":   deliverCmd,
		"queue":     queueCmd,
		"wait":      waitCmd,
		"ping":      pingCmd,
		"status":    statusCmd,
		"handoff":   handoffCmd,
		"lease":     leaseCmd,
		"room":      roomCmd,
		"keys":      keysCmd,
		"ssh-keys":  sshKeysCmd,
		"worker":    workerCmd,
		"forward":   forwardCmd,
		"run":       runCmd,

		"trust-codex":   trustCodexCmd,
		"watch":         watchCmd,
		"schedule":      scheduleCmd,
		"approve":       approveCmd,
		"cancel":        cancelCmd,
		"pause":         pauseCmd,
		"held":          heldCmd,
		"needs":         needsCmd,
		"stats":         statsCmd,
		"done":          doneCmd,
		"ask-human":     askHumanCmd,
		"answer":        answerCmd,
		"progress":      progressCmd,
		"stuck":         stuckCmd,
		"audit":         auditCmd,
		"unhold":        unholdCmd,
		"tokens":        tokensCmd,
		"retro":         retroCmd,
		"fleet":         fleetCmd,
		"completion":    completionCmd,
		"__complete":    completeCmd,
		"token":         tokenCmd,
		"resume":        resumeCmd,
		"approver":      approverCmd,
		"question-hook": questionHookCmd,
		"person":        personCmd,
		"say":           sayCmd,
		"deny":          denyCmd,
		"incident":      incidentCmd,
		"state":         stateCmd,
		"proposal":      proposalCmd,
		"share":         shareCmd,
		"after":         afterCmd,
		"desired":       desiredCmd,
	}
}

// exitError carries an exit code for failures already reported to the user
// (flag errors, -h).
type exitError struct{ code int }

func (e exitError) Error() string { return fmt.Sprintf("exit %d", e.code) }

// Run executes one aivoicebus invocation and returns its exit code.
func Run(args []string, s Streams) int {
	args, colour, err := takeColour(args)
	if err != nil {
		fmt.Fprintln(s.Err, "error:", err)
		return exitCode(err)
	}
	setLaunchEnv(os.Environ()) // what `after` hands its command: the environment as typed, before the settings file adds to it
	config.LoadEnvFile()
	client.SetRelease(version.Release) // every request says which release this machine runs (aivoicebus fleet)
	if len(args) < 1 {
		fmt.Fprintln(s.Err, "usage: aivoicebus <command> [flags]   (aivoicebus help lists the commands)")
		return 2
	}
	if args[0] == "-h" || args[0] == "-help" || args[0] == "--help" {
		printHelp(s.Out)
		return 0
	}
	if agentReader(args[0]) {
		view.Screen = screenForAgent // peer text an agent reads passes msg.HoldReason
	}
	if args[0] == "--version" || args[0] == "-version" { // what every program answers to
		args = append([]string{"version"}, args[1:]...)
	}
	cmd, ok := commands[args[0]]
	if !ok {
		config.NoteFriction(identity.Me(), "cli:unknown", "unknown-command", "") // not the word tried: it could be anything
		fmt.Fprintln(s.Err, "error:", view.Sanitise(unknownCommand(args[0]).Error()))
		return 1
	}
	s = withColour(args[0], colour, s)
	var counted *countingWriter
	if agentReads[args[0]] && os.Getenv("AIVOICEBUS_AGENT") != "" { // an agent session ran it: its output is context
		counted = &countingWriter{w: s.Out}
		s.Out = counted
	}
	var held *capped
	if limit := outputLimit(args[0], args[1:]); limit > 0 { // inside the count, which sees what is shown
		held = &capped{to: s.Out, limit: limit}
		s.Out = held
	}
	err = cmd(args[1:], s)
	if held != nil {
		held.release(s.Err, args[0])
	}
	if counted != nil {
		config.NoteUsage(identity.Me(), "cli:"+args[0], counted.n)
	}
	code := exitCode(err)
	noteFriction(args[0], args[1:], err, code)
	tendLeases(args[0], s)
	err = withNextStep(err, args[0])
	var ee exitError
	switch {
	case err == nil, errors.As(err, &ee):
	case wantsJSON(args[1:]):
		jsonFailure(s.Err, err, code)
	case errors.Is(err, client.ErrNoURL):
		fmt.Fprintln(s.Err, err)
	default:
		fmt.Fprintln(s.Err, "error:", view.Sanitise(err.Error()))
	}
	return code
}

// tendLeases extends, or reports the end of, the leases of the agent session that just ran command
// (package myleases). Its lines go to stderr, so a command's output stays what a script parses.
func tendLeases(command string, s Streams) {
	if command == "hook" || command == "question-hook" || command == "mcp" || command == "lease" {
		return // the hooks tend them themselves, and `lease` is about them already
	}
	if agent, _ := identity.AgentCaller(); !agent {
		return
	}
	me := identity.Me()
	if !myleases.Due(me, time.Now()) {
		return
	}
	c, err := client.FromEnv()
	if err != nil {
		return
	}
	c.Warn = io.Discard
	for _, line := range myleases.Tend(c, me, time.Now()) {
		fmt.Fprintln(s.Err, line)
	}
}

// agentReader reports whether an agent reads what command prints: the hooks and the MCP server
// always, other commands when run in an agent's session. Only Claude Code's hook exports
// AIVOICEBUS_AGENT, so the session is found the way the person's own commands find it
// (identity.AgentCaller: the variable, or an agent tool above this process): a Codex or Gemini
// shell is an agent's session too.
func agentReader(command string) bool {
	if command == "hook" || command == "question-hook" || command == "mcp" {
		return true
	}
	agent, _ := identity.AgentCaller()
	return agent
}

// screenForAgent holds back a message msg.HoldReason objects to, unless the person released it,
// and notes it for `aivoicebus held`.
func screenForAgent(m msg.Message) string {
	why := msg.HoldReason(m)
	if why == "" || config.Released(m.ID) {
		return ""
	}
	config.NoteHeld(m.ID, why, msg.HeldUntil(m))
	return why
}

// agentReads are the commands whose output an agent reads into its context.
var agentReads = map[string]bool{"inbox": true, "news": true, "wait": true, "thread": true, "queue": true, "status": true, "needs": true, "ping": true, "who": true, "usage": true, "ask": true, "share": true, "retro": true, "desired": true}

type countingWriter struct {
	w io.Writer
	n int
}

func (c *countingWriter) Write(p []byte) (int, error) {
	n, err := c.w.Write(p)
	c.n += n
	return n, err
}

// parseFlags parses args into fs; flag errors are printed by the flag package
// and surface as exit code 2 (0 for -h).
func parseFlags(fs *flag.FlagSet, args []string, s Streams) error {
	// Under --json a flag error is the JSON error object Run prints, not the flag package's text.
	asJSON := wantsJSON(args) && !slices.ContainsFunc(args, func(a string) bool { return a == "-h" || a == "-help" || a == "--help" })
	var printed bytes.Buffer // the flag package's words, held until it is known which to show
	fs.SetOutput(&printed)
	err := fs.Parse(args)
	switch {
	case err == nil:
		return nil
	case errors.Is(err, flag.ErrHelp):
		_, _ = s.Err.Write(printed.Bytes())
		return exitError{0}
	}
	hint := flagHint(fs, err)
	switch {
	case asJSON && hint != "":
		return outbox.Usagef("%v. %s", err, hint)
	case asJSON:
		return outbox.Usagef("%v", err)
	case hint != "": // in place of the whole flag list: an agent reads the first lines
		fmt.Fprintf(s.Err, "%s\n%s\n", view.Sanitise(err.Error()), view.Sanitise(hint))
	default:
		_, _ = s.Err.Write(printed.Bytes())
	}
	return exitError{2}
}

// wantsHelp reports whether args ask for help (-h, -help, --help) as their first word, for the
// commands that take no flags and so have no flag set to print a usage from.
func wantsHelp(args []string) bool {
	return len(args) > 0 && (args[0] == "-h" || args[0] == "-help" || args[0] == "--help")
}

func newFlagSet(name string) *flag.FlagSet { return flag.NewFlagSet(name, flag.ContinueOnError) }

// stdinOrNil returns r unless it is an interactive terminal (or unusable), in
// which case there is no piped input to read.
func stdinOrNil(r io.Reader) io.Reader {
	if f, ok := r.(*os.File); ok {
		if fi, err := f.Stat(); err != nil || fi.Mode()&os.ModeCharDevice != 0 {
			return nil
		}
	}
	return r
}
