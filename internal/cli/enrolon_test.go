package cli

import (
	"bytes"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/baditaflorin/aivoicebus/internal/person"
	"github.com/baditaflorin/aivoicebus/internal/person/persontest"
)

func TestEnrolOnRunsTheHostsOwnTrustCommandAndNothingElse(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	k := persontest.New(t)
	k.EnrolPasskey(t, "hub-1111")
	ks, err := person.Passkeys()
	if err != nil || len(ks) != 1 {
		t.Fatal(ks, err)
	}
	ssh, caller, term := overSSH, agentCaller, answerable
	t.Cleanup(func() { overSSH, agentCaller, answerable = ssh, caller, term })
	agentCaller = func() (bool, string) { return false, "" }
	answerable = func(io.Reader) bool { return true }
	var ran []string
	overSSH = func(host, command string, tty bool, _ Streams) (string, error) {
		ran = append(ran, host+": "+command)
		switch {
		case host == "gone":
			return "", errors.New("exit status 255")
		case !tty && host == "has":
			return "hub-1111  " + formatFP(ks[0].ID) + "  https://answers.example", nil
		case tty && host == "finger":
			return "", errors.New("exit status 1")
		}
		return "", nil
	}
	var out bytes.Buffer
	err = personEnrolOn([]string{"air", "has", "gone", "finger"}, Streams{In: strings.NewReader(""), Out: &out, Err: &out})
	if err == nil || !strings.Contains(err.Error(), "gone, finger") {
		t.Fatal(err, out.String())
	}
	want := "air: aivoicebus person passkey trust 'hub-1111' '" + ks[0].Public + "' '" + persontest.Origin + "'"
	got := strings.Join(ran, "\n")
	if !strings.Contains(got, want) || strings.Contains(got, "has: aivoicebus person passkey trust") || strings.Contains(got, "gone: aivoicebus person passkey trust") {
		t.Fatal(got)
	}
	if !strings.Contains(out.String(), "has: hub-1111 is enrolled already") || !strings.Contains(out.String(), "paste this in a terminal on it") {
		t.Fatal(out.String())
	}
}

func TestEnrolOnIsThePersonsAndTakesNoSSHOptions(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	ssh, caller, term := overSSH, agentCaller, answerable
	t.Cleanup(func() { overSSH, agentCaller, answerable = ssh, caller, term })
	overSSH = func(string, string, bool, Streams) (string, error) { t.Fatal("ssh was run"); return "", nil }
	agentCaller = func() (bool, string) { return true, "claude" }
	answerable = func(io.Reader) bool { return true }
	s := Streams{In: strings.NewReader(""), Out: io.Discard, Err: io.Discard}
	if err := personEnrolOn([]string{"air"}, s); err == nil || !strings.Contains(err.Error(), "run by an agent") {
		t.Fatal(err)
	}
	agentCaller = func() (bool, string) { return false, "" }
	for _, args := range [][]string{{"-oProxyCommand=x"}, {"a b"}, {}} {
		if err := personEnrolOn(args, s); err == nil || !strings.Contains(err.Error(), "usage") {
			t.Fatal(args, err)
		}
	}
	answerable = func(io.Reader) bool { return false }
	if err := personEnrolOn([]string{"air"}, s); err == nil || !strings.Contains(err.Error(), "at a terminal") {
		t.Fatal(err)
	}
}
