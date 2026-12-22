package person

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/baditaflorin/aivoicebus/internal/config"
	"github.com/baditaflorin/aivoicebus/internal/msg"
)

// An answer the person gave on a web page, signed with a passkey (WebAuthn: Touch ID, Face ID).
//
// It is weaker than the fingerprint mark of person.go in one way that no check here can mend: the browser's
// dialog does not show the text, so the page decides what the person believes they sign. It is therefore good
// for one thing only, the answer to the question it names, in the turn that asked it, and is never judged by
// Judge or shown by an ordinary inbox: only the session it is for takes it (hook.RunAnswer), once.
//
// It travels as the last line of the body, `[person v2 DATA]`, DATA being base64url JSON (answerMark).

const (
	answerDomain = "aivoicebus-person-v2 answer\n"
	answerStart  = "[person v2 "
	// AnswerMarkMax is the longest a v2 mark line can be.
	AnswerMarkMax = 8 << 10
	// AnswerTTL is the longest an answer may be good for: one that claims more is refused, so the list of
	// used nonces stays short.
	AnswerTTL = 12 * time.Hour

	usedFile    = "person-answers-used"
	clockLeeway = 2 * time.Minute
)

// Answer is everything the passkey signs. Machine, Session, Turn and Question say what it answers.
type Answer struct {
	Nonce    string `json:"nonce"`
	Machine  string `json:"machine"`
	Session  string `json:"session"` // the full session id
	Turn     string `json:"turn"`
	Question string `json:"question"` // as the page showed it
	Exp      int64  `json:"exp"`      // unix seconds
	Text     string `json:"-"`        // the answer: the body above the mark line
}

// answerMark is DATA: the signed fields but the text, and the browser's assertion.
type answerMark struct {
	Answer
	KID        string `json:"kid"`
	ClientData []byte `json:"client_data"`
	AuthData   []byte `json:"auth_data"`
	Sig        []byte `json:"sig"`
}

// Challenge is what the page hands the browser to sign: the SHA-256 of the fields, each preceded by its
// length in bytes, so no two different answers read the same.
func (a Answer) Challenge() []byte {
	var b bytes.Buffer
	b.WriteString(answerDomain)
	for _, f := range []string{a.Nonce, a.Machine, a.Session, a.Turn, a.Question, strconv.FormatInt(a.Exp, 10), a.Text} {
		b.WriteString(strconv.Itoa(len(f)) + "\n" + f + "\n")
	}
	sum := sha256.Sum256(b.Bytes())
	return sum[:]
}

// AnswerBody is the body that carries a with its assertion.
func AnswerBody(a Answer, kid string, clientData, authData, sig []byte) (string, error) {
	j, err := json.Marshal(answerMark{Answer: a, KID: kid, ClientData: clientData, AuthData: authData, Sig: sig})
	if err != nil {
		return "", err
	}
	line := answerStart + base64.RawURLEncoding.EncodeToString(j) + "]"
	if len(line) > AnswerMarkMax {
		return "", errors.New("the question is too long for a signed answer: shorten it")
	}
	return Attach(a.Text, line), nil
}

// splitAnswer separates a body into the answer's text and its mark line, as Split does for a v1 mark.
func splitAnswer(body string) (text, line string, ok bool) {
	i := strings.LastIndex(body, "\n")
	if i < 0 || !strings.HasPrefix(body[i+1:], answerStart) {
		return body, "", false
	}
	return body[:i], body[i+1:], true
}

// IsAnswer reports whether body ends in what looks like a passkey answer's mark.
func IsAnswer(body string) bool { _, _, ok := splitAnswer(body); return ok }

// Waiting is what this machine knows of the session that waits: its own record, never a peer's word.
type Waiting struct{ Me, Session, Turn, Question string }

// JudgeAnswer checks m as an answer for w and, when everything holds, uses up its nonce, so a second call
// with the same answer refuses it. It returns the answer and the enrolled passkey's name.
func JudgeAnswer(m msg.Message, w Waiting, now time.Time) (Answer, string, error) {
	fail := func(why string) (Answer, string, error) { return Answer{}, "", errors.New(why) }
	text, line, ok := splitAnswer(m.Body)
	if !ok || strings.TrimSpace(text) == "" {
		return fail("it carries no passkey mark")
	}
	if len(line) > AnswerMarkMax || !strings.HasSuffix(line, "]") {
		return fail("the mark is malformed")
	}
	raw, err := base64.RawURLEncoding.Strict().DecodeString(strings.TrimSuffix(strings.TrimPrefix(line, answerStart), "]"))
	if err != nil {
		return fail("the mark is malformed")
	}
	var a answerMark
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if d.Decode(&a) != nil || d.More() || !validNonce(a.Nonce) {
		return fail("the mark is malformed")
	}
	a.Text = text
	if m.Retracted != nil || m.Verified != msg.VerifiedSigned {
		return fail("the message itself is not signed by a machine this one knows")
	}
	keys, err := Passkeys()
	if err != nil {
		return fail("this machine's list of passkeys cannot be read")
	}
	var key *Passkey
	for i := range keys {
		if keys[i].ID == a.KID {
			key = &keys[i]
		}
	}
	if key == nil {
		return fail("its passkey is not one the person enrolled on this machine")
	}
	if err := verifyAssertion(*key, a.Challenge(), a.ClientData, a.AuthData, a.Sig); err != nil {
		return fail(err.Error())
	}
	// From here on the person signed these words; what is left is whether they were meant for this turn.
	exp := time.Unix(a.Exp, 0)
	switch {
	case m.To != w.Me || a.Machine != msg.HostOf(w.Me):
		return fail("it was signed for another machine or session")
	case w.Session == "" || a.Session != w.Session:
		return fail("it was signed for another session")
	case w.Turn == "" || a.Turn != w.Turn:
		return fail("the session has moved on since that question")
	case a.Question != w.Question:
		return fail("the question it answers is not the one this session asked")
	case !now.Before(exp):
		return fail("it has expired")
	case exp.Sub(now) > AnswerTTL+clockLeeway:
		return fail("it claims to be good for longer than an answer may be")
	}
	switch fresh, err := useNonce(a.Nonce, a.Exp, now); {
	case err != nil:
		return fail("this machine cannot record that it was used: " + err.Error())
	case !fresh:
		return fail("it was used already")
	}
	return a.Answer, key.Name, nil
}

func validNonce(s string) bool {
	b, err := base64.RawURLEncoding.Strict().DecodeString(s)
	return err == nil && len(b) == 32
}

// verifyAssertion checks a WebAuthn assertion (https://www.w3.org/TR/webauthn-3/#sctn-verifying-assertion) for
// an ES256 key. The signature counter is not looked at: a passkey that is synced between devices keeps it at 0.
func verifyAssertion(k Passkey, challenge, clientData, authData, sig []byte) error {
	var c struct {
		Type        string `json:"type"`
		Challenge   string `json:"challenge"`
		Origin      string `json:"origin"`
		CrossOrigin bool   `json:"crossOrigin"`
	}
	if json.Unmarshal(clientData, &c) != nil {
		return errors.New("the browser's part of the mark is malformed")
	}
	pub, _, err := ParsePublic(k.Public)
	if err != nil {
		return errors.New("the enrolled passkey cannot be read")
	}
	rp, err := rpID(k.Origin)
	if err != nil {
		return errors.New("the enrolled passkey's page cannot be read")
	}
	rpHash := sha256.Sum256([]byte(rp))
	cd := sha256.Sum256(clientData)
	const present, verified = 0x01, 0x04
	switch {
	case c.Type != "webauthn.get":
		return errors.New("it is not a signature the person was asked for")
	case c.Challenge != base64.RawURLEncoding.EncodeToString(challenge):
		return errors.New("the answer or what it is for was changed after it was signed")
	case c.Origin != k.Origin || c.CrossOrigin:
		return errors.New("it was signed on another page than the enrolled one")
	case len(authData) < 37 || !bytes.Equal(authData[:32], rpHash[:]):
		return errors.New("it was signed for another site")
	case authData[32]&present == 0 || authData[32]&verified == 0:
		return errors.New("it was made without the person's finger, face or passcode")
	case !Verify(pub, append(bytes.Clone(authData), cd[:]...), sig):
		return errors.New("the signature does not verify")
	}
	return nil
}

// rpID is the host a passkey made on origin belongs to. Plain http is for a test page on this machine only.
func rpID(origin string) (string, error) {
	u, err := url.Parse(origin)
	if err != nil || u.Host == "" || u.Scheme+"://"+u.Host != origin || strings.ToLower(origin) != origin {
		return "", errors.New("the page is written as https://host, with nothing after it")
	}
	if u.Scheme != "https" && (u.Scheme != "http" || u.Hostname() != "localhost") {
		return "", errors.New("the page must be https (http is for localhost only)")
	}
	return u.Hostname(), nil
}

// useNonce records nonce as used until exp and reports whether it was new. The lines are EXP NONCE; those that
// expired are dropped, since an expired answer is refused before this is asked.
func useNonce(nonce string, exp int64, now time.Time) (fresh bool, err error) {
	err = config.UpdateSmall(usedFile, func(old string) (string, error) {
		fresh = true
		var keep strings.Builder
		for _, l := range strings.Split(old, "\n") {
			at, n, ok := strings.Cut(l, " ")
			t, perr := strconv.ParseInt(at, 10, 64)
			if !ok || perr != nil {
				continue
			}
			if n == nonce {
				fresh = false
			}
			if t > now.Unix() || n == nonce {
				keep.WriteString(l + "\n")
			}
		}
		if !fresh {
			return old, nil
		}
		text := keep.String() + strconv.FormatInt(exp, 10) + " " + nonce + "\n"
		if len(text) > config.MaxSmallFile {
			return "", fmt.Errorf("too many answers in %s", AnswerTTL)
		}
		return text, nil
	})
	return fresh && err == nil, err
}
