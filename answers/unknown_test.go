package answers

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/baditaflorin/aivoicebus/internal/hook"
	"github.com/baditaflorin/aivoicebus/internal/person"
	"github.com/baditaflorin/aivoicebus/internal/person/persontest"
)

type known struct {
	Passkeys []string `json:"passkeys"`
	Passkey  string   `json:"passkey"`
	Unknown  []struct {
		Machine string `json:"machine"`
		None    bool   `json:"none"`
	} `json:"unknown"`
}

func (l *lab) known(t *testing.T, ok func(known) bool) known {
	t.Helper()
	var k known
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(2 * time.Millisecond) {
		w := httptest.NewRecorder()
		l.h.ServeHTTP(w, httptest.NewRequest("GET", "/", nil))
		k = known{}
		if err := json.Unmarshal(w.Body.Bytes(), &k); err != nil {
			t.Fatal(err)
		}
		if ok(k) {
			return k
		}
	}
	t.Fatalf("still %+v", k)
	return k
}

func TestTheRelayRemembersPublicKeysAndFindsTheOneInUse(t *testing.T) {
	l := newLab(t)
	mine, other := l.key.B64(), persontest.New(t).B64()
	l.do(t, "POST", "/signin", l.key.SignInFor(t, 20*time.Minute, nil).SignIn)
	l.known(t, func(k known) bool { return k.Passkey == "" && len(k.Passkeys) == 0 })
	for _, p := range []string{other, mine, mine} { // told after the sign-in, by a browser that made it long ago
		if _, code := l.do(t, "POST", "/passkey", map[string]string{"public": p}); code != http.StatusOK {
			t.Fatal(code)
		}
	}
	l.stop()
	l.start(t)
	l.known(t, func(k known) bool { return k.Passkey == mine && slices.Equal(k.Passkeys, []string{other, mine}) })
	for _, bad := range []any{map[string]string{"public": "x"}, map[string]string{}, "x", map[string]string{"public": mine, "name": "x"}} {
		if p, code := l.do(t, "POST", "/passkey", bad); code != http.StatusBadRequest || p.Error == "" {
			t.Error(bad, code)
		}
	}
	for range maxKeys - 2 {
		l.do(t, "POST", "/passkey", map[string]string{"public": persontest.New(t).B64()})
	}
	if _, code := l.do(t, "POST", "/passkey", map[string]string{"public": persontest.New(t).B64()}); code != http.StatusTooManyRequests {
		t.Fatal(code)
	}
}

func TestAMachineThatDoesNotKnowThePasskeyIsNamed(t *testing.T) {
	l := newLab(t)
	old := hook.QuestionReply
	hook.QuestionReply = 500 * time.Millisecond
	defer func() { hook.QuestionReply = old }()
	stranger := persontest.New(t)
	named := func(k known) bool { return len(k.Unknown) == 1 && k.Unknown[0].Machine == "air" && !k.Unknown[0].None }
	l.do(t, "POST", "/signin", stranger.SignInFor(t, 20*time.Minute, nil).SignIn)
	ask(t)()
	l.known(t, named)
	if it := l.until(t, person.Refused); !strings.Contains(it.Why, "does not know the passkey") {
		t.Fatalf("%+v", it)
	}
	stranger.EnrolPasskey(t, "the-other") // now it does
	done := ask(t)
	l.known(t, func(k known) bool { return len(k.Unknown) == 0 })
	l.until(t, Waiting)
	l.do(t, "POST", "/unhold", nil)
	done()
}

func TestWordOfAnUnknownPasskeyIsForTheSignInItNames(t *testing.T) {
	l := newLab(t)
	first := persontest.New(t).SignInFor(t, 20*time.Minute, nil).SignIn
	l.do(t, "POST", "/signin", first)
	l.machine(t, person.WireUnknown, person.Unknown{Nonce: first.Nonce})
	l.known(t, func(k known) bool { return len(k.Unknown) == 1 })
	l.do(t, "POST", "/signin", first) // the same again, by a browser after a restart
	l.known(t, func(k known) bool { return len(k.Unknown) == 1 })
	l.do(t, "POST", "/signin", l.key.SignInFor(t, 20*time.Minute, nil).SignIn)
	l.known(t, func(k known) bool { return len(k.Unknown) == 0 })
	l.machine(t, person.WireUnknown, person.Unknown{Nonce: first.Nonce}) // late
	l.machine(t, person.WireUnknown, person.Unknown{})
	l.machine(t, person.WireUnknown, person.Unknown{None: true})
	k := l.known(t, func(k known) bool { return len(k.Unknown) == 1 })
	if !k.Unknown[0].None {
		t.Fatal(k)
	}
	l.do(t, "POST", "/signin", l.key.SignInFor(t, 20*time.Minute, nil).SignIn)
	l.known(t, func(k known) bool { return len(k.Unknown) == 1 }) // still none, whoever signs in
	hook.TellUnknown(person.Unknown{})                            // the person enrolled one
	l.known(t, func(k known) bool { return len(k.Unknown) == 0 })
}
