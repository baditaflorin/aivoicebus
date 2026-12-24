package cli

import (
	"strings"
	"testing"
)

// A session that passed a task on and did it later reports it with `reply --end`: nobody is offered it
// again, nobody can claim or decline it, and its sender's status and digest say who closed it.
func TestAnEndClosesATaskForClaimsAndStatusToo(t *testing.T) {
	mesh(t)
	present(t, sa)
	present(t, sb)
	id := sendTask(t, boss, "lap", "update the mail tool")

	t.Setenv("AIVOICEBUS_ME", sa)
	run(t, "", "queue")
	if code, out, e := run(t, "", "decline", id, "busy"); code != 0 {
		t.Fatalf("decline: %d %q %q", code, out, e)
	}
	if code, out, e := run(t, "", "reply", "--re", id, "--end", "done, my user said yes"); code != 0 {
		t.Fatalf("reply --end: %d %q %q", code, out, e)
	}

	t.Setenv("AIVOICEBUS_ME", sb)
	if _, q, _ := run(t, "", "queue"); strings.Contains(q, id) {
		t.Errorf("the next session is still offered the task:\n%s", q)
	}
	for _, verb := range []string{"claim", "decline"} {
		if code, out, e := run(t, "", verb, id); code == 0 || !strings.Contains(e, "was closed by "+sa) {
			t.Errorf("%s of a closed task: %d %q %q", verb, code, out, e)
		}
	}
	t.Setenv("AIVOICEBUS_ME", boss)
	if _, st, _ := run(t, "", "status", id); !strings.Contains(st, "closed by "+sa) || strings.Contains(st, "not taken yet") {
		t.Errorf("status does not say it is closed:\n%s", st)
	}
	if _, d, _ := run(t, "", "thread", "--digest", id); !strings.Contains(d, "closed by "+sa) || strings.Contains(d, "nobody has taken it") {
		t.Errorf("the digest does not say it is closed:\n%s", d)
	}
}
