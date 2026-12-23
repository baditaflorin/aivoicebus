package person_test

import (
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/baditaflorin/aivoicebus/internal/person"
	"github.com/baditaflorin/aivoicebus/internal/person/persontest"
)

func asked() person.Question {
	return person.Question{ID: "0123456789abcdef", Machine: "air", Session: "session-1", Agent: "claude", Asked: `[{"question":"Blue or green?"}]`, At: time.Now()}
}

func enrolled(t *testing.T) *persontest.Signer {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	k := persontest.New(t)
	k.EnrolPasskey(t, "test-key")
	return k
}

func TestASignedAnswerIsTakenOnce(t *testing.T) {
	q := asked()
	a := enrolled(t).SignInFor(t, 20*time.Minute, nil).Answer(t, q, nil, "green")
	if name, err := person.JudgeAnswer(a, q, time.Now()); err != nil || name != "test-key" {
		t.Fatal(name, err)
	}
	if _, err := person.JudgeAnswer(a, q, time.Now()); err == nil || !strings.Contains(err.Error(), "used already") {
		t.Fatalf("a replay: %v", err)
	}
}

func TestOneSignInAnswersSeveralQuestions(t *testing.T) {
	b := enrolled(t).SignInFor(t, 20*time.Minute, nil)
	for _, id := range []string{"one", "two", "three"} {
		q := asked()
		q.ID = id
		if _, err := person.JudgeAnswer(b.Answer(t, q, nil, "green"), q, time.Now()); err != nil {
			t.Fatal(id, err)
		}
	}
}

func TestAnAnswerForSomethingElseIsRefused(t *testing.T) {
	b := enrolled(t).SignInFor(t, 20*time.Minute, nil)
	for name, c := range map[string]struct {
		edit func(*person.Answer)
		want string
	}{
		"another machine":   {func(a *person.Answer) { a.Machine = "pro" }, "another machine"},
		"another session":   {func(a *person.Answer) { a.Session = "session-2" }, "another session"},
		"another question":  {func(a *person.Answer) { a.Question = "ffff" }, "another question"},
		"other words shown": {func(a *person.Answer) { a.Asked = `[{"question":"Red or green?"}]` }, "does not fit"},
		"expired":           {func(a *person.Answer) { a.Exp = time.Now().Add(-time.Second).Unix() }, "has expired"},
		"outlasts sign-in":  {func(a *person.Answer) { a.Exp = a.SignIn.Exp + 1 }, "outlast"},
		"no nonce":          {func(a *person.Answer) { a.Nonce = "" }, "malformed"},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := person.JudgeAnswer(b.Answer(t, asked(), c.edit, "green"), asked(), time.Now()); err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatal(err)
			}
		})
	}
}

func TestAForgedAnswerIsRefused(t *testing.T) {
	k := enrolled(t)
	b, thief := k.SignInFor(t, 20*time.Minute, nil), persontest.New(t)
	q := asked()
	for name, make := range map[string]func() person.Answer{
		"changed after signing": func() person.Answer { a := b.Answer(t, q, nil, "green"); a.Answers = []string{"blue"}; return a },
		"split differently":     func() person.Answer { a := b.Answer(t, q, nil, "a", "b"); a.Answers = []string{"a1\nb"}; return a },
		"a key of its own":      func() person.Answer { return thief.SignInFor(t, 20*time.Minute, nil).Answer(t, q, nil, "green") },
		"a borrowed sign-in": func() person.Answer {
			return persontest.Browser{Key: thief, SignIn: b.SignIn}.Answer(t, q, nil, "green")
		},
		"a swapped key": func() person.Answer {
			s := b.SignIn
			s.Key = thief.B64()
			return persontest.Browser{Key: thief, SignIn: s}.Answer(t, q, nil, "green")
		},
		"no signature": func() person.Answer { a := b.Answer(t, q, nil, "green"); a.Sig = nil; return a },
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := person.JudgeAnswer(make(), q, time.Now()); err == nil {
				t.Fatal("accepted")
			}
		})
	}
	if _, err := person.JudgeAnswer(b.Answer(t, q, nil, "green"), q, time.Now()); err != nil {
		t.Fatal("the real one still counts:", err)
	}
}

func TestASignInIsShortAndFromTheEnrolledPage(t *testing.T) {
	k := enrolled(t)
	for name, c := range map[string]struct {
		ttl  time.Duration
		edit func(*persontest.Assertion)
		want string
	}{
		"twenty minutes": {20 * time.Minute, nil, ""},
		"too long":       {time.Hour, nil, "longer than"},
		"over":           {-time.Second, nil, "has expired"},
		"another page":   {time.Minute, func(a *persontest.Assertion) { a.Origin = "https://evil.example" }, "another page"},
		"another site":   {time.Minute, func(a *persontest.Assertion) { a.RPID = "evil.example" }, "another site"},
		"in a frame":     {time.Minute, func(a *persontest.Assertion) { a.CrossOrigin = true }, "another page"},
		"no finger":      {time.Minute, func(a *persontest.Assertion) { a.Flags = 1 }, "without the person"},
		"an enrolment":   {time.Minute, func(a *persontest.Assertion) { a.Type = "webauthn.create" }, "not a signature"},
		"something else": {time.Minute, func(a *persontest.Assertion) { a.Challenge = []byte("x") }, "was changed"},
	} {
		_, err := person.JudgeSignIn(k.SignInFor(t, c.ttl, c.edit).SignIn, time.Now())
		if c.want == "" && err != nil || c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestAHoldIsJudgedByItsOwnTime(t *testing.T) {
	k, now := enrolled(t), time.Now()
	long := k.HoldFor(t, 20*time.Minute, 8*time.Hour, nil).SignIn
	changed, stranger := long, persontest.New(t).HoldFor(t, time.Minute, time.Hour, nil).SignIn
	changed.Hold--
	for name, c := range map[string]struct {
		s    person.SignIn
		at   time.Time
		want string
	}{
		"now":                {long, now, ""},
		"after the sign-in":  {long, now.Add(7 * time.Hour), ""},
		"after the hold":     {long, now.Add(9 * time.Hour), "no longer keeps"},
		"changed":            {changed, now, "was changed"},
		"too long":           {k.HoldFor(t, time.Minute, 9*time.Hour, nil).SignIn, now, "for longer than"},
		"before the sign-in": {k.HoldFor(t, 10*time.Minute, time.Minute, nil).SignIn, now, "malformed"},
		"by another passkey": {stranger, now, ""},
	} {
		_, err := person.JudgeHold(c.s, c.at)
		if name == "by another passkey" {
			if err == nil {
				t.Error("a stranger's hold counts")
			}
		} else if c.want == "" && err != nil || c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := person.JudgeSignIn(long, now.Add(time.Hour)); err == nil {
		t.Error("the hold lets someone answer")
	}
}

func TestWithNoPasskeyNothingIsTaken(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	if _, err := person.JudgeSignIn(persontest.New(t).SignInFor(t, time.Minute, nil).SignIn, time.Now()); err == nil {
		t.Fatal("accepted")
	}
}

// The page signs with JavaScript: these bytes are pinned in its tests too.
func TestTheSignedBytesAreTheOnesThePageSigns(t *testing.T) {
	s := person.SignIn{Nonce: "n", Key: "k", Exp: 1800000000, Hold: 1800003600}
	if got := base64.RawURLEncoding.EncodeToString(s.Challenge()); got != signInVector {
		t.Errorf("sign-in challenge %s", got)
	}
	a := person.Answer{Nonce: "n", Machine: "air", Session: "s", Question: "q", Asked: `[{"question":"Știi?"}]`, Exp: 1800000000, Answers: []string{"da, știu", "b"}}
	if got := string(a.SignedBytes()); got != "aivoicebus-person answer v1\n1\nn\n3\nair\n1\ns\n1\nq\n23\n[{\"question\":\"Știi?\"}]\n10\n1800000000\n9\nda, știu\n1\nb\n" {
		t.Errorf("%q", got)
	}
}

const signInVector = "9dEgsqaj6YuxvOMbQpHs_nlulgIBKR8mNaVeoxCJzPA"

func TestAWireBodyReadsBackAndNothingElseDoes(t *testing.T) {
	body, err := person.Wire(person.WireAsk, asked())
	var q person.Question
	if err != nil || person.WireKind(body) != person.WireAsk || person.Unwire(body, &q) != nil || q.ID != asked().ID || q.Asked != asked().Asked {
		t.Fatal(body, err, q)
	}
	extra, _ := json.Marshal(map[string]string{"state": "delivered", "more": "x"})
	for _, b := range []string{"", "hello", body[:len(body)-1], body + "x", "[person answer v1 ask]", "[person answer v1 outcome " + base64.RawURLEncoding.EncodeToString(extra) + "]"} {
		var o person.Outcome
		if person.Unwire(b, &o) == nil {
			t.Errorf("read %q", b)
		}
	}
}
