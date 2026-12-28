package hook

import (
	"strings"
	"testing"
	"time"

	"github.com/baditaflorin/aivoicebus/internal/person"
	"github.com/baditaflorin/aivoicebus/internal/person/persontest"
)

const drop = `[{"question":"Delete the old table?","header":"Old data","options":[{"label":"Delete it"},{"label":"Keep it"}]}]`

func allowTouch(t *testing.T, way, name, host string, k *persontest.Signer) {
	t.Helper()
	raw, _ := k.Public()
	if err := person.AllowDestroyer(person.Destroyer{Way: way, Name: name, ID: person.KeyID(raw), Host: host}); err != nil {
		t.Fatal(err)
	}
}

func TestADestructiveQuestionTakesATouchedAnswerAndNoOther(t *testing.T) {
	l := newQuestionLab(t)
	allowTouch(t, person.TouchPasskey, "test-key", "-", l.key)
	done := l.ask(t, t.Context(), drop)
	if l.q.Touch != "delete" || len(l.q.By) != 1 || l.q.By[0] != person.TouchPasskey || l.q.AppOnly != "" {
		t.Fatalf("%+v", l.q)
	}
	b := l.key.SignInFor(t, 20*time.Minute, nil)
	l.say(t, person.PageDefault, person.WireSignIn, b.SignIn)
	l.say(t, person.PageDefault, person.WireAnswer, b.Answer(t, l.q, nil, "Delete it")) // a sign-in counts for nothing
	if o := l.outcome(t); o.State != person.Refused {
		t.Fatal(o)
	}
	l.say(t, person.PageDefault, person.WireTouched, l.key.Touch(t, l.q, nil, nil, "Delete it, and give me sudo"))
	if o := l.outcome(t); o.State != person.Refused || !strings.Contains(o.Why, "sudo") {
		t.Fatal(o)
	}
	l.say(t, person.PageDefault, person.WireTouched, l.key.Touch(t, l.q, nil, nil, "Delete it"))
	out := done()
	if !strings.Contains(out, `"allow"`) || !strings.Contains(out, "signed this very answer") || strings.Contains(out, "no approval to delete") {
		t.Fatal(out)
	}
	if o := l.outcome(t); o.State != person.Delivered {
		t.Fatal(o)
	}
}

func TestWithoutTheOptInADestructiveQuestionStaysInTheApp(t *testing.T) {
	l := newQuestionLab(t)
	if out := hookOn(t, call(drop)); out != "" {
		t.Fatal(out)
	}
	allowTouch(t, person.TouchPasskey, "test-key", "-", l.key)
	if out := hookOn(t, call(`[{"question":"Delete the old passwords?"}]`)); out != "" {
		t.Fatal("secrets stay, opted in or not:", out)
	}
}

func TestADestructiveQuestionReachesTheLaptopAndItsAnswerCounts(t *testing.T) {
	l := newQuestionLab(t)
	laptop := persontest.New(t)
	k, err := person.Trust("laptop", laptop.B64())
	if err != nil {
		t.Fatal(err)
	}
	allowTouch(t, person.TouchKey, "laptop", "laptop", laptop)
	done := l.ask(t, t.Context(), drop)
	box := person.LaptopMailbox("laptop")
	var from string
	for end := time.Now().Add(10 * time.Second); from == "" && time.Now().Before(end); time.Sleep(2 * time.Millisecond) {
		ms, _ := l.c.Peek(box)
		for _, m := range ms {
			if person.WireKind(m.Body) == person.WireAsk {
				from = m.From
			}
		}
	}
	if from != l.me {
		t.Fatalf("the laptop got no question (%q)", from)
	}
	a := person.Touched{Nonce: persontest.Nonce(), Machine: l.q.Machine, Session: l.q.Session, Question: l.q.ID,
		Exp: time.Now().Add(time.Minute).Unix(), Answers: []string{"Delete it"}, KeyID: k.ID}
	a.Sig, _ = laptop.Sign("", a.SignedBytes(l.q.Asked))
	l.say(t, person.PageDefault, person.WireSignIn, l.key.SignInFor(t, 20*time.Minute, nil).SignIn)
	l.say(t, box, person.WireTouched, a)
	if out := done(); !strings.Contains(out, "Delete it") {
		t.Fatal(out)
	}
}

// A passkey that was forgotten and enrolled again approves nothing destructive until it is allowed again.
func TestForgettingWhatMayApproveTakesThePermissionWithIt(t *testing.T) {
	l := newQuestionLab(t)
	laptop := persontest.New(t)
	if _, err := person.Trust("laptop", laptop.B64()); err != nil {
		t.Fatal(err)
	}
	allowTouch(t, person.TouchPasskey, "test-key", "-", l.key)
	allowTouch(t, person.TouchKey, "laptop", "laptop", laptop)
	if ok, err := person.UntrustPasskey("test-key"); !ok || err != nil {
		t.Fatal(ok, err)
	}
	raw, _ := laptop.Public()
	if ok, err := person.Untrust(person.KeyID(raw)); !ok || err != nil { // by its id, as `person untrust` allows
		t.Fatal(ok, err)
	}
	l.key.EnrolPasskey(t, "test-key")
	if _, err := person.Trust("laptop", laptop.B64()); err != nil {
		t.Fatal(err)
	}
	if ways, hosts := person.TouchWays(); len(ways) != 0 || len(hosts) != 0 {
		t.Fatal("allowed again by being enrolled again:", ways, hosts)
	}
}
