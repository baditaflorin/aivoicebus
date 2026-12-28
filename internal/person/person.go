// Package person is the person's own mark on a message: a signature made with a key that lives in
// the Mac's Secure Enclave and is released only by the person's fingerprint, one touch per message.
//
// Why it exists. Every session on a machine signs with the machine's key, a plain file, so a
// signature says "this Mac sent it", never "the person was there": a prompt-injected agent, or
// anything else running as the user, signs as well as the person does. A person mark is the one
// thing it cannot make: the Secure Enclave key cannot be copied off the Mac and signs only after a
// touch on the sensor, and the macOS dialog shows the text being sent.
//
// How it travels. The mark is the last line of the body, `[person v1 KID AT SIG]`, so it crosses
// every node and every older client unchanged (an older reader sees an odd last line, never a
// wrong verdict). The machine signature covers it with the rest of the body. KID names the signing
// key (the first 8 bytes of the SHA-256 of its public key), AT is the unix time it was made, and SIG is the
// ECDSA P-256 signature over Payload: the message's id, sender, target, reply-to, kind, priority and
// text, so it is good for this message alone and cannot be moved onto another.
//
// How it is judged. A reader holds a short list of the person's public keys (`person trust`, typed
// by the person on that machine, never learnt from the bus). Judge accepts a mark only when the
// message itself verified as signed by its machine and the mark verifies against an enrolled key.
// Anything else that wears a mark is reported as such and shown without one.
package person

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/baditaflorin/aivoicebus/internal/msg"
)

const (
	domain    = "aivoicebus-person-v1\n"
	markStart = "[person v1 "
	// MarkMax is the longest a mark line can be: it is added to the body, which has a limit.
	MarkMax = 200
)

// KeyID is the short name of a public key (the 65-byte uncompressed P-256 point): 16 hex digits.
func KeyID(pub []byte) string {
	sum := sha256.Sum256(pub)
	return hex.EncodeToString(sum[:8])
}

// Fingerprint is KeyID as a person compares it, in groups: 1a2b-3c4d-5e6f-7a8b.
func Fingerprint(pub []byte) string {
	id := KeyID(pub)
	return id[0:4] + "-" + id[4:8] + "-" + id[8:12] + "-" + id[12:16]
}

// Payload is what the person's key signs for a message: everything the sender decides and no node
// changes (the thread is filled in by a node and the title by the client, so neither is in it).
func Payload(m msg.Message, text string, at int64) []byte {
	var b strings.Builder
	b.WriteString(domain)
	for _, f := range []string{m.ID, m.From, m.To, m.Re, m.Kind, m.Prio, strconv.FormatInt(at, 10), strconv.Itoa(len(text))} {
		b.WriteString(f)
		b.WriteByte('\n')
	}
	b.WriteString(text)
	return []byte(b.String())
}

// Mark is the last line of a body that carries the person's signature.
func Mark(kid string, at int64, sig []byte) string {
	return markStart + kid + " " + strconv.FormatInt(at, 10) + " " + base64.StdEncoding.EncodeToString(sig) + "]"
}

// Attach is body with its mark: the text, a newline, the mark line.
func Attach(text, mark string) string { return text + "\n" + mark }

// Split separates a body into its text and its mark line. ok is false for a body that does not end in
// something that starts like a mark. Only the last line is looked at, so a body that quotes a mark
// in the middle of its words is just text.
func Split(body string) (text, line string, ok bool) { return splitLast(body, markStart) }

func splitLast(body, start string) (text, line string, ok bool) {
	trimmed := strings.TrimRight(body, " \t\r\n")
	i := strings.LastIndex(trimmed, "\n")
	last := trimmed[i+1:]
	if i < 0 || !strings.HasPrefix(last, start) {
		return body, "", false
	}
	return trimmed[:i], last, true
}

type fields struct {
	kid string
	at  int64
	sig []byte
}

func parseMark(line string) (fields, bool) {
	if len(line) > MarkMax || !strings.HasSuffix(line, "]") {
		return fields{}, false
	}
	parts := strings.Split(strings.TrimSuffix(strings.TrimPrefix(line, markStart), "]"), " ")
	if len(parts) != 3 || len(parts[0]) != 16 {
		return fields{}, false
	}
	if _, err := hex.DecodeString(parts[0]); err != nil || strings.ToLower(parts[0]) != parts[0] {
		return fields{}, false
	}
	at, err := strconv.ParseInt(parts[1], 10, 64)
	if err != nil || at <= 0 {
		return fields{}, false
	}
	sig, err := base64.StdEncoding.DecodeString(parts[2])
	if err != nil || len(sig) == 0 || len(sig) > 80 {
		return fields{}, false
	}
	return fields{kid: parts[0], at: at, sig: sig}, true
}

// ParsePublic reads a public key from its base64 form (the 65-byte uncompressed P-256 point).
func ParsePublic(b64 string) (*ecdsa.PublicKey, []byte, error) {
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(b64))
	if err != nil {
		return nil, nil, errors.New("not base64")
	}
	pub, err := ecdsa.ParseUncompressedPublicKey(elliptic.P256(), raw)
	if err != nil {
		return nil, nil, errors.New("not a P-256 public key")
	}
	return pub, raw, nil
}

// Verify reports whether sig (ASN.1 DER) is pub's signature over payload.
func Verify(pub *ecdsa.PublicKey, payload, sig []byte) bool {
	sum := sha256.Sum256(payload)
	return ecdsa.VerifyASN1(pub, sum[:], sig)
}

// Verdict is what Judge found on one message.
type Verdict struct {
	Marked bool   // the body ended in a person mark (valid or not)
	Text   string // the body without the mark line (the whole body when Marked is false)
	Name   string // the enrolled key that signed it, when the mark is valid
	Bad    string // why a mark that is there was not accepted
	By     string // what signed: ByFingerprint or ByPasskey
	// Over: it was the person's word and was taken in time, and its time has ended.
	Over bool
	// Unchecked: this machine has nothing to check the mark with, so Bad is no sign of a forgery.
	Unchecked bool
	// At is when a valid fingerprint mark was made (it is under the signature).
	At time.Time
}

// What a mark was made with (Verdict.By).
const (
	ByFingerprint = "fingerprint" // `aivoicebus say`: the Mac's dialog showed the words
	ByPasskey     = "passkey"     // the person's web page
)

// now is the clock marks are judged by; tests replace it.
var now = time.Now

// Judge looks for a person mark on m, as read by this machine: m.Verified is what the machine
// signature found. The mark is accepted only when that was VerifiedSigned and the mark verifies
// against a key the person enrolled here.
func Judge(m msg.Message) Verdict {
	if m.Retracted != nil || msg.IsSystemSender(m.From) {
		return Verdict{Text: m.Body}
	}
	if text, line, ok := splitLast(m.Body, pageMarkStart); ok {
		return judgePage(m, text, line, now())
	}
	text, line, ok := Split(m.Body)
	if !ok {
		return Verdict{Text: m.Body}
	}
	v := Verdict{Marked: true, Text: text, By: ByFingerprint}
	f, ok := parseMark(line)
	switch {
	case !ok:
		v.Bad = "the mark is malformed"
		return v
	case m.Verified != msg.VerifiedSigned:
		v.Bad = "the message itself is not signed by a machine this one knows"
		return v
	}
	keys, err := Trusted()
	if err != nil {
		v.Bad = "this machine's list of the person's keys cannot be read"
		return v
	}
	for _, k := range keys {
		if k.ID != f.kid {
			continue
		}
		pub, _, err := ParsePublic(k.Public)
		if err != nil || !Verify(pub, Payload(m, text, f.at), f.sig) {
			v.Bad = "the signature does not verify: the text or its addressing was changed, or it is not from that key"
			return v
		}
		v.Name, v.At = k.Name, time.Unix(f.at, 0).UTC()
		return v
	}
	v.Bad = "the key " + f.kid + " is not one the person enrolled on this machine (`aivoicebus person list`)"
	return v
}

// RuleReader reads standing rules (msg/rule.go) for a reader that believes keys (base64 public keys):
// the rule of a message that ends in a fingerprint mark one of them made over it. It is what a node can
// say of a mark, and nothing of the machine that sent the message: the reader judges that itself (Judge).
func RuleReader(keys []string) func(msg.Message) (msg.Rule, bool) {
	pubs := map[string]*ecdsa.PublicKey{}
	for _, k := range keys[:min(len(keys), maxReaderKeys)] {
		if pub, raw, err := ParsePublic(k); err == nil {
			pubs[KeyID(raw)] = pub
		}
	}
	return func(m msg.Message) (msg.Rule, bool) {
		text, line, ok := Split(m.Body)
		if !ok {
			return msg.Rule{}, false
		}
		f, ok := parseMark(line)
		if !ok || pubs[f.kid] == nil || !Verify(pubs[f.kid], Payload(m, text, f.at), f.sig) {
			return msg.Rule{}, false
		}
		m.Body = text
		return msg.ParseRule(m, time.Unix(f.at, 0).UTC())
	}
}

// maxReaderKeys bounds the keys one read may name; a person has a few Macs.
const maxReaderKeys = 32

// ValidName reports whether s is a name for an enrolled key: letters, digits and . _ -, up to 40.
func ValidName(s string) bool {
	if s == "" || len(s) > 40 {
		return false
	}
	for _, r := range s {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '.' || r == '_' || r == '-') {
			return false
		}
	}
	return true
}

// Reason is the line the macOS dialog shows above the sensor: where the text goes and its start, on one
// line. The dialog is the person's last look at what is being signed, so it says the words, not a title.
func Reason(to, text string) string {
	one := strings.Join(strings.Fields(text), " ")
	r := []rune(one)
	if len(r) > msg.DialogRunes {
		one = string(r[:msg.DialogRunes]) + "…"
	}
	return fmt.Sprintf("send to %s: %s", to, one)
}
