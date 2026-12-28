package person

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/baditaflorin/aivoicebus/internal/msg"
)

// What an agent's hook and a page say to each other, as the bodies of ordinary messages. Nothing here names an
// agent product: an adapter turns its agent's question into a Question and an Answer back into what the agent reads.

// PageDefault is the identity a page answers under.
const PageDefault = "hub/answers"

// WireTTL is how long a message between a hook and a page matters: what nobody read by then is of no use to anybody.
const WireTTL = time.Hour

// What a page says of itself, so that a hook need not ask it with a message: it declares these labels under
// PageReader, and the nodes pass them on in their rosters. No message is written for it.
const (
	LabelPage = "page" // an id of the relay, a new one when it forgot what it had kept
	LabelHold = "hold" // unix seconds until when questions are kept for the person, "0" when they are not
	LabelHere = "here" // "1" while the person is signed in on the page or looks at it, else "0"
)

// PageReader is the identity page declares those under. It is a join probe's (msg.IsProbe): no session, offered no task.
func PageReader(page string) string { return msg.HostOf(page) + "/" + msg.ProbeReaderAgent }

// HoldRef names a sign-in in the Re of a question, so that a page that has the same one need not send it again.
func HoldRef(s SignIn) string {
	sum := sha256.Sum256([]byte(s.Nonce))
	return "hold." + hex.EncodeToString(sum[:8])
}

// The kinds of a Wire body.
const (
	WireAsk     = "ask"     // hook to page: Question
	WireHeld    = "held"    // hook to page: Held, is a hold on (and is this question still kept)?
	WireSignIn  = "signin"  // page to hook: SignIn, whose hold is on
	WireAnswer  = "answer"  // page to hook: Answer
	WireRelease = "release" // page to hook: ask in the app instead
	WireOutcome = "outcome" // hook to page: Outcome
	WireEnded   = "ended"   // listener to page: Ended
	WireUnknown = "unknown" // hook or listener to page: Unknown
	WireTouched = "touched" // page or `person answer` to hook: Touched
)

// Ask is one question with its options, as the page draws it.
type Ask struct {
	Question string   `json:"question"`
	Header   string   `json:"header,omitempty"`
	Multi    bool     `json:"multi,omitempty"`
	Options  []Option `json:"options,omitempty"`
}

// Option is one answer offered.
type Option struct {
	Label       string `json:"label"`
	Description string `json:"description,omitempty"`
}

// Question is what a session waits for.
type Question struct {
	ID      string    `json:"id"`      // random: an answer to an earlier question never fits a later one
	Machine string    `json:"machine"` // the machine's name on the mesh
	Session string    `json:"session"` // the agent's full session id
	Agent   string    `json:"agent"`   // the product, for the page only
	Title   string    `json:"title,omitempty"`
	Asked   string    `json:"asked"` // []Ask as JSON: the page signs this very text
	At      time.Time `json:"at"`
	// AppOnly is the word that keeps the question in its agent's app (KeptBy). Such a question is only shown on the page,
	// so that the person knows where it waits: nothing listens for an answer. A relay that does not know the field
	// refuses the whole message, so an older one never offers it as answerable.
	AppOnly string `json:"app_only,omitempty"`
	// Touch is the word that makes an answer need a touch of its own (Touched): the question is about something
	// destructive, and this machine takes such answers. By says what may sign one (TouchPasskey, TouchKey).
	Touch string   `json:"touch,omitempty"`
	By    []string `json:"by,omitempty"`
}

// QuestionBox is the inbox a machine asks a question from and hears its answer in: whoever holds a question checks
// its sender against it. "" for an id too short to be one.
func QuestionBox(machine, id string) string {
	if len(id) < 12 {
		return ""
	}
	return machine + "/question." + id[:12]
}

// Held asks the page whether it keeps questions; ID names the question the hook waits with, "" when it only wants to know.
type Held struct {
	ID string `json:"id"`
}

// Ended is a question a session ended its turn with. Nothing waits for its answer, and no hold is needed to offer it.
type Ended struct {
	Question
	Asleep bool `json:"asleep,omitempty"` // its agent does not run now: an answer is kept until it does
}

// Unknown says that this machine takes no answers of the person who signed in, so that the page can tell them. It asks
// for nothing and carries nothing of any question. The zero value takes it back: a passkey was enrolled.
type Unknown struct {
	Nonce string `json:"nonce,omitempty"` // of the sign-in whose passkey is not enrolled here
	None  bool   `json:"none,omitempty"`  // no passkey at all is
}

// Outcome is what became of a question.
type Outcome struct {
	ID    string `json:"id,omitempty"` // the question, for an Ended one: they share an inbox
	State string `json:"state"`
	Why   string `json:"why,omitempty"`
}

// The states of an Outcome.
const (
	Delivered = "delivered"
	Refused   = "refused"
	Closed    = "closed" // the hook waits no more: the agent's own app asks, or the session went on

	// Of an Ended question only, on the way to one of the above.
	Kept   = "kept"   // checked, and kept until the session runs again
	Waking = "waking" // the session was woken and is to ask its question again
)

const wireStart = msg.PageWirePrefix

// Wire is v as a message body.
func Wire(kind string, v any) (string, error) {
	j, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	return wireStart + kind + " " + base64.RawURLEncoding.EncodeToString(j) + "]", nil
}

// WireKind is the kind of a Wire body, "" for any other body.
func WireKind(body string) string {
	rest, ok := strings.CutPrefix(body, wireStart)
	kind, _, two := strings.Cut(rest, " ")
	if !ok || !two {
		return ""
	}
	return kind
}

// Unwire reads the value of a Wire body into v.
func Unwire(body string, v any) error {
	bad := errors.New("the message is malformed")
	data, ok := strings.CutSuffix(strings.TrimPrefix(body, wireStart+WireKind(body)+" "), "]")
	raw, err := base64.RawURLEncoding.Strict().DecodeString(data)
	if !ok || WireKind(body) == "" || err != nil {
		return bad
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if d.Decode(v) != nil || d.More() {
		return bad
	}
	return nil
}
