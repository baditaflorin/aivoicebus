package person

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/baditaflorin/aivoicebus/internal/config"
)

// Answers the person gives on a web page, in two steps. One touch of a passkey (WebAuthn: Touch ID, Face ID)
// signs a SignIn: a key the browser just made, good for SignInTTL at most. That key, which never leaves the
// browser, signs each Answer. An answer carries its sign-in, so this machine checks both and takes nobody's word.
//
// It proves less than the fingerprint mark of person.go: the browser's dialog does not show the answers, so for
// the length of a sign-in the page itself is trusted. An answer is therefore good only for the question it names,
// and is never judged by Judge or shown as a message from the person.

const (
	signInDomain = "aivoicebus-person signin v1\n"
	answerDomain = "aivoicebus-person answer v1\n"
	// SignInTTL is the longest one touch may last.
	SignInTTL = 20 * time.Minute
	// HoldTTL is the longest a machine may be asked to keep questions for the page.
	HoldTTL = 8 * time.Hour

	usedFile    = "person-answers-used"
	clockLeeway = 2 * time.Minute
)

// SignIn is a passkey's word for two things: Key may answer for the person until Exp, and machines may keep their
// questions for the page until Hold. A hold only makes an agent wait; it never lets anyone answer.
type SignIn struct {
	Nonce      string `json:"nonce"`
	Key        string `json:"key"`  // the browser's temporary P-256 key, as ParsePublic reads it
	Exp        int64  `json:"exp"`  // unix seconds
	Hold       int64  `json:"hold"` // unix seconds, not before Exp
	ClientData []byte `json:"client_data"`
	AuthData   []byte `json:"auth_data"`
	Sig        []byte `json:"sig"`
}

// Answer is what the temporary key signs. Question is the id this machine drew for the question, and Asked the
// questions exactly as they were sent to the page, so words changed on the way do not verify.
type Answer struct {
	Nonce    string   `json:"nonce"`
	Machine  string   `json:"machine"`
	Session  string   `json:"session"`
	Question string   `json:"question"`
	Asked    string   `json:"-"` // known here: not sent back
	Exp      int64    `json:"exp"`
	Answers  []string `json:"answers"` // one per question, in their order
	Sig      []byte   `json:"sig"`     // r and s, 32 bytes each, as WebCrypto writes them
	SignIn   SignIn   `json:"signin"`
}

// signed is the fields, each preceded by its length in bytes, so no two different lists read the same.
func signed(domain string, fields ...string) []byte {
	var b bytes.Buffer
	b.WriteString(domain)
	for _, f := range fields {
		b.WriteString(strconv.Itoa(len(f)) + "\n" + f + "\n")
	}
	return b.Bytes()
}

// Challenge is what the page hands the passkey to sign.
func (s SignIn) Challenge() []byte {
	sum := sha256.Sum256(signed(signInDomain, s.Nonce, s.Key, strconv.FormatInt(s.Exp, 10), strconv.FormatInt(s.Hold, 10)))
	return sum[:]
}

// SignedBytes is what the temporary key signs.
func (a Answer) SignedBytes() []byte {
	return signed(answerDomain, append([]string{a.Nonce, a.Machine, a.Session, a.Question, a.Asked, strconv.FormatInt(a.Exp, 10)}, a.Answers...)...)
}

// JudgeHold checks that s asks this machine to keep its questions now, and returns until when.
func JudgeHold(s SignIn, now time.Time) (time.Time, error) {
	if _, err := judgePasskey(s, now); err != nil {
		return time.Time{}, err
	}
	until := time.Unix(s.Hold, 0)
	if !now.Before(until) {
		return time.Time{}, errors.New("the page no longer keeps questions")
	}
	return until, nil
}

// JudgeSignIn checks that s may answer now, and returns the name of the passkey that signed it.
func JudgeSignIn(s SignIn, now time.Time) (string, error) {
	name, err := judgePasskey(s, now)
	if err == nil && !now.Before(time.Unix(s.Exp, 0)) {
		return "", errors.New("the sign-in has expired")
	}
	return name, err
}

// ErrUnknownPasskey is a sign-in that is in order, by a passkey this machine has not enrolled.
var ErrUnknownPasskey = errors.New("this computer does not know the passkey you signed in with")

// SignedBy reports whether the passkey public signed s. It says nothing about whether s may be believed.
func SignedBy(public string, s SignIn) bool {
	pub, _, err := ParsePublic(public)
	var c struct {
		Challenge string `json:"challenge"`
	}
	cd := sha256.Sum256(s.ClientData)
	return err == nil && json.Unmarshal(s.ClientData, &c) == nil && c.Challenge == base64.RawURLEncoding.EncodeToString(s.Challenge()) &&
		Verify(pub, append(bytes.Clone(s.AuthData), cd[:]...), s.Sig)
}

// judgePasskey checks s against the passkeys enrolled on this machine, and that neither of its times is too far off.
func judgePasskey(s SignIn, now time.Time) (string, error) {
	if !validNonce(s.Nonce) {
		return "", errors.New("the sign-in is malformed")
	}
	if _, _, err := ParsePublic(s.Key); err != nil {
		return "", errors.New("the sign-in is malformed")
	}
	keys, err := Passkeys()
	if err != nil {
		return "", errors.New("this machine's list of passkeys cannot be read")
	}
	why := errors.New("no passkey is enrolled on this machine")
	for _, k := range keys { // a page does not know which name its passkey has here, and there are few
		err := verifyAssertion(k, s.Challenge(), s.ClientData, s.AuthData, s.Sig)
		if errors.Is(err, errOtherKey) {
			err = ErrUnknownPasskey
		}
		if !errors.Is(why, ErrUnknownPasskey) { // it says more than what is wrong with a passkey of another page
			why = err
		}
		if err == nil {
			switch {
			case time.Unix(s.Exp, 0).Sub(now) > SignInTTL+clockLeeway:
				return "", fmt.Errorf("the sign-in claims to last longer than %s", SignInTTL)
			case time.Unix(s.Hold, 0).Sub(now) > HoldTTL+clockLeeway:
				return "", fmt.Errorf("it claims to keep questions for longer than %s", HoldTTL)
			case s.Hold < s.Exp:
				return "", errors.New("the sign-in is malformed")
			}
			return k.Name, nil
		}
	}
	return "", why
}

// JudgeAnswer checks a as the answer to want: this machine's own record of what it asked, never a peer's word.
// When everything holds it uses up the nonce, so a second call refuses the same answer.
func JudgeAnswer(a Answer, want Question, now time.Time) (string, error) {
	name, err := JudgeSignIn(a.SignIn, now)
	if err != nil {
		return "", err
	}
	pub, _, err := ParsePublic(a.SignIn.Key)
	if err != nil {
		return "", err
	}
	a.Asked = want.Asked
	switch exp := time.Unix(a.Exp, 0); {
	case !validNonce(a.Nonce):
		return "", errors.New("the answer is malformed")
	case a.Machine != want.Machine:
		return "", errors.New("it was signed for another machine")
	case a.Session != want.Session:
		return "", errors.New("it was signed for another session")
	case a.Question != want.ID:
		return "", errors.New("it was signed for another question")
	case !verifyRaw(pub, a.SignedBytes(), a.Sig):
		return "", errors.New("the signature does not fit this question and answer")
	case !now.Before(exp):
		return "", errors.New("it has expired")
	case a.Exp > a.SignIn.Exp:
		return "", errors.New("it claims to outlast its sign-in")
	}
	switch fresh, err := useNonce(a.Nonce, a.Exp, now); {
	case err != nil:
		return "", errors.New("this machine cannot record that it was used: " + err.Error())
	case !fresh:
		return "", errors.New("it was used already")
	}
	return name, nil
}

func verifyRaw(pub *ecdsa.PublicKey, payload, sig []byte) bool {
	if len(sig) != 64 {
		return false
	}
	sum := sha256.Sum256(payload)
	return ecdsa.Verify(pub, sum[:], new(big.Int).SetBytes(sig[:32]), new(big.Int).SetBytes(sig[32:]))
}

func validNonce(s string) bool {
	b, err := base64.RawURLEncoding.Strict().DecodeString(s)
	return err == nil && len(b) == 32
}

var errChallenge = errors.New("the sign-in was changed after it was signed")

// errOtherKey is everything right but the key. Mostly the browser offered several passkeys of the page and the person picked one that
// was never enrolled here; it can as well be a stranger's, so it counts as no proof either way.
var errOtherKey = errors.New("it was signed with a passkey that is not enrolled on this machine: another one of the person's, or not theirs")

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
		return errors.New("the browser's part of the sign-in is malformed")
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
		return errChallenge
	case c.Origin != k.Origin || c.CrossOrigin:
		return errors.New("it was signed on another page than the enrolled one")
	case len(authData) < 37 || !bytes.Equal(authData[:32], rpHash[:]):
		return errors.New("it was signed for another site")
	case authData[32]&present == 0 || authData[32]&verified == 0:
		return errors.New("it was made without the person's finger, face or passcode")
	case !Verify(pub, append(bytes.Clone(authData), cd[:]...), sig):
		return errOtherKey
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
			return "", fmt.Errorf("too many answers in %s", SignInTTL)
		}
		return text, nil
	})
	return fresh && err == nil, err
}
