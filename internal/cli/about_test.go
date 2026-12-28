package cli

import (
	"strings"
	"testing"

	"github.com/baditaflorin/aivoicebus/internal/client"
	"github.com/baditaflorin/aivoicebus/internal/msg"
)

// readingAs makes a session live on the roster with its labels, as reading its inbox does.
func readingAs(t *testing.T, me, labels string) {
	t.Helper()
	session(t, me, labels)
	if code, _, e := run(t, "", "inbox"); code != 0 {
		t.Fatalf("inbox as %s: %d %q", me, code, e)
	}
}

func hasMail(t *testing.T, me, labels, body string) bool {
	t.Helper()
	session(t, me, labels)
	_, out, _ := run(t, "", "inbox")
	return strings.Contains(out, body)
}

// A question to a group about a key that one of the sessions asked holds is answered by the lease: nothing is
// sent, and the sender is told who, how to ask only them and how to ask everyone anyway.
func TestAQuestionAboutAHeldKeyWakesNobody(t *testing.T) {
	mesh(t)
	t.Chdir(t.TempDir())
	readingAs(t, "air/claude.k2", "repo=shop,tool=claude")
	readingAs(t, "lap/claude.m3", "repo=shop,tool=claude")
	session(t, "air/claude.k2", "repo=shop,tool=claude")
	if code, _, e := run(t, "", "lease", "take", "deploy:prod", "--note", "shipping the fix", "--settle", "0s"); code != 0 {
		t.Fatalf("lease take: %d %q", code, e)
	}
	session(t, "boss/claude.a", "")
	for _, about := range []string{"deploy:prod", "deploy:*"} {
		code, out, e := run(t, "", "send", "--to", "@repo=shop", "--kind", "question", "--about", about, "is anyone deploying?")
		if code != exitFailure || out != "" {
			t.Fatalf("--about %s: %d out=%q err=%q", about, code, out, e)
		}
		for _, want := range []string{"not sent", "deploy:prod is held by air/claude.k2", "shipping the fix", "send --to air/claude.k2 --kind question", "without --about"} {
			if !strings.Contains(e, want) {
				t.Errorf("--about %s: stderr lacks %q:\n%s", about, want, e)
			}
		}
	}
	if code, out, e := run(t, "", "send", "--dry-run", "--to", "@repo=shop", "--kind", "question", "--about", "deploy:prod", "anyone?"); code != exitFailure || out != "" {
		t.Errorf("a dry run is refused where the send would be: %d %q %q", code, out, e)
	}
	if hasMail(t, "lap/claude.m3", "repo=shop,tool=claude", "deploying") {
		t.Fatal("the question was delivered although the lease answers it")
	}
	// the override the refusal names
	session(t, "boss/claude.a", "")
	if code, out, e := run(t, "", "send", "--to", "@repo=shop", "--kind", "question", "is anyone deploying?"); code != 0 || !strings.HasPrefix(out, "sent ") {
		t.Fatalf("without --about: %d %q %q", code, out, e)
	}
	if !hasMail(t, "lap/claude.m3", "repo=shop,tool=claude", "deploying") {
		t.Error("without --about it is delivered")
	}
}

// Anything less than certain is said and the message goes.
func TestAboutDeliversWhatItIsNotSureOf(t *testing.T) {
	mesh(t)
	t.Chdir(t.TempDir())
	readingAs(t, "air/claude.k2", "repo=other,tool=claude")
	readingAs(t, "lap/claude.m3", "repo=shop,tool=claude")
	session(t, "air/claude.k2", "repo=other,tool=claude")
	for _, key := range []string{"deploy:prod", "deploy:staging:api"} {
		if code, _, e := run(t, "", "lease", "take", key, "--settle", "0s"); code != 0 {
			t.Fatalf("lease take: %d %q", code, e)
		}
	}
	session(t, "boss/claude.a", "")
	for name, c := range map[string]struct {
		args []string
		want string
	}{
		"a holder that is not asked": {[]string{"--kind", "question", "--about", "deploy:prod"}, "not one of the sessions asked"},
		"a key spelt another way":    {[]string{"--kind", "question", "--about", "deploy-staging-api"}, "not the key you named"},
		"nothing recorded":           {[]string{"--kind", "question", "--about", "migrate:db"}, "no held lease or owner record answers for migrate:db"},
		"not a question":             {[]string{"--about", "deploy:prod"}, "holds back a question only"},
	} {
		code, out, e := run(t, "", append(append([]string{"send", "--to", "@repo=shop"}, c.args...), name)...)
		if code != 0 || !strings.HasPrefix(out, "sent ") || !strings.Contains(e, c.want) {
			t.Errorf("%s: %d %q %q", name, code, out, e)
		}
	}
	if code, _, e := run(t, "", "send", "--to", "@repo=shop", "--kind", "question", "--about", "two words", "x"); code != exitUsage || !strings.Contains(e, "lease key") {
		t.Errorf("a subject that names nothing: %d %q", code, e)
	}
}

// Asking who owns a subject (--about owner:SUBJECT) is answered by its record: the question is not broadcast, the
// sender is pointed at owner:SUBJECT. With no session there that can be asked it goes to the group, and a target
// that is the owner already is left alone.
func TestAQuestionAboutWhoOwnsASubjectIsPointedAtTheOwner(t *testing.T) {
	ownerMesh(t)
	session(t, "boss/claude.a", "")
	code, out, e := run(t, "", "send", "--to", "*/claude", "--kind", "question", "--about", "owner:"+ownerSubject, "who tunes the pool?")
	if code != exitFailure || out != "" {
		t.Fatalf("send: %d %q %q", code, out, e)
	}
	for _, want := range []string{"owner:" + ownerSubject + " -> imac", "send --to owner:" + ownerSubject + " --kind question", "without --about"} {
		if !strings.Contains(e, want) {
			t.Errorf("stderr lacks %q:\n%s", want, e)
		}
	}
	if hasMail(t, "imac/claude.b5c9", "tool=claude", "who tunes the pool?") {
		t.Fatal("broadcast although the subject has an owner")
	}
	session(t, "boss/claude.a", "")
	if code, out, e = run(t, "", "send", "--to", "owner:"+ownerSubject, "--kind", "question", "--about", "owner:"+ownerSubject, "to the owner"); code != 0 || !strings.HasPrefix(out, "sent ") {
		t.Errorf("an owner target is sent: %d %q %q", code, out, e)
	}

	// the record names a role nobody has: the owner cannot be asked, so the group is
	session(t, "imac/claude.fce3", "tool=claude")
	if code, _, e := run(t, "", "owner", "set", "service:gateway", "--role", "gone"); code != 0 {
		t.Fatalf("owner set: %d %q", code, e)
	}
	session(t, "boss/claude.a", "")
	code, out, e = run(t, "", "send", "--to", "*/claude", "--kind", "question", "--about", "owner:service:gateway", "which pool?")
	if code != 0 || !strings.HasPrefix(out, "sent ") || !strings.Contains(e, "no session there can be asked now") {
		t.Errorf("nobody to ask: %d %q %q", code, out, e)
	}
}

// An owner record says who answers for a subject, not what is happening to it: a question about the subject itself
// goes to the group, with the owner named beside it.
func TestAnOwnerRecordAloneDoesNotAnswerAQuestionAboutItsSubject(t *testing.T) {
	ownerMesh(t)
	session(t, "boss/claude.a", "")
	code, out, e := run(t, "", "send", "--to", "*/claude", "--kind", "question", "--about", ownerSubject, "is anyone resizing it?")
	if code != 0 || !strings.HasPrefix(out, "sent ") {
		t.Fatalf("send: %d %q %q", code, out, e)
	}
	for _, want := range []string{"owner:" + ownerSubject + " -> imac", "about owner:" + ownerSubject} {
		if !strings.Contains(e, want) {
			t.Errorf("the note beside the send lacks %q:\n%s", want, e)
		}
	}
	if !hasMail(t, "imac/claude.b5c9", "tool=claude", "is anyone resizing it?") {
		t.Error("the question was not delivered")
	}

	// a held lease still answers, and the note about the owner does not claim the question went out
	session(t, "imac/claude.pve1", "role=pve,tool=claude")
	if code, _, e := run(t, "", "lease", "take", ownerSubject, "--settle", "0s"); code != 0 {
		t.Fatalf("lease take: %d %q", code, e)
	}
	session(t, "boss/claude.a", "")
	code, out, e = run(t, "", "send", "--to", "*/claude", "--kind", "question", "--about", ownerSubject, "anyone?")
	if code != exitFailure || out != "" || !strings.Contains(e, "is held by imac/claude.pve1") || !strings.Contains(e, "owner:"+ownerSubject+" -> imac") {
		t.Fatalf("held: %d %q %q", code, out, e)
	}
	if strings.Contains(e, "it is sent") {
		t.Errorf("nothing was sent, yet a note says it was:\n%s", e)
	}
}

// A public SSH key record is a lease nobody is working under: a wildcard does not make it an answer.
func TestAWildcardAboutDoesNotTakeAnSSHKeyRecordForWork(t *testing.T) {
	mesh(t)
	t.Chdir(t.TempDir())
	const holder = "air/claude.k2"
	readingAs(t, holder, "repo=shop,tool=claude")
	c, err := client.FromEnv()
	if err != nil {
		t.Fatal(err)
	}
	id := msg.NewID()
	if _, err := c.Send(msg.Message{ID: id, From: holder, To: holder, Thread: id, Kind: msg.KindLease, Body: msg.LeaseBody("sshpub:host:box", "{}"), TTL: 3600}); err != nil {
		t.Fatal(err)
	}
	session(t, "boss/claude.a", "")
	for _, about := range []string{"s*", "*", "sshpub:*", "sshpub:host:box"} {
		code, out, e := run(t, "", "send", "--to", "@repo=shop", "--kind", "question", "--about", about, "is anyone on "+about)
		if code != 0 || !strings.HasPrefix(out, "sent ") {
			t.Errorf("--about %s: %d %q %q", about, code, out, e)
		}
	}
}

// A notice (an fyi to a group) does not end a standing-by wait: it stays unread, and the wait says so.
func TestANoticeDoesNotEndAWait(t *testing.T) {
	mesh(t)
	t.Chdir(t.TempDir())
	readingAs(t, "lap/claude.m3", "tool=claude")
	session(t, "boss/claude.a", "")
	if code, _, e := run(t, "", "send", "--to", "*/claude", "--prio", "fyi", "new release is out"); code != 0 {
		t.Fatalf("send: %d %q", code, e)
	}
	session(t, "lap/claude.m3", "tool=claude")
	code, out, e := run(t, "", "wait", "--for", "1500ms", "--every", "1s")
	if code != exitTimeout || strings.Contains(out, "new release") || !strings.Contains(e, "1 fyi notice(s) to a group did not end the wait") {
		t.Fatalf("wait: %d %q %q", code, out, e)
	}
	if code, out, e = run(t, "", "wait", "--notices", "--for", "5s"); code != 0 || !strings.Contains(out, "new release is out") {
		t.Fatalf("wait --notices: %d %q %q", code, out, e)
	}
	// an fyi to this session alone is not a notice
	session(t, "boss/claude.a", "")
	if code, _, e := run(t, "", "send", "--to", "lap/claude.m3", "--prio", "fyi", "your branch is merged"); code != 0 {
		t.Fatalf("send: %d %q", code, e)
	}
	session(t, "lap/claude.m3", "tool=claude")
	if code, out, e = run(t, "", "wait", "--for", "5s"); code != 0 || !strings.Contains(out, "your branch is merged") {
		t.Fatalf("a direct fyi: %d %q %q", code, out, e)
	}
}
