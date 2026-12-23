package cli

import (
	"crypto/ed25519"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/baditaflorin/aivoicebus/internal/client"
	"github.com/baditaflorin/aivoicebus/internal/msg"
)

func proposals(t *testing.T, args ...string) []proposal {
	t.Helper()
	code, out, e := run(t, "", append([]string{"proposal", "list", "--json"}, args...)...)
	var ps []proposal
	if code != 0 || json.Unmarshal([]byte(out), &ps) != nil {
		t.Fatalf("proposal list: %d %q %q", code, out, e)
	}
	return ps
}

// file files a proposal as session me and returns its id.
func file(t *testing.T, me string, args ...string) (id, out string) {
	t.Helper()
	asAgent(t)
	t.Setenv("AIVOICEBUS_ME", me)
	code, out, e := run(t, "", append([]string{"proposal", "add"}, args...)...)
	if code != 0 {
		t.Fatalf("proposal add %v: %d %q %q", args, code, out, e)
	}
	f := strings.Fields(out)
	return f[1], out
}

// approver makes the approver key and types its passphrase from then on.
func approver(t *testing.T) (type_ func(string)) {
	t.Helper()
	typed := "correct horse battery"
	old := readPassphrase
	t.Cleanup(func() { readPassphrase = old })
	readPassphrase = func(string) (string, error) { return typed, nil }
	asPerson(t)
	if code, out, e := run(t, "", "approver", "init"); code != 0 {
		t.Fatalf("approver init: %d %q %q", code, out, e)
	}
	return func(s string) { typed = s }
}

// The same idea filed twice is one proposal that has both pieces of evidence, and the person has one
// thing to decide.
func TestAProposalFiledAgainGathersEvidenceInTheSameOne(t *testing.T) {
	mesh(t)
	id, out := file(t, sa, "Compact the who output", "--evidence", "who prints 20000 characters")
	if !strings.Contains(out, "filed") {
		t.Fatal(out)
	}
	again, out := file(t, sb, "compact", "the", "who output!", "--evidence", "it fills a session's context")
	if again != id || !strings.Contains(out, "added your evidence") {
		t.Fatalf("filed again: %s %q", again, out)
	}
	if _, out := file(t, sb, "Compact the who output", "--evidence", "who prints 20000 characters"); !strings.Contains(out, "nothing added") {
		t.Errorf("the same evidence again: %q", out)
	}
	ps := proposals(t)
	if len(ps) != 1 || ps[0].ID != id || ps[0].Status != proposalOpen || ps[0].For != "lap" || ps[0].From != sa || len(ps[0].Evidence) != 2 {
		t.Fatalf("list = %+v", ps)
	}
	asPerson(t)
	_, needs, _ := run(t, "", "needs")
	if strings.Count(needs, "proposal approve") != 1 || !strings.Contains(needs, "aivoicebus proposal reject "+id) || !strings.Contains(needs, "Compact the who output") || strings.Contains(needs, "fills a session's context") {
		t.Errorf("needs does not show the one proposal:\n%s", needs)
	}
	asAgent(t)
	if code, _, _ := run(t, "", "proposal", "add", "no evidence"); code != exitUsage {
		t.Errorf("a proposal without evidence: %d", code)
	}
}

// Deciding is the person's: an agent's session is refused, a wrong passphrase sends nothing, and an
// approval makes one task, once.
func TestOnlyThePersonDecidesAndAnApprovedProposalIsOneTask(t *testing.T) {
	mesh(t)
	typed := approver(t)
	id, _ := file(t, sa, "Say why a task expired", "--evidence", "6 of 14 tasks got no answer", "--for", "desk")
	for _, args := range [][]string{{"proposal", "approve", id}, {"proposal", "reject", id}} {
		asAgent(t)
		if code, _, e := run(t, "", args...); code == 0 || !strings.Contains(e, "for the user, in their own terminal") {
			t.Errorf("%v from an agent's session: %d %q", args, code, e)
		}
	}
	asPerson(t)
	typed("not the passphrase")
	if code, _, e := run(t, "", "proposal", "approve", id); code == 0 || !strings.Contains(e, "wrong passphrase") {
		t.Fatalf("wrong passphrase: %d %q", code, e)
	}
	c, err := client.FromEnv()
	if err != nil {
		t.Fatal(err)
	}
	task := msg.ProposalTaskID(id)
	if ms, _ := c.Thread(task); len(ms) != 0 {
		t.Fatalf("a task was made without the passphrase: %+v", ms)
	}
	typed("correct horse battery")
	code, out, e := run(t, "", "proposal", "approve", id)
	if code != 0 || !strings.Contains(out, "sent to desk as task "+task) {
		t.Fatalf("approve: %d %q %q", code, out, e)
	}
	ms, _ := c.Thread(task)
	if len(ms) != 1 || ms[0].Kind != msg.KindTask || ms[0].To != "desk" || ms[0].From != "lap/human" || !strings.Contains(ms[0].Body, "6 of 14 tasks got no answer") || msg.PersonOnly(ms[0]) {
		t.Fatalf("the task = %+v", ms)
	}
	if _, needs, _ := run(t, "", "needs"); strings.Contains(needs, "proposal approve") {
		t.Errorf("still waiting after the decision:\n%s", needs)
	}
	if code, _, e := run(t, "", "proposal", "reject", id); code == 0 || !strings.Contains(e, "approved already") {
		t.Errorf("deciding twice: %d %q", code, e)
	}
	if ps := proposals(t, "--all"); len(ps) != 1 || ps[0].Status != proposalApproved || !strings.Contains(ps[0].Decision, task) {
		t.Errorf("list --all = %+v", ps)
	}
	if ps := proposals(t); len(ps) != 0 {
		t.Errorf("list still shows it open: %+v", ps)
	}
	// The filer is told, and filing it again says it was decided.
	if _, out := file(t, sb, "say why a task expired", "--evidence", "more"); !strings.Contains(out, "already approved") {
		t.Errorf("filed again after approval: %q", out)
	}
	t.Setenv("AIVOICEBUS_ME", sa)
	if _, inbox, _ := run(t, "", "inbox"); !strings.Contains(inbox, "proposal approved") {
		t.Errorf("the filer is not told:\n%s", inbox)
	}
}

func TestARejectedProposalMakesNoTask(t *testing.T) {
	mesh(t)
	approver(t)
	id, _ := file(t, sa, "Rewrite it all", "--evidence", "it is old")
	asPerson(t)
	if code, out, e := run(t, "", "proposal", "reject", id, "not", "worth it"); code != 0 || !strings.Contains(out, "rejected "+id) {
		t.Fatalf("reject: %d %q %q", code, out, e)
	}
	c, _ := client.FromEnv()
	if ms, _ := c.Thread(msg.ProposalTaskID(id)); len(ms) != 0 {
		t.Errorf("a rejected proposal made a task: %+v", ms)
	}
	if ps := proposals(t, "--all"); len(ps) != 1 || ps[0].Status != proposalRejected || ps[0].Decision != "not worth it" {
		t.Errorf("list = %+v", ps)
	}
	if code, out, _ := run(t, "", "done", "--all"); code != 0 || strings.Contains(out, id) {
		t.Errorf("done --all: %d %q", code, out)
	}
}

// The person decides when they get to it, often long after the session that filed the proposal has
// ended: the decision is still recorded, and an approved one still becomes its task.
func TestAProposalOfASessionThatHasGoneCanStillBeDecided(t *testing.T) {
	s := meshStore(t)
	s.SetClock(func() time.Time { return time.Now().Add(-3 * time.Hour) })
	one, _ := file(t, sa, "Compact the who output", "--evidence", "who prints 20000 characters")
	two, _ := file(t, sa, "Retry a refused send", "--evidence", "three sends failed the same way")
	s.SetClock(time.Now)
	approver(t)
	for _, args := range [][]string{{"approve", one}, {"reject", two, "not now"}} {
		if code, out, e := run(t, "", append([]string{"proposal"}, args...)...); code != 0 {
			t.Errorf("proposal %s: %d %q %q", args[0], code, out, e)
		}
	}
	got := map[string]string{}
	for _, p := range proposals(t, "--all") {
		got[p.ID] = p.Status
	}
	if got[one] != proposalApproved || got[two] != proposalRejected {
		t.Errorf("after deciding: %v", got)
	}
}

// Any holder of a machine token can send a message that names itself the person: only what the
// approver key signed decides, so nothing else closes a proposal, hides it or blocks the person.
func TestOnlyASignedDecisionCounts(t *testing.T) {
	mesh(t)
	approver(t)
	id, _ := file(t, sa, "Say why a task expired", "--evidence", "6 of 14 tasks got no answer")
	other, _ := file(t, sa, "Compact the who output", "--evidence", "who prints 20000 characters")
	asPerson(t)
	if code, out, e := run(t, "", "proposal", "reject", other, "not now"); code != 0 {
		t.Fatalf("reject: %d %q %q", code, out, e)
	}
	c, err := client.FromEnv()
	if err != nil {
		t.Fatal(err)
	}
	ms, err := c.Thread(msg.ProposalsThread)
	if err != nil {
		t.Fatal(err)
	}
	var filed msg.Message
	signed := "" // the person's real decision, on the other proposal
	for _, m := range ms {
		if m.ID == id {
			filed = m
		}
		if m.Re == other && msg.IsProposalDecision(m) {
			signed = m.Body
		}
	}
	_, key, err := ed25519.GenerateKey(nil)
	if err != nil || filed.ID == "" || signed == "" {
		t.Fatalf("set up: %v %q %q", err, filed.ID, signed)
	}
	for name, body := range map[string]string{
		"the word alone":              msg.RejectedTag + " forged",
		"another key":                 msg.SignedDecision(filed, msg.ApprovedTag+" task x", key),
		"copied from another one":     signed,
		"a signature that is garbage": msg.RejectedTag + " x\n[proposal-sig v1 AAAA]",
	} {
		for _, from := range []string{"lap/human", "desk/human"} {
			if _, err := c.Send(msg.Message{ID: msg.NewID(), From: from, To: "lap/human", Re: id, Thread: msg.ProposalsThread, Kind: msg.KindAnswer, Body: body}); err != nil {
				t.Fatalf("%s from %s: %v", name, from, err)
			}
		}
		ps := proposals(t)
		if len(ps) != 1 || ps[0].ID != id || ps[0].Status != proposalOpen || ps[0].Unchecked == "" {
			t.Fatalf("after %s: %+v", name, ps)
		}
		if _, needs, _ := run(t, "", "needs"); !strings.Contains(needs, "aivoicebus proposal approve "+id) {
			t.Fatalf("%s hid it from needs:\n%s", name, needs)
		}
	}
	if _, out, _ := run(t, "", "proposal", "show", id); !strings.Contains(out, "not counted") {
		t.Errorf("show does not say what was not counted:\n%s", out)
	}
	if code, out, e := run(t, "", "proposal", "approve", id); code != 0 {
		t.Fatalf("the person can still approve: %d %q %q", code, out, e)
	}
	for _, p := range proposals(t, "--all") {
		if p.ID == id && p.Status != proposalApproved {
			t.Errorf("after the signed approval: %+v", p)
		}
	}
}

// The signature is checked with this machine's key, so a proposal is decided where it waits.
func TestAProposalIsDecidedOnTheMachineWhereItWaits(t *testing.T) {
	mesh(t)
	approver(t)
	id, _ := file(t, boss, "Compact the who output", "--evidence", "who prints 20000 characters")
	asPerson(t)
	if code, _, e := run(t, "", "proposal", "approve", id); code == 0 || !strings.Contains(e, "waits for the person on desk") {
		t.Errorf("approving another machine's: %d %q", code, e)
	}
	if ps := proposals(t); len(ps) != 1 || ps[0].Status != proposalOpen {
		t.Errorf("list = %+v", ps)
	}
}
