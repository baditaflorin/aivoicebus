package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/baditaflorin/aivoicebus/internal/config"
	"github.com/baditaflorin/aivoicebus/internal/identity"
	"github.com/baditaflorin/aivoicebus/internal/outbox"
	"github.com/baditaflorin/aivoicebus/internal/person"
)

// `person passkey enrol-on HOST...` enrols a passkey of this machine on other Macs without walking to them. It adds no
// way to enrol: on each host it runs that host's own `person passkey trust`, over ssh with the person's terminal, so the
// host shows the fingerprint and asks for it to be typed. An agent is refused here, before anything is sent: the host
// can only tell an agent that runs on it, not what is at the other end of an ssh connection.

const enrolUsage = "usage: person passkey enrol-on HOST... [--passkey NAME]   (HOST as you ssh to it)"

// remotePath finds aivoicebus where installers put it: a command run over ssh gets a short PATH.
const remotePath = `PATH="$HOME/.local/bin:$HOME/go/bin:/opt/homebrew/bin:/usr/local/bin:$PATH" `

// sshDeadline bounds a call to a host that has no terminal of the person's, and sshGrace is how long ssh then has
// to end by itself. A variable for tests.
var sshDeadline = 5 * time.Minute

const sshGrace = 5 * time.Second

// overSSH runs command on host. With tty the person's terminal is the remote one; without it, the output is returned.
// A variable for tests.
//
// Only ssh puts a terminal back as it found it, so it is never killed outright. With tty it holds the terminal in raw
// mode and gets no deadline: the person is there to end it, and a connection that died ends by ServerAlive. Without,
// it may still be asking for a password with echo off, so at the deadline it is asked to end (SIGTERM) first.
var overSSH = func(host, command string, tty bool, s Streams) (string, error) {
	args := []string{"-o", "ConnectTimeout=15", "-o", "ServerAliveInterval=15", "--", host, remotePath + command}
	if tty {
		cmd := exec.Command("ssh", append([]string{"-t"}, args...)...)
		cmd.Stdin, cmd.Stdout, cmd.Stderr = s.In, s.Out, s.Err
		return "", cmd.Run()
	}
	ctx, cancel := context.WithTimeout(context.Background(), sshDeadline)
	defer cancel()
	cmd := exec.CommandContext(ctx, "ssh", args...)
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
	cmd.WaitDelay = sshGrace
	cmd.Stderr = s.Err
	out, err := cmd.Output()
	return string(out), err
}

// answerable reports whether a person could answer a prompt read from r. A variable for tests.
var answerable = func(r io.Reader) bool { _, ok := terminalFile(r); return ok }

func shellQuoted(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

func trustCommand(k person.Passkey) string {
	return "aivoicebus person passkey trust " + shellQuoted(k.Name) + " " + shellQuoted(k.Public) + " " + shellQuoted(k.Origin)
}

// whichPasskeys are the passkeys to send: the one named, the only one, or what the person picks.
func whichPasskeys(name string, s Streams) ([]person.Passkey, error) {
	ks, err := person.Passkeys()
	switch {
	case err != nil:
		return nil, err
	case len(ks) == 0:
		return nil, errors.New("no passkey is enrolled on this machine yet: enrol it here first, with `aivoicebus person passkey trust` as the Hub page shows it under \"Add a computer\"")
	}
	if name != "" {
		for _, k := range ks {
			if k.Name == name {
				return []person.Passkey{k}, nil
			}
		}
		return nil, outbox.NotFoundf("no passkey is enrolled as %s: `aivoicebus person passkey list` shows them", name)
	}
	if len(ks) == 1 {
		return ks, nil
	}
	for i, k := range ks {
		fmt.Fprintf(s.Out, "  %d. %s  %s  %s\n", i+1, k.Name, formatFP(k.ID), k.Origin)
	}
	got, err := askLine(s, "Which one? A number, or all: ")
	if err != nil {
		return nil, err
	}
	if strings.EqualFold(got, "all") {
		return ks, nil
	}
	if n, err := strconv.Atoi(got); err == nil && n >= 1 && n <= len(ks) {
		return ks[n-1 : n], nil
	}
	return nil, errors.New("nothing was changed: try again and answer with a number from the list, or all")
}

func personEnrolOn(args []string, s Streams) error {
	var hosts []string
	name := ""
	for i := 0; i < len(args); i++ {
		switch a := args[i]; {
		case a == "--passkey" && i+1 < len(args):
			i++
			name = args[i]
		case strings.HasPrefix(a, "--passkey="):
			name = strings.TrimPrefix(a, "--passkey=")
		case strings.HasPrefix(a, "-") || strings.ContainsAny(a, " \t\n"): // never an option to ssh
			return outbox.Usagef("%s", enrolUsage)
		default:
			hosts = append(hosts, a)
		}
	}
	if len(hosts) == 0 {
		return outbox.Usagef("%s", enrolUsage)
	}
	if yes, why := agentCaller(); yes {
		return fmt.Errorf("this is the person's own command and it was run by an agent (%s): ask the user to run it in their own terminal", why)
	}
	if !answerable(s.In) {
		return errors.New("enrolling a passkey needs you at a terminal, to type its fingerprint: ask the user to run it")
	}
	ks, err := whichPasskeys(name, s)
	if err != nil {
		return err
	}
	var failed []string
	for _, host := range hosts {
		have, err := overSSH(host, "aivoicebus person passkey list", false, s)
		if err != nil {
			fmt.Fprintf(s.Out, "\n%s: cannot reach it, or aivoicebus is not installed there (%v)\n", host, err)
			failed = append(failed, host)
			continue
		}
		for _, k := range ks {
			fp := formatFP(k.ID)
			if strings.Contains(have, fp) {
				fmt.Fprintf(s.Out, "\n%s: %s is enrolled already\n", host, k.Name)
				continue
			}
			fmt.Fprintf(s.Out, "\n%s: enrolling %s, fingerprint %s (compare it with the Hub page's)\n", host, k.Name, fp)
			if _, err := overSSH(host, trustCommand(k), true, s); err != nil {
				fmt.Fprintf(s.Out, "%s: not enrolled. If it wants your finger (a Mac with its own fingerprint key), paste this in a terminal on it:\n\n  %s\n", host, trustCommand(k))
				failed = append(failed, host)
				continue
			}
			config.Audit(identity.Me(), "person passkey enrol-on", host+" "+k.Name+" "+fp)
		}
	}
	if len(failed) > 0 {
		return fmt.Errorf("not done on %s: see above, then try again for those", strings.Join(failed, ", "))
	}
	fmt.Fprintln(s.Out, "\ndone: those computers take your answers from the page")
	return nil
}
