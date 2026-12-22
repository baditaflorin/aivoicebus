package person_test

import (
	"encoding/base64"
	"strings"
	"testing"

	"github.com/baditaflorin/aivoicebus/internal/person"
	"github.com/baditaflorin/aivoicebus/internal/person/persontest"
	"time"
)

func decode(t *testing.T, body string) string {
	t.Helper()
	line := body[strings.LastIndex(body, "\n")+1:]
	b, err := base64.RawURLEncoding.DecodeString(strings.TrimSuffix(strings.TrimPrefix(line, "[person v2 "), "]"))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func encode(j string) string {
	return "[person v2 " + base64.RawURLEncoding.EncodeToString([]byte(j)) + "]"
}

func TestAMalformedMarkIsRefused(t *testing.T) {
	home(t)
	s := persontest.New(t)
	s.EnrolPasskey(t, "k")
	j := decode(t, s.AnswerBody(t, persontest.NewAnswer(waits, "air", "yes"), nil))
	for name, body := range map[string]string{
		"not base64": "yes\n[person v2 ***]", "not json": "yes\n" + encode("x"), "empty": "yes\n[person v2 ]",
		"no end": strings.TrimSuffix("yes\n"+encode(j), "]"), "two objects": "yes\n" + encode(j+j),
		"an extra field": "yes\n" + encode(strings.Replace(j, "{", `{"admin":true,`, 1)),
		"too long":       "yes\n" + encode(j+strings.Repeat(" ", person.AnswerMarkMax)),
	} {
		t.Run(name, func(t *testing.T) { refused(t, answerMsg(body), waits, time.Now(), "malformed") })
	}
	refused(t, answerMsg(encode(j)), waits, time.Now(), "no passkey mark")
	refused(t, answerMsg("yes"), waits, time.Now(), "no passkey mark")
}

// The page computes the challenge in JavaScript (scripts/passkeyproof/challenge.js): both must agree on this vector.
func TestTheChallengeOfAKnownAnswer(t *testing.T) {
	a := person.Answer{Nonce: "n", Machine: "m", Session: "s", Turn: "t", Question: "Ștergi?", Exp: 1, Text: "da ✓"}
	if got := base64.RawURLEncoding.EncodeToString(a.Challenge()); got != challengeVector {
		t.Fatalf("%s", got)
	}
}

const challengeVector = "TY8QCyS-yBc-1ZYtJw9tM4vX0x30yJyFwiO3pqWSayQ"
