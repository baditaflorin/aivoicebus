package hook

import (
	"strings"
	"testing"

	"github.com/baditaflorin/aivoicebus/internal/msg"
)

// A record of what machines should have is no mail: the session start says in one line what this machine
// lacks, once a day, lists no message, settles nothing and tells its sender nothing.
func TestDesiredRecordsMakeOneLineAndNoMail(t *testing.T) {
	s, _ := personMesh(t, "0.15.0")
	installedRelease(t, "0.15.0")
	record := func(cond string) msg.Message {
		t.Helper()
		m, err := s.Send(msg.Message{From: "deploy/claude.s1", To: "all", Prio: msg.PrioFYI, TTL: 86400, Body: msg.DesiredTag + " " + cond})
		if err != nil {
			t.Fatal(err)
		}
		return m
	}
	missing, have, hook := record("release>=0.20.0"), record("release>=0.1.0\n[key: other]"), record("hook:claude-question")

	t.Setenv("AIVOICEBUS_ME", "air/codex.first")
	got := runHook(t, "")
	if strings.Count(strings.TrimSpace(got), "\n") != 0 {
		t.Fatalf("one line and nothing else:\n%s", got)
	}
	// both are about the release, so the later one counts and this machine has it: only the hook is missing
	for _, want := range []string{"lacks 1 thing(s)", "hook:claude-question", "install nothing"} {
		if !strings.Contains(got, want) {
			t.Errorf("no %q in: %s", want, got)
		}
	}
	for _, m := range []msg.Message{missing, have, hook} {
		if strings.Contains(got, m.ID) || acked(s, m.ID) || len(s.Settled(m.ID)) != 0 || len(s.Thread(m.ID)) != 1 {
			t.Errorf("%s was listed, read, settled or answered", m.ID)
		}
	}
	t.Setenv("AIVOICEBUS_ME", "air/claude.second")
	if got := runHook(t, ""); strings.TrimSpace(got) != "" {
		t.Errorf("said again the same day:\n%s", got)
	}
	record("release>=0.99.0")
	t.Setenv("AIVOICEBUS_ME", "air/claude.third")
	if got := runHook(t, ""); !strings.Contains(got, "lacks 2 thing(s)") || !strings.Contains(got, "release>=0.99.0") {
		t.Errorf("something new is missing:\n%s", got)
	}
}

// A task whose tool or hook condition is true here is closed before any session is shown it, and its
// sender reads that it was already done.
func TestAnAlreadyDoneInstallTaskIsClosed(t *testing.T) {
	s, _ := personMesh(t, "0.15.0")
	installedRelease(t, "0.15.0")
	m, err := s.Send(msg.Message{From: "deploy/claude.s1", To: "air", Kind: msg.KindTask, Body: "Install or update aivoicebus to 0.15.0 or newer.\n[done-when: tool:aivoicebus>=0.15.0]"})
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("AIVOICEBUS_ME", "air/codex.first")
	if got := runHook(t, ""); strings.TrimSpace(got) != "" {
		t.Errorf("offered:\n%s", got)
	}
	waitFor(t, func() bool { return len(s.Settled(m.ID)) == 1 })
	waitFor(t, func() bool {
		for _, x := range s.Thread(m.ID) {
			if x.Kind == msg.KindProgress && strings.HasPrefix(x.Body, msg.DoneMetTag) && strings.Contains(x.Body, "already done") {
				return true
			}
		}
		return false
	})
}
