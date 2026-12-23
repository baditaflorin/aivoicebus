package cli

import (
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/baditaflorin/aivoicebus/internal/agentcfg"
	"github.com/baditaflorin/aivoicebus/internal/assets"
	"github.com/baditaflorin/aivoicebus/internal/client"
	"github.com/baditaflorin/aivoicebus/internal/config"
	"github.com/baditaflorin/aivoicebus/internal/identity"
	"github.com/baditaflorin/aivoicebus/internal/msg"
	"github.com/baditaflorin/aivoicebus/internal/outbox"
	"github.com/baditaflorin/aivoicebus/internal/release"
	"github.com/baditaflorin/aivoicebus/internal/version"
	"github.com/baditaflorin/aivoicebus/internal/view"
)

// executable is the running binary; a variable so tests can point it at a stand-in.
var executable = os.Executable

func versionCmd(args []string, s Streams) error {
	fs := newFlagSet("version")
	asJSON := fs.Bool("json", false, "print the version and release as JSON")
	if err := parseFlags(fs, args, s); err != nil {
		return err
	}
	if *asJSON {
		return writeJSON(s.Out, struct {
			Version string `json:"version"`
			Release string `json:"release"`
		}{version.String(), version.Release})
	}
	fmt.Fprintln(s.Out, version.String())
	return nil
}

// usageCmd prints the card an agent reads before it sends; `usage TOPIC` one section of the how-to,
// --full the whole of it.
func usageCmd(args []string, s Streams) error {
	fs := newFlagSet("usage")
	full := fs.Bool("full", false, "print the whole how-to (about 30 KB); `usage TOPIC` prints one section of it, under 3 KB")
	if err := parseFlags(fs, args, s); err != nil {
		return err
	}
	if *full || slices.Contains(fs.Args(), "--full") { // `usage send --full`: a word before the flag stops flag parsing
		fmt.Fprint(s.Out, assets.Usage())
		return nil
	}
	if fs.NArg() > 0 {
		text, ok := assets.UsageTopic(fs.Arg(0))
		if !ok {
			return outbox.Usagef("usage: no topic %q; one of %s (or --full)", view.Name(fs.Arg(0), 40), strings.Join(assets.UsageTopics(), " "))
		}
		fmt.Fprint(s.Out, text)
		return nil
	}
	fmt.Fprint(s.Out, assets.UsageCard())
	return nil
}

// setup brings this machine's aivoicebus configuration in line with this binary.
func setup(args []string, s Streams) error {
	fs := newFlagSet("setup")
	url := fs.String("url", "", "node URLs (comma-separated) to write to the env file")
	tools := fs.String("tools", "", "tools to configure: claude,codex,gemini,grok (default: all that are installed); grokbot (only when named) sets up the webhook forwarder's start-up line, see `forward`")
	dry := fs.Bool("dry-run", false, "show what would change; write nothing")
	yes := fs.Bool("yes", false, "do not ask before the first setup changes files outside ~/.config/aivoicebus (the tools' settings and instruction files, ~/.zshrc)")
	asJSON := fs.Bool("json", false, "print the steps as JSON")
	if err := parseFlags(fs, args, s); err != nil {
		return err
	}
	var list []string
	for _, t := range strings.Split(*tools, ",") {
		if t = strings.TrimSpace(t); t != "" {
			list = append(list, t)
		}
	}
	if *url != "" { // the same rule join applies: a token must not be pointed at plain http on the open internet
		if err := checkNodeURLs(splitList(*url)); err != nil {
			return err
		}
	}
	if !*dry && !*yes {
		if err := confirmFirstSetup(s, *url, list, *asJSON); err != nil {
			return err
		}
	}
	// The hooks run ~/.local/bin/aivoicebus, so put this binary there when nothing usable is (as
	// join and doctor --fix do); an installed one is left alone: updating it is `update`'s job.
	exe, exeErr := executable()
	steps, err := agentcfg.Setup(agentcfg.Options{URL: *url, Tools: list, DryRun: *dry, InstallExe: exe, InstallExeErr: exeErr, ClaudeMCP: claudeMCP})
	if *asJSON {
		if err != nil {
			return err // a failure is the error object on stderr and nothing on stdout
		}
		return writeSteps(s.Out, steps)
	}
	printSteps(s.Out, steps, *dry)
	return err
}

// confirmFirstSetup asks before the first setup on a machine edits files that are not
// aivoicebus's own (Claude Code's settings, the tools' instruction files, ~/.zshrc). Once state.json
// exists the machine has been set up with consent, and refreshing it (update, doctor --fix) does not ask again.
func confirmFirstSetup(s Streams, url string, tools []string, asJSON bool) error {
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	if _, err := os.Stat(agentcfg.Paths{Home: home}.State()); err == nil {
		return nil
	}
	exe, exeErr := executable()
	plan, _ := agentcfg.Setup(agentcfg.Options{URL: url, Tools: tools, DryRun: true, InstallExe: exe, InstallExeErr: exeErr})
	if !anyChanged(plan) {
		return nil
	}
	if !asJSON {
		fmt.Fprintln(s.Out, "setup would change:")
		printSteps(s.Out, plan, true)
	}
	ok, err := askYesNo(s, "Go ahead? [y/N] ")
	switch {
	case errors.Is(err, errNoTerminal):
		return errors.New("setup edits files in your home directory (see `setup --dry-run`) and there is no terminal to confirm on: run it in a terminal, or pass --yes")
	case err != nil:
		return err
	case !ok:
		return errors.New("cancelled: nothing was changed. Run it again to go ahead")
	}
	return nil
}

// stepView and checkView are the --json shapes of setup's steps and doctor's checks.
type stepView struct {
	Name   string `json:"name"`
	Status string `json:"status"`
	Detail string `json:"detail"`
}
type checkView struct {
	Name   string `json:"name"`
	Level  string `json:"level"`
	Detail string `json:"detail"`
}

// writeSteps prints steps as the JSON array setup --json documents.
func writeSteps(w io.Writer, steps []agentcfg.Step) error {
	views := make([]stepView, len(steps))
	for i, st := range steps {
		views[i] = stepView{st.Name, st.Status, st.Detail}
	}
	return writeJSON(w, views)
}

func printSteps(w io.Writer, steps []agentcfg.Step, dry bool) {
	for _, st := range steps {
		status := st.Status
		if dry && status == agentcfg.Changed {
			status = "would change"
		}
		fmt.Fprintf(w, "%-12s %-22s %s\n", status, st.Name, st.Detail)
	}
}

// doctor reports how this machine compares with what this binary sets up.
func doctor(args []string, s Streams) error {
	fs := newFlagSet("doctor")
	fix := fs.Bool("fix", false, "run setup first, to repair what is out of date (also installs this binary if none is installed)")
	dry := fs.Bool("dry-run", false, "with --fix: show what would be repaired; write nothing")
	offline := fs.Bool("offline", false, "skip the mesh reachability check")
	asJSON := fs.Bool("json", false, "print the checks as JSON (level ok, WARN or FAIL); exit 1 on any FAIL")
	if err := parseFlags(fs, args, s); err != nil {
		return err
	}
	if *dry && !*fix {
		return errors.New("--dry-run goes with --fix: run `aivoicebus doctor --fix --dry-run`")
	}
	if *fix {
		exe, exeErr := executable()
		steps, err := agentcfg.Setup(agentcfg.Options{DryRun: *dry, InstallExe: exe, InstallExeErr: exeErr, ClaudeMCP: claudeMCP})
		if *dry { // the checks below describe the machine as it is, which is not what the plan is about
			if *asJSON {
				if err != nil {
					return err
				}
				return writeSteps(s.Out, steps)
			}
			printSteps(s.Out, steps, true)
			return err
		}
		if !*asJSON {
			printSteps(s.Out, steps, false)
			fmt.Fprintln(s.Out)
		}
		if err != nil {
			return err
		}
	}
	opts := agentcfg.DoctorOptions{Identity: identity.Printable(identity.Me() + "  (" + identity.Explain().Why() + ")")}
	latest := ""
	if !*offline {
		opts.Mesh = func() error {
			var err error
			latest, err = meshProbe()
			return err
		}
	}
	checks := append(agentcfg.Doctor(opts), approvalCheck(isTerminal(s.In)))
	if c, ok := signingKeyCheck(); ok {
		checks = append(checks, c)
	}
	if latest != "" {
		checks = append(checks, releaseCheck(latest))
	}
	if !*offline {
		if c, ok := featureCheck(); ok {
			checks = append(checks, c)
		}
		if c, ok := tokenKindCheck(); ok {
			checks = append(checks, c)
		}
	}
	var views []checkView
	for _, c := range checks {
		level := map[string]string{agentcfg.LevelOK: "ok", agentcfg.LevelWarn: "WARN", agentcfg.LevelFail: "FAIL"}[c.Level]
		if *asJSON {
			views = append(views, checkView{c.Name, level, c.Detail})
			continue
		}
		fmt.Fprintf(s.Out, "%-5s %-22s %s\n", level, c.Name, c.Detail)
	}
	if *asJSON {
		if err := writeJSON(s.Out, append([]checkView{}, views...)); err != nil {
			return err
		}
	}
	if agentcfg.HasFailures(checks) {
		return exitError{1}
	}
	return nil
}

// meshProbe asks the nodes whether they accept this machine's token and returns the newest
// release they announced. A node that refuses the token is told apart from nodes that do not
// answer (the error wraps agentcfg.ErrTokenRejected): the first leaves the machine deaf until
// someone acts, the second may just be a network that is away.
func meshProbe() (string, error) {
	c, err := client.FromEnv()
	if err != nil {
		return "", err
	}
	return meshProbeWith(c)
}

// meshProbeWith is meshProbe for a client built by the caller (join proves a token it has not saved yet).
func meshProbeWith(c *client.Client) (string, error) {
	c.Timeout = 3 * time.Second
	_, err := c.TokenInfo()
	if client.IsNotFound(err) { // a node from before /v1/token: the roster says as much
		_, err = c.Who()
	}
	switch {
	case client.IsRejected(err):
		return "", fmt.Errorf("%w: %v", agentcfg.ErrTokenRejected, err)
	case err != nil:
		return "", err
	}
	return c.Latest, nil
}

// releaseCheck compares the release the mesh announced with the running one.
func releaseCheck(latest string) agentcfg.Check {
	if release.Newer(latest, version.Release) {
		return agentcfg.Check{Name: "release", Level: agentcfg.LevelWarn,
			Detail: fmt.Sprintf("release %s is available (this is %s); `aivoicebus update` installs it", latest, version.Release)}
	}
	return agentcfg.Check{Name: "release", Level: agentcfg.LevelOK, Detail: "up to date (the mesh announces " + latest + ")"}
}

// featureCheck says what each configured node advertises (msg.Health.Features), so one node that says
// nothing first in the list does not hide one that does. A node that says nothing or does not
// answer is left out: that is not a fault of this machine; with no feature advertised anywhere there
// is no line at all.
func featureCheck() (agentcfg.Check, bool) {
	c, err := client.FromEnv()
	if err != nil {
		return agentcfg.Check{}, false
	}
	c.Timeout = 3 * time.Second
	var parts []string
	for _, u := range c.URLs { // each configured node by itself: the first one may be the old one
		one := &client.Client{URLs: []string{u}, Token: c.Token, Timeout: c.Timeout}
		h, err := one.Health()
		if err != nil || len(h.Features) == 0 {
			continue
		}
		parts = append(parts, view.OneLine(h.Node, 30)+": "+featureList(&h))
	}
	if len(parts) == 0 {
		return agentcfg.Check{}, false
	}
	return agentcfg.Check{Name: "node features", Level: agentcfg.LevelOK, Detail: strings.Join(parts, "; ")}, true
}

// splitList splits a comma-separated list, dropping empty items.
func splitList(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// approvalCheck says whether a person can approve what this machine asks (a token install, a
// write-mode worker's task): with the approver key from any terminal, on the phone through the
// notify URL, or by answering y/N at the terminal doctor runs in. With none of them a request from
// an agent's session waits for nobody: the M1 Pro stalled three times that way on 2026-10-18.
func approvalCheck(atTerminal bool) agentcfg.Check {
	const name = "approval"
	var ways []string
	_, keyErr := config.ApproverPublic()
	if keyErr == nil {
		ways = append(ways, "the approver key ("+config.ApproverPath()+")")
	}
	if notifyURL() != "" {
		ways = append(ways, "the phone (notify URL)")
	}
	if len(ways) > 0 {
		return agentcfg.Check{Name: name, Level: agentcfg.LevelOK, Detail: "a person approves with " + strings.Join(ways, " or ")}
	}
	fix := "aivoicebus approver init (approve from any terminal here), or aivoicebus watch notify set URL (approve on the phone)"
	if _, err := os.Stat(config.ApproverPath()); err == nil { // there, but not one this release reads
		fix = "the approver key is unreadable (" + keyErr.Error() + "); move it aside and run " + fix
	}
	if atTerminal {
		return agentcfg.Check{Name: name, Level: agentcfg.LevelOK, Detail: "only by y/N at a terminal: a request from an agent's session waits for nobody. For those: " + fix}
	}
	return agentcfg.Check{Name: name, Level: agentcfg.LevelWarn, Detail: "nothing on this machine can be approved by a person (no approver key, no notify URL, no terminal): a token install or a write-mode task waits for nobody. Fix: " + fix}
}

// signingKeyCheck warns about a release signing key kept in plain text at the default path: any
// process running as the user, a prompt-injected agent included, can read it and sign a release.
// A machine with no key there, or a sealed one, gets no line.
func signingKeyCheck() (agentcfg.Check, bool) {
	path := defaultKeyPath()
	fi, err := os.Stat(path)
	if err != nil || !fi.Mode().IsRegular() {
		return agentcfg.Check{}, false
	}
	if sealed, err := release.KeyFileSealed(path); err != nil || sealed {
		return agentcfg.Check{}, false
	}
	return agentcfg.Check{Name: "signing key", Level: agentcfg.LevelWarn,
		Detail: path + " holds the release signing key in plain text: any process running as you can read it and sign a release. Fix: " + sealKeyCommand(path)}, true
}

// tokenKindCheck says whether this machine still uses the mesh's shared token, with which anyone
// holding it can send as this machine; a machine token binds its messages to its name.
func tokenKindCheck() (agentcfg.Check, bool) {
	c, err := client.FromEnv()
	if err != nil {
		return agentcfg.Check{}, false
	}
	kind, host, err := c.TokenKind()
	switch {
	case err != nil || kind == "":
		return agentcfg.Check{}, false // a node too old to say, or none answering: the mesh line says so
	case kind == "machine":
		return agentcfg.Check{Name: "token kind", Level: agentcfg.LevelOK, Detail: "a machine token, bound to " + host}, true
	case kind == "observer":
		return agentcfg.Check{Name: "token kind", Level: agentcfg.LevelWarn, Detail: "the observer token: read-only, this machine cannot send"}, true
	case kind == msg.TokenReplication:
		return agentcfg.Check{Name: "token kind", Level: agentcfg.LevelWarn, Detail: "the nodes' replication token: it is for the nodes only, this machine can neither send nor read mail with it. The operator gives this machine its own: deploy/machine-token.sh add " + msg.HostOf(identity.Me()) + " --apply (from the root of an aivoicebus checkout)"}, true
	}
	if n := deployTokens(); n > 0 {
		// The machine you deploy from keeps the shared token for as long as the mesh has one (the deploy
		// scripts push it to the nodes; deploy/node-token.sh retire-shared ends that and gives this machine
		// its own); it is the one machine where that is right, and it is the one holding machine-tokens/.
		return agentcfg.Check{Name: "token kind", Level: agentcfg.LevelOK, Detail: fmt.Sprintf("the mesh's shared token: right here, this machine deploys (it holds machine tokens for %d machine(s) in %s)", n, machineTokensDir())}, true
	}
	return agentcfg.Check{Name: "token kind", Level: agentcfg.LevelWarn, Detail: "the mesh's shared token: whoever holds it can send as this machine. Unless this is the machine you deploy from (which keeps it), the operator gives it its own: deploy/machine-token.sh add " + msg.HostOf(identity.Me()) + " --apply (from the root of an aivoicebus checkout), then aivoicebus token hand " + msg.HostOf(identity.Me())}, true
}

// deployTokens counts the machine tokens kept here, the mark of the machine you deploy from.
func deployTokens() int {
	entries, err := os.ReadDir(machineTokensDir())
	if err != nil {
		return 0
	}
	n := 0
	for _, e := range entries {
		if e.Type().IsRegular() && !strings.HasPrefix(e.Name(), ".") {
			n++
		}
	}
	return n
}
