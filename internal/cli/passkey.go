package cli

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os/signal"
	"slices"
	"strings"
	"syscall"

	"github.com/baditaflorin/aivoicebus/internal/config"
	"github.com/baditaflorin/aivoicebus/internal/hook"
	"github.com/baditaflorin/aivoicebus/internal/identity"
	"github.com/baditaflorin/aivoicebus/internal/outbox"
	"github.com/baditaflorin/aivoicebus/internal/person"
	"github.com/baditaflorin/aivoicebus/internal/view"
)

// questionHookCmd offers an agent's question to the person's web page, as the agent's hook (hook.RunQuestion).
func questionHookCmd(args []string, s Streams) error {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()
	if slices.Equal(args, []string{"--listen"}) {
		hook.Listen(ctx)
		return nil
	}
	if s.In != nil {
		hook.RunQuestion(ctx, args, s.In, s.Out)
	}
	return nil
}

// personQuestions lists the questions kept here for the web page, or hands them back to the agents' own apps. It needs
// neither the page nor the mesh, and anyone may run it: all it can do is have the app ask.
func personQuestions(args []string, s Streams) error {
	if len(args) == 0 {
		ks, err := hook.KeptQuestions()
		if err != nil {
			return err
		}
		if len(ks) == 0 {
			fmt.Fprintln(s.Out, "no question is kept for the page here")
		}
		for _, id := range slices.SortedFunc(maps.Keys(ks), func(a, b string) int { return ks[a].At.Compare(ks[b].At) }) {
			k := ks[id]
			fmt.Fprintf(s.Out, "%s  %s  %s  %s\n", id[:8], k.At.Local().Format("15:04"), view.OneLine(k.Title, 40), view.OneLine(k.Ask, 100))
		}
		return nil
	}
	if args[0] != "take" || len(args) > 2 {
		return outbox.Usagef("usage: person questions | person questions take [ID]")
	}
	id := strings.Join(args[1:], "")
	n, err := hook.TakeBack(id)
	switch {
	case err != nil:
		return err
	case n == 0 && id != "":
		return outbox.NotFoundf("no question %s is kept here: `aivoicebus person questions` lists them", id)
	}
	fmt.Fprintf(s.Out, "%d handed back: the app asks within a few seconds\n", n)
	return nil
}

// agentCaller is identity.AgentCaller; a variable because the tests themselves may run in an agent's session.
var agentCaller = identity.AgentCaller

// personPasskey is `aivoicebus person passkey ...`: the passkeys whose answers this machine believes.
func personPasskey(args []string, s Streams) error {
	const usage = "usage: person passkey trust NAME PUBLIC-KEY PAGE | list | untrust NAME | allow-destructive NAME | disallow-destructive NAME | enrol-on HOST..."
	if len(args) == 2 && args[0] == "disallow-destructive" {
		return disallowDestroyer(person.TouchPasskey, args[1], s)
	}
	if len(args) == 2 && args[0] == "allow-destructive" {
		if err := ownCommand(); err != nil {
			return err
		}
		return allowPasskey(args[1], s)
	}
	if len(args) > 0 && args[0] == "enrol-on" {
		return personEnrolOn(args[1:], s)
	}
	if len(args) == 1 && args[0] == "list" {
		ks, err := person.Passkeys()
		if err != nil {
			return err
		}
		if len(ks) == 0 {
			fmt.Fprintln(s.Out, "no passkey is enrolled here: this machine takes no answers and no messages of yours from a web page")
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
	fmt.Fprintf(s.Out, "enrol passkey %s\nfrom page     %s\nfingerprint   %s\nFrom now on one touch of it on that page lets the page answer the questions of your sessions here for up to 20 minutes,\nand one touch there signs one message that your sessions here read as yours.\nIts dialog does not show those answers or that message, so this trusts the page to send what you chose.\n", k.Name, k.Origin, fp)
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
	hook.TellUnknown(person.Unknown{}) // the page may be saying that this machine does not know the passkey
	fmt.Fprintf(s.Out, "enrolled passkey %s (%s)\n", k.Name, fp)
	return nil
}
