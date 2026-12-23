package cli

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/baditaflorin/aivoicebus/internal/agentcfg"
	"github.com/baditaflorin/aivoicebus/internal/config"
	"github.com/baditaflorin/aivoicebus/internal/hook"
	"github.com/baditaflorin/aivoicebus/internal/msg"
	"github.com/baditaflorin/aivoicebus/internal/outbox"
)

const deliverUsage = "usage: aivoicebus deliver [off | shadow | on [--share PERCENT]] [--tools claude,codex]\n       aivoicebus deliver report [--since 7d] [--json]"

// deliverCmd shows or sets whether messages reach a session while it works (internal/hook, moment.go and
// deliver.go): the one setting, and the hooks it needs. off removes both.
func deliverCmd(args []string, s Streams) error {
	fs := newFlagSet("deliver")
	share := fs.Int("share", 100, "with on: the percentage of sessions it holds for; the others stay in shadow")
	toolList := fs.String("tools", "", "comma-separated tools whose hooks to change: "+strings.Join(agentcfg.DeliverHookTools, ",")+" (default: all that are installed)")
	mode := ""
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		mode, args = strings.ToLower(args[0]), args[1:]
	}
	since := fs.String("since", "7d", "with report: how far back")
	asJSON := fs.Bool("json", false, "with report: print it as JSON")
	if err := parseFlags(fs, args, s); err != nil {
		return err
	}
	if mode == "report" && fs.NArg() == 0 {
		return deliverReport(*since, *asJSON, s)
	}
	if fs.NArg() > 0 {
		return outbox.Usagef("%s", deliverUsage)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	if mode == "" {
		printDeliver(s, home)
		return nil
	}
	text := mode
	if mode == config.DeliverOn {
		text = fmt.Sprintf("on %d", *share)
	}
	set, err := config.ParseDeliver(text)
	if err != nil {
		return outbox.Usagef("%v\n%s", err, deliverUsage)
	}
	var tools []string
	for _, t := range strings.FieldsFunc(*toolList, func(r rune) bool { return r == ',' || r == ' ' }) {
		if !contains(agentcfg.DeliverHookTools, t) {
			return outbox.Usagef("--tools: %q has no such hooks (%s)", t, strings.Join(agentcfg.DeliverHookTools, ", "))
		}
		tools = append(tools, t)
	}
	o := agentcfg.SoundHookOptions{Home: home, Tools: tools}
	change := agentcfg.InstallDeliverHooks
	if set.Mode == config.DeliverOff {
		change = agentcfg.RemoveDeliverHooks
		// The setting first: it silences the hooks of sessions that keep them until they restart.
		if err := config.SaveDeliver(set); err != nil {
			return err
		}
	}
	steps, err := change(o)
	printSteps(s.Out, steps, false)
	if err != nil {
		return err
	}
	if err := config.SaveDeliver(set); err != nil {
		return err
	}
	printDeliver(s, home)
	return nil
}

// deliverReport prints the canary's numbers beside their targets, with the installed hook timed as it runs now.
func deliverReport(since string, asJSON bool, s Streams) error {
	d, err := msg.ParseSpan(since)
	if err != nil {
		return outbox.Usagef("deliver report --since: %v", err)
	}
	r := hook.ReadCanary(time.Now().Add(-d))
	if r.AnySession != "" && config.LoadDeliver().Mode != config.DeliverOff && hook.WatcherRuns(3*time.Second) {
		timeDeliverHook(&r)
	}
	if asJSON {
		return writeJSON(s.Out, r)
	}
	r.Print(s.Out)
	return nil
}

// timeDeliverHook runs the hook after a tool call as Claude Code does, for a session with nothing waiting, in
// turns with a shell that does nothing.
func timeDeliverHook(r *hook.Canary) {
	var hooks, shells []float64
	run := func(command string) float64 {
		cmd := exec.Command("/bin/sh", "-c", command)
		cmd.Dir, cmd.Env = "/", append(os.Environ(), "CLAUDE_CODE_SESSION_ID="+r.AnySession, "AIVOICEBUS_OFF=")
		start := time.Now()
		_ = cmd.Run()
		return float64(time.Since(start).Microseconds()) / 1000
	}
	for range 100 {
		hooks = append(hooks, run(agentcfg.DeliverHookCommand("claude", false)))
		shells = append(shells, run(":"))
	}
	r.HookP95, r.ShellP95 = hook.Percentile(hooks, 95), hook.Percentile(shells, 95)
	r.HookAdds = hook.Percentile(hooks, 50) - hook.Percentile(shells, 50)
}

func printDeliver(s Streams, home string) {
	d := config.LoadDeliver()
	what := map[string]string{
		config.DeliverOff:    "messages wait for the next session start or prompt",
		config.DeliverShadow: "what would be shown to working sessions, and when, is written down; nothing is shown",
		config.DeliverOn:     "urgent messages and answers after a tool call, questions at the end of a turn",
	}[d.Mode]
	if d.Mode == config.DeliverOn && d.Share < 100 {
		what += fmt.Sprintf("; for %d%% of sessions, the others are in shadow", d.Share)
	}
	fmt.Fprintf(s.Out, "deliver: %s (%s)\n", d.Mode, what)
	st := agentcfg.DeliverHooksStatus(home)
	for _, t := range agentcfg.DeliverHookTools {
		if d.Mode != config.DeliverOff || st[t] != "missing" {
			fmt.Fprintf(s.Out, "  %s hooks: %s\n", t, st[t])
		}
	}
}
