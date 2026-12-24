package client_test

import (
	"testing"

	"github.com/baditaflorin/aivoicebus/internal/client"
	"github.com/baditaflorin/aivoicebus/internal/msg"
)

// declaredHas is what the node's roster says session me declared as its has label.
func declaredHas(t *testing.T, c *client.Client, me string) string {
	t.Helper()
	roster, err := c.Roster()
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range roster {
		if e.Me == me {
			return e.Labels["has"]
		}
	}
	t.Fatalf("%s is not on the roster: %+v", me, roster)
	return ""
}

// A worker lives for days and a tool's version changes under it. What it declares has to follow, because the fleet
// view shows the facts of whichever session on a machine declared last, and a worker declares on every poll.
func TestAClientWithLabelsFnSaysTheCurrentFactsWithEveryRead(t *testing.T) {
	_, urls := nodes(t, 1)
	const me = "lap/codex.worker"
	has := "fleet-guard-0.3.10"
	c := &client.Client{URLs: urls, Token: "t", Labels: msg.Labels{"has": "stale-from-start"}, LabelsFn: func() msg.Labels { return msg.Labels{"has": has} }}

	if _, err := c.Inbox(me, false); err != nil {
		t.Fatal(err)
	}
	if got := declaredHas(t, c, me); got != has {
		t.Fatalf("the first read declared %q, want %q (not the Labels set at the start)", got, has)
	}
	has = "fleet-guard-0.3.19"
	if _, err := c.Inbox(me, false); err != nil {
		t.Fatal(err)
	}
	if got := declaredHas(t, c, me); got != has {
		t.Errorf("after the install the next read still declared %q, want %q", got, has)
	}
}

func TestTheInboxWaitDeclaresTheCurrentFactsToo(t *testing.T) {
	_, urls := nodes(t, 1)
	const me = "lap/codex.worker"
	has := "fleet-guard-0.3.10"
	c := &client.Client{URLs: urls, Token: "t", LabelsFn: func() msg.Labels { return msg.Labels{"has": has} }}
	if _, _, err := c.InboxWait(t.Context(), me, 0, false, 0); err != nil {
		t.Fatal(err)
	}
	has = "fleet-guard-0.3.19"
	if _, _, err := c.InboxWait(t.Context(), me, 0, false, 0); err != nil {
		t.Fatal(err)
	}
	if got := declaredHas(t, c, me); got != has {
		t.Errorf("a long wait that began after the install declared %q, want %q", got, has)
	}
}

func TestTheTestLaneCopyOfAClientKeepsDeclaringFromTheSameFunction(t *testing.T) {
	_, urls := nodes(t, 1)
	const me = "lap/codex.worker"
	has := "fleet-guard-0.3.10"
	c := &client.Client{URLs: urls, Token: "t", LabelsFn: func() msg.Labels { return msg.Labels{"has": has} }}
	lane := c.WithLane()
	has = "fleet-guard-0.3.19"
	if _, err := lane.Inbox(me, false); err != nil {
		t.Fatal(err)
	}
	if got := declaredHas(t, c, me); got != has {
		t.Errorf("the lane copy declared %q, want %q", got, has)
	}
}
