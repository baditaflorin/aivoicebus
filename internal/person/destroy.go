package person

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/baditaflorin/aivoicebus/internal/config"
)

// Answers to questions about something destructive, given away from the computer that asks
// (docs/passkey-destructive-answers.md). A sign-in or a hold counts for nothing here: the person's finger signs each
// answer itself, either a passkey on the web page or the fingerprint key of another of their Macs. It is off until the
// person turns it on, on the asking machine, for one passkey or key.

const (
	destroyPasskeyDomain = "aivoicebus-person destroy passkey v1\n"
	destroyKeyDomain     = "aivoicebus-person destroy key v1\n"
	// TouchTTL is how long one touched answer is good for.
	TouchTTL = 2 * time.Minute

	destroyersFile = "person-destructive"
)

// What may sign a touched answer (Destroyer.Way, Question.By).
const (
	TouchPasskey = "passkey" // on the web page: its dialog shows no words
	TouchKey     = "key"     // `aivoicebus person answer` on a Mac of the person's: its dialog shows the words
)

// onlyHere finds what stays at its computer even with a touch: secrets and who may get in. An answer that widens access
// could widen what answers can do. KeptBy holds it against a sign-in on the page too.
var onlyHere = regexp.MustCompile(`(?i)(?:^|[^\p{L}])(?:` + strings.Join([]string{
	// secrets and keys
	`passkey`, `password`, `passphrase`, `parol`, `secret`, `token`, `credential`,
	`keys?` + wordEnd, `(?:api|ssh|private|signing|deploy)[\s_-]?keys?`, `key[\s_-]?(?:chain|ring|store|pair)`,
	`chei(?:e|a|i|le|lor|ii|ei)?` + wordEnd,
	// who may get in, and as whom
	`access`, `acces`, `permission`, `permisiun`, `perms` + wordEnd, `permit`, `drepturi`, `grant`, `authori[sz]`, `autoriz`,
	`authentic`, `autentific`, `privileg`, `sudo`, `root`, `admin`, `(?:un|dis|mis)?trust(?:s|ed|ing)?` + wordEnd,
	`(?:log|sign)[\s-]?ins?` + wordEnd, `(?:logon|log-on|sign-?on)s?` + wordEnd, `(?:logged|signed)[\s-](?:in|on)` + wordEnd,
	`2fa`, `mfa`, `chmod`, `chown`,
	// what guards it
	`firewall`, `iptables`, `nftables`, `ufw`, `make public`, `expos`, `disabl`, `dezactiv`, `bypass`, `guard`,
	`hooks?` + wordEnd, `(?:pre|post)[\s_-]?tool[\s_-]?use`, `person-destructive`,
}, "|") + `)`)

// wordEnd ends a word of the list that would else be found inside an ordinary one ("keyboard", "log info").
const wordEnd = `(?:$|[^\p{L}])`

// OnlyHere is the word that keeps text at its computer even with a touch, "" when a touched answer may decide it.
func OnlyHere(text string) string {
	return wordAt(onlyHere, harmless.ReplaceAllString(text, "${1} ${2}"))
}

// LaptopMailbox is where a machine leaves a question for `aivoicebus person answer` on host.
func LaptopMailbox(host string) string { return host + "/person" }

// Touched is one answer to one question, signed by the person's finger. Like Answer it names this question only, and the
// machine that asked fills in the words from its own record.
type Touched struct {
	Nonce    string   `json:"nonce"`
	Machine  string   `json:"machine"`
	Session  string   `json:"session"`
	Question string   `json:"question"`
	Exp      int64    `json:"exp"` // unix seconds, at most TouchTTL after the touch
	Answers  []string `json:"answers"`
	// A passkey's assertion over Challenge, or, with KeyID, a fingerprint key's signature over SignedBytes.
	ClientData []byte `json:"client_data,omitempty"`
	AuthData   []byte `json:"auth_data,omitempty"`
	KeyID      string `json:"key_id,omitempty"`
	Sig        []byte `json:"sig"`
}

func (t Touched) fields(domain, asked string) []byte {
	return signed(domain, append([]string{t.Nonce, t.Machine, t.Session, t.Question, asked, strconv.FormatInt(t.Exp, 10)}, t.Answers...)...)
}

// Challenge is what the page hands the passkey to sign, for the question asked.
func (t Touched) Challenge(asked string) []byte {
	sum := sha256.Sum256(t.fields(destroyPasskeyDomain, asked))
	return sum[:]
}

// SignedBytes is what a fingerprint key signs, for the question asked.
func (t Touched) SignedBytes(asked string) []byte { return t.fields(destroyKeyDomain, asked) }

// Destroyer is one passkey or fingerprint key the person let approve destructive answers on this machine.
type Destroyer struct {
	Way   string // TouchPasskey or TouchKey
	Name  string // as it is enrolled here
	ID    string // its key id: another key enrolled under the same name later gets nothing
	Host  string // of a TouchKey: the Mac, by its mesh name, that questions are sent to
	Added string
}

func parseDestroyers(text string) (out []Destroyer) {
	for _, l := range strings.Split(text, "\n") {
		if fs := strings.Fields(l); len(fs) == 5 && (fs[0] == TouchPasskey || fs[0] == TouchKey) {
			out = append(out, Destroyer{Way: fs[0], Name: fs[1], ID: fs[2], Host: fs[3], Added: fs[4]})
		}
	}
	return out
}

// publicOf is the passkey or key d names, when it is still enrolled here.
func publicOf(d Destroyer, passkeys []Passkey, keys []Key) (Passkey, bool) {
	if d.Way == TouchPasskey {
		for _, k := range passkeys {
			if k.Name == d.Name && k.ID == d.ID {
				return k, true
			}
		}
		return Passkey{}, false
	}
	for _, k := range keys {
		if k.Name == d.Name && k.ID == d.ID {
			return Passkey{Key: k}, true
		}
	}
	return Passkey{}, false
}

// Destroyers are the ones allowed here whose passkey or key is still enrolled.
func Destroyers() ([]Destroyer, error) {
	dir := config.Dir()
	if dir == "" {
		return nil, errors.New("no home directory")
	}
	text, err := config.ReadSmall(dir + "/" + destroyersFile)
	if err != nil {
		return nil, err
	}
	passkeys, err := Passkeys()
	if err != nil {
		return nil, err
	}
	keys, err := Trusted()
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(parseDestroyers(text), func(d Destroyer) bool {
		_, ok := publicOf(d, passkeys, keys)
		return !ok
	}), nil
}

// TouchWays are how a touched answer may be signed here, and the Macs to send such a question to.
func TouchWays() (ways, hosts []string) {
	ds, err := Destroyers()
	if err != nil {
		return nil, nil
	}
	for _, d := range ds {
		if !slices.Contains(ways, d.Way) {
			ways = append(ways, d.Way)
		}
		if d.Way == TouchKey && !slices.Contains(hosts, d.Host) {
			hosts = append(hosts, d.Host)
		}
	}
	return ways, hosts
}

func editDestroyers(way, name string, add *Destroyer) (found bool, err error) {
	err = config.UpdateSmall(destroyersFile, func(old string) (string, error) {
		var keep strings.Builder
		for _, d := range parseDestroyers(old) {
			if d.Way == way && d.Name == name {
				found = true
				continue
			}
			keep.WriteString(strings.Join([]string{d.Way, d.Name, d.ID, d.Host, d.Added}, " ") + "\n")
		}
		if add != nil {
			keep.WriteString(strings.Join([]string{add.Way, add.Name, add.ID, add.Host, add.Added}, " ") + "\n")
		}
		return keep.String(), nil
	})
	return found, err
}

// AllowDestroyer lets d approve destructive answers here. Only a command the person runs at a terminal calls it.
func AllowDestroyer(d Destroyer) error {
	if d.Host == "" {
		d.Host = "-"
	}
	if !ValidName(d.Name) || d.Host != "-" && !ValidName(d.Host) {
		return errors.New("a name is letters, digits and . _ - only, up to 40")
	}
	d.Added = time.Now().UTC().Format("2006-01-02")
	_, err := editDestroyers(d.Way, d.Name, &d)
	return err
}

// DisallowDestroyer takes that back, and reports whether it was so.
func DisallowDestroyer(way, name string) (bool, error) { return editDestroyers(way, name, nil) }

// JudgeTouched checks t as the answer to want, this machine's own record of what it asked, and returns who signed.
// When everything holds it uses up the nonce.
func JudgeTouched(t Touched, want Question, now time.Time) (string, error) {
	switch exp := time.Unix(t.Exp, 0); {
	case !validNonce(t.Nonce):
		return "", errors.New("the answer is malformed")
	case t.Machine != want.Machine:
		return "", errors.New("it was signed for another machine")
	case t.Session != want.Session:
		return "", errors.New("it was signed for another session")
	case t.Question != want.ID:
		return "", errors.New("it was signed for another question")
	case !now.Before(exp):
		return "", errors.New("it has expired")
	case exp.Sub(now) > TouchTTL+clockLeeway:
		return "", fmt.Errorf("it claims to be good for longer than %s", TouchTTL)
	}
	allowed, err := Destroyers()
	if err != nil {
		return "", errors.New("this machine's list of who may approve this cannot be read")
	}
	passkeys, err := Passkeys()
	if err != nil {
		return "", errors.New("this machine's list of passkeys cannot be read")
	}
	keys, err := Trusted()
	if err != nil {
		return "", errors.New("this machine's list of the person's keys cannot be read")
	}
	for _, d := range allowed {
		k, ok := publicOf(d, passkeys, keys)
		switch {
		case !ok:
			continue
		case d.Way == TouchKey && t.KeyID == d.ID:
			pub, _, err := ParsePublic(k.Public)
			if err != nil || !Verify(pub, t.SignedBytes(want.Asked), t.Sig) {
				continue
			}
		case d.Way == TouchPasskey && t.KeyID == "":
			if verifyAssertion(k, t.Challenge(want.Asked), t.ClientData, t.AuthData, t.Sig) != nil {
				continue
			}
		default:
			continue
		}
		switch fresh, err := useNonce(t.Nonce, t.Exp, now); {
		case err != nil:
			return "", errors.New("this machine cannot record that it was used: " + err.Error())
		case !fresh:
			return "", errors.New("it was used already")
		}
		return d.Name, nil
	}
	return "", errors.New("the signature does not fit this question and answer, or what made it may not approve this on this computer")
}
