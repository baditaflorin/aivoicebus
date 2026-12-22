package cli

import (
	"context"
	"errors"
	"fmt"
	"os/signal"
	"strings"
	"syscall"

	"github.com/baditaflorin/aivoicebus/internal/config"
	"github.com/baditaflorin/aivoicebus/internal/hook"
	"github.com/baditaflorin/aivoicebus/internal/identity"
	"github.com/baditaflorin/aivoicebus/internal/outbox"
	"github.com/baditaflorin/aivoicebus/internal/person"
)

// answerHookCmd waits, as an agent's hook, for the person's signed answer (hook.RunAnswer). The answer goes to
// stderr with exit code 2: that is what wakes Claude Code.
func answerHookCmd(args []string, s Streams) error {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()
	if s.In == nil {
		return nil
	}
	if code := hook.RunAnswer(ctx, args, s.In, s.Err); code != 0 {
		return exitError{code}
	}
	return nil
}

// agentCaller is identity.AgentCaller; a variable because the tests themselves may run in an agent's session.
var agentCaller = identity.AgentCaller

// personPasskey is `aivoicebus person passkey ...`: the passkeys whose answers this machine believes.
func personPasskey(args []string, s Streams) error {
	const usage = "usage: person passkey trust NAME PUBLIC-KEY PAGE | person passkey list | person passkey untrust NAME"
	if len(args) == 1 && args[0] == "list" {
		ks, err := person.Passkeys()
		if err != nil {
			return err
		}
		if len(ks) == 0 {
			fmt.Fprintln(s.Out, "no passkey is enrolled here: this machine takes no answers from a web page")
		}
		for _, k := range ks {
			fmt.Fprintf(s.Out, "%-24s %s  %s  enrolled %s\n", k.Name, formatFP(k.ID), k.Origin, k.Added)
		}
		return nil
	}
	trust, untrust := len(args) == 4 && args[0] == "trust", len(args) == 2 && args[0] == "untrust"
	if !trust && !untrust {
		return outbox.Usagef("%s", usage)
	}
	if yes, why := agentCaller(); yes {
		return fmt.Errorf("this is the person's own command and it was run by an agent (%s): ask the user to run it in their own terminal", why)
	}
	if untrust {
		if ok, err := askYesNo(s, "Stop believing answers signed with "+args[1]+"? [y/N] "); err != nil || !ok {
			if errors.Is(err, errNoTerminal) {
				return errors.New("removing a passkey needs you at a terminal: ask the user to run it")
			}
			return errors.New("nothing was changed: try again and answer y to confirm")
		}
		if err := fingerAuthorises(s, "forget passkey "+args[1]); err != nil {
			return err
		}
		switch ok, err := person.UntrustPasskey(args[1]); {
		case err != nil:
			return err
		case !ok:
			return outbox.NotFoundf("no passkey is enrolled as %s: `aivoicebus person passkey list` shows them", args[1])
		}
		config.Audit(identity.Me(), "person passkey untrust", args[1])
		fmt.Fprintf(s.Out, "forgot %s\n", args[1])
		return nil
	}
	k, err := person.CheckPasskey(args[1], args[2], args[3])
	if err != nil {
		return err
	}
	fp := formatFP(k.ID)
	fmt.Fprintf(s.Out, "enrol passkey %s\nfrom page     %s\nfingerprint   %s\nFrom now on an answer signed with it on that page reaches the session it is for as yours. Its dialog does not show the\ntext you sign, so this trusts the page to show you the truth.\n", k.Name, k.Origin, fp)
	got, err := askLine(s, "Type the fingerprint the page shows: ")
	switch {
	case errors.Is(err, errNoTerminal):
		return errors.New("enrolling a passkey needs you at a terminal, to type its fingerprint: ask the user to run it")
	case err != nil:
		return err
	case strings.ToLower(strings.TrimSpace(got)) != fp:
		return errors.New("that is not the fingerprint of this key: nothing was enrolled. Copy the command from the page again, compare, and retry")
	}
	if err := fingerAuthorises(s, "enrol passkey "+k.Name+" "+fp); err != nil {
		return err
	}
	if err := person.TrustPasskey(k); err != nil {
		return err
	}
	config.Audit(identity.Me(), "person passkey trust", k.Name+" "+fp+" "+k.Origin)
	fmt.Fprintf(s.Out, "enrolled passkey %s (%s)\n", k.Name, fp)
	return nil
}
