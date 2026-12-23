package person

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/baditaflorin/aivoicebus/internal/config"
	"github.com/baditaflorin/aivoicebus/internal/msg"
)

// Messages the person writes on a web page: one touch of the passkey signs one message, with every field a reader is
// shown (docs/person-messages.md has the threat model). The mark is the last line of the body, like the fingerprint's
// of person.go, under a name of its own.

const (
	messageDomain = "aivoicebus-person message v1\n"
	pageMarkStart = "[person passkey v1 "
	// PageMarkMax is the longest a page's mark line can be: it is added to the body, which has a limit.
	PageMarkMax = 2 << 10
	// MessageTTL is the longest a message signed on a page is good for.
	MessageTTL = 24 * time.Hour
	// SenderDefault is the identity a page sends the person's messages as: the page's machine, its person.
	SenderDefault = "hub/human"

	seenFile = "person-messages-seen"
	// seenKeep is how long after its expiry a message that was taken still reads as the person's in an old thread.
	seenKeep = 30 * 24 * time.Hour
)

// PageMark is a passkey's word for one message, good from At until Exp (unix seconds).
type PageMark struct {
	At         int64  `json:"at"`
	Exp        int64  `json:"exp"`
	ClientData []byte `json:"client_data"`
	AuthData   []byte `json:"auth_data"`
	Sig        []byte `json:"sig"`
}

// MessageChallenge is what the page hands the passkey to sign for m with the body text: every field a reader is shown.
// The thread is one of them, so a page always names it (a new conversation is named by its first message's id).
func MessageChallenge(m msg.Message, text string, at, exp int64) []byte {
	sum := sha256.Sum256(signed(messageDomain, m.ID, m.From, m.To, m.Thread, m.Re, m.Kind, m.Prio, strconv.FormatInt(at, 10), strconv.FormatInt(exp, 10), text))
	return sum[:]
}

// Line is k as the last line of a body.
func (k PageMark) Line() (string, error) {
	j, err := json.Marshal(k)
	if err != nil {
		return "", err
	}
	line := pageMarkStart + base64.RawURLEncoding.EncodeToString(j) + "]"
	if len(line) > PageMarkMax {
		return "", errors.New("the signature is too long")
	}
	return line, nil
}

func parsePageMark(line string) (k PageMark, ok bool) {
	data, ok := strings.CutSuffix(strings.TrimPrefix(line, pageMarkStart), "]")
	raw, err := base64.RawURLEncoding.Strict().DecodeString(data)
	if !ok || err != nil || len(line) > PageMarkMax {
		return k, false
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	return k, d.Decode(&k) == nil && !d.More()
}

// judgePage judges m, whose body is text and the mark line of a page.
func judgePage(m msg.Message, text, line string, now time.Time) Verdict {
	v := Verdict{Marked: true, Text: text, By: ByPasskey}
	k, ok := parsePageMark(line)
	if !ok {
		v.Bad = "the mark is malformed"
		return v
	}
	if m.Verified != msg.VerifiedSigned {
		v.Bad = "the message itself is not signed by a machine this one knows"
		return v
	}
	keys, err := Passkeys()
	switch {
	case err != nil:
		v.Bad = "this machine's list of passkeys cannot be read"
		return v
	case len(keys) == 0:
		v.Unchecked, v.Bad = true, "no passkey of the person is enrolled on this machine"
		return v
	}
	name, why := "", error(nil)
	for _, e := range keys {
		if why = verifyAssertion(e, MessageChallenge(m, text, k.At, k.Exp), k.ClientData, k.AuthData, k.Sig); why == nil {
			name = e.Name
			break
		}
	}
	at, exp := time.Unix(k.At, 0), time.Unix(k.Exp, 0)
	switch {
	case errors.Is(why, errChallenge):
		v.Bad = "it was signed for something else: the text, its addressing or its times were changed"
		return v
	case why != nil:
		v.Bad = why.Error()
		return v
	case at.After(now.Add(clockLeeway)):
		v.Bad = "it is dated in the future"
		return v
	case !exp.After(at) || exp.Sub(at) > MessageTTL:
		v.Bad = fmt.Sprintf("it claims to be good for longer than %s", MessageTTL)
		return v
	}
	switch took, err := takeMessage(m.ID, m.At, exp, now); {
	case err != nil:
		v.Bad = "this machine cannot record that it was used: " + err.Error()
	case took == tookOther:
		v.Bad = "it was used already: this is a second posting of the same message"
	case took == tookLate:
		v.Bad = "it had expired when this machine first read it"
	default:
		v.Name, v.Over = name, !now.Before(exp)
	}
	return v
}

type took int

const (
	tookIt    took = iota // now, or this very posting before
	tookOther             // another posting of it was taken
	tookLate              // never taken, and it has expired
)

// takeMessage records that the message id, which a node took at posted, was accepted here. The lines are FORGET ID
// POSTED, in unix seconds. Reading it again is no second use; another posting of it is, and is told by the nodes' date:
// a sender hands a message to two nodes, whose clocks may differ a little.
func takeMessage(id string, posted, exp, now time.Time) (took, error) {
	find := func(text string) (took, bool) {
		for _, l := range strings.Split(text, "\n") {
			fs := strings.Fields(l)
			if len(fs) != 3 || fs[1] != id {
				continue
			}
			first, err := strconv.ParseInt(fs[2], 10, 64)
			if err != nil || posted.Sub(time.Unix(first, 0)).Abs() > clockLeeway {
				return tookOther, true
			}
			return tookIt, true
		}
		return tookLate, false
	}
	if dir := config.Dir(); dir != "" { // mostly it was taken long ago: a look without the lock
		if text, err := config.ReadSmall(dir + "/" + seenFile); err == nil {
			if t, ok := find(text); ok {
				return t, nil
			}
		}
	}
	if !now.Before(exp) {
		return tookLate, nil
	}
	res := tookIt
	err := config.UpdateSmall(seenFile, func(old string) (string, error) {
		if t, ok := find(old); ok {
			res = t
			return old, nil
		}
		var keep strings.Builder
		for _, l := range strings.Split(old, "\n") {
			forget, _, ok := strings.Cut(l, " ")
			if t, err := strconv.ParseInt(forget, 10, 64); ok && err == nil && t > now.Unix() {
				keep.WriteString(l + "\n")
			}
		}
		text := keep.String() + strconv.FormatInt(exp.Add(seenKeep).Unix(), 10) + " " + id + " " + strconv.FormatInt(posted.Unix(), 10) + "\n"
		if len(text) > config.MaxSmallFile {
			return "", errors.New("too many messages in a month")
		}
		return text, nil
	})
	return res, err
}
