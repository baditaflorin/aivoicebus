package answers

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/baditaflorin/aivoicebus/internal/client"
	"github.com/baditaflorin/aivoicebus/internal/msg"
	"github.com/baditaflorin/aivoicebus/internal/person"
)

// Sender is the page's half of a message the person writes themself (docs/person-messages.md): it names an id and the
// sessions there are, and posts what the person's passkey signed in their browser. It holds nothing that could sign for them:
// every machine checks the message itself.
type Sender struct {
	c  *client.Client
	me string
	ok bool
}

const (
	sayRecent  = 7 * 24 * time.Hour // a session not heard from for longer is not offered
	sayLate    = 2 * time.Minute    // between the touch and the request, clocks included
	sayMaxText = msg.MaxBody - person.PageMarkMax - 1

	sentAlready = "This message was sent already."
)

// NewSender takes the Nodes, Token and Key of o; Me defaults to "hub/human", so a reply reaches the person's own
// queue. Without a Key it sends nothing: a machine takes the person's mark only on a message its sender's machine signed.
func NewSender(o Options) *Sender {
	if o.Me == "" {
		o.Me = person.SenderDefault
	}
	return &Sender{c: &client.Client{URLs: o.Nodes, Token: o.Token, Warn: io.Discard, NoSign: true, Key: o.Key, Silent: true}, me: o.Me, ok: o.Key != nil}
}

// Said is a message as the browser sends it: the fields the passkey signed, and its mark. The browser signs From and Thread too,
// which are the ones GET / named: the page's own identity, and for a new conversation the message's id.
type Said struct {
	ID     string          `json:"id"`
	To     string          `json:"to"`
	Thread string          `json:"thread"`
	Re     string          `json:"re"`
	Kind   string          `json:"kind"`
	Prio   string          `json:"prio"`
	Text   string          `json:"text"`
	Mark   person.PageMark `json:"mark"`
}

// Target is a session the person can write to.
type Target struct {
	Name  string    `json:"name"`
	Title string    `json:"title,omitempty"` // what its tool calls it
	Seen  time.Time `json:"seen"`
}

// Handler serves GET / (an id for one message, who there is, the limits) and POST / (send one). Whoever mounts it lets only the
// person's own web session in, and refuses requests from other sites.
func (s *Sender) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, _ *http.Request) { s.offer(w) })
	mux.HandleFunc("POST /{$}", func(w http.ResponseWriter, q *http.Request) {
		var in Said
		d := json.NewDecoder(http.MaxBytesReader(w, q.Body, 4*maxBody)) // JSON may write one byte as six
		d.DisallowUnknownFields()
		if d.Decode(&in) != nil {
			bad(w, http.StatusBadRequest, "That is not a signed message.")
			return
		}
		m, code, why := s.message(in, time.Now())
		if why != "" {
			bad(w, code, why)
			return
		}
		out, err := s.c.SendOnce(m)
		if err != nil {
			code, why := refusal(err)
			bad(w, code, why)
			return
		}
		if out.ID != m.ID { // the nodes drop a body they just took, and name the message that has it
			bad(w, http.StatusConflict, sentAlready)
			return
		}
		reply(w, http.StatusOK, map[string]string{"id": m.ID, "thread": m.Thread, "to": m.To})
	})
	return mux
}

func (s *Sender) offer(w http.ResponseWriter) {
	now := time.Now()
	out := struct {
		ID      string   `json:"id"` // for the next message, once
		From    string   `json:"from"`
		Now     int64    `json:"now"`      // unix milliseconds: the page dates the message by this clock
		Life    int64    `json:"life"`     // seconds a message may be good for
		MaxText int      `json:"max_text"` // bytes
		Ready   bool     `json:"ready"`
		Trouble string   `json:"trouble,omitempty"`
		Targets []Target `json:"targets"`
	}{ID: msg.NewID(), From: s.me, Now: now.UnixMilli(), Life: int64(person.MessageTTL / time.Second), MaxText: sayMaxText, Ready: s.ok, Targets: []Target{}}
	if !s.ok {
		out.Trouble = "This page has no machine key yet, so no computer would take a message from it as yours."
		reply(w, http.StatusOK, out)
		return
	}
	all, err := s.c.Roster()
	if err != nil {
		out.Ready, out.Trouble = false, "The message network cannot be reached."
	}
	for _, e := range all {
		if now.Sub(e.Seen) < sayRecent && msg.OneSession(e.Me) && msg.TargetProblem(e.Me) == "" && msg.HostOf(e.Me) != msg.HostOf(s.me) {
			out.Targets = append(out.Targets, Target{Name: e.Me, Title: msg.CleanTitle(e.Title), Seen: e.Seen})
		}
	}
	sort.Slice(out.Targets, func(i, j int) bool { return out.Targets[i].Seen.After(out.Targets[j].Seen) })
	reply(w, http.StatusOK, out)
}

// message is in as it goes to the nodes, or why it does not. It refuses what every machine would refuse, so the person hears of it
// here and not from an agent; it cannot check the signature, whose key only the machines have.
func (s *Sender) message(in Said, now time.Time) (msg.Message, int, string) {
	line, err := in.Mark.Line()
	m := msg.Message{ID: in.ID, From: s.me, To: in.To, Thread: in.Thread, Re: in.Re, Kind: in.Kind, Prio: in.Prio, Body: person.Attach(in.Text, line)}
	left := time.Unix(in.Mark.Exp, 0).Sub(now)
	at := time.Unix(in.Mark.At, 0)
	no := func(why string) (msg.Message, int, string) { return msg.Message{}, http.StatusBadRequest, why }
	switch {
	case !s.ok:
		return msg.Message{}, http.StatusServiceUnavailable, "This page has no machine key yet. Nothing was sent."
	case err != nil, len(in.Mark.Sig) == 0, !msg.ValidRef(in.ID), in.Thread == "", in.Re == "" && in.Thread != in.ID:
		return no("That is not a signed message.")
	case strings.TrimSpace(in.Text) == "":
		return no("The message is empty.")
	case len(in.Text) > sayMaxText || !utf8.ValidString(in.Text):
		return no("The message is too long.")
	case strings.HasPrefix(strings.TrimSpace(in.Text), "["):
		return no("A message cannot start with a square bracket: the programs use such lines among themselves.")
	case in.Kind != "" && in.Kind != msg.KindQuestion && in.Kind != msg.KindTask:
		return no("That kind of message cannot be written here.")
	case at.Before(now.Add(-sayLate)) || at.After(now.Add(sayLate)) || left < msg.MinTTL || left > person.MessageTTL+sayLate:
		return no("It was signed too long ago, or for longer than a day. Sign it again.")
	case msg.TargetProblem(in.To) != "" || msg.HostOf(in.To) == msg.HostOf(s.me):
		return no("Nobody can be reached under that name.")
	}
	m.TTL = int64(left / time.Second)
	if err := errors.Join(m.ValidateShape(), m.ValidateOptions()); err != nil {
		return no("That is not a message the network takes.")
	}
	return m, 0, ""
}

func refusal(err error) (int, string) {
	var se *client.StatusError
	if errors.As(err, &se) {
		switch se.Refused() {
		case msg.RefusedIDTaken:
			return http.StatusConflict, sentAlready
		case msg.RefusedSecret:
			return http.StatusUnprocessableEntity, "It looks like it holds a password or a key. Take it out; nothing was sent."
		case msg.RefusedRateSender, msg.RefusedRateMachine, msg.RefusedRatePair:
			return http.StatusTooManyRequests, "Too many messages in an hour. Nothing was sent."
		}
		if se.Code < 500 {
			return http.StatusBadGateway, "The message network refused it. Nothing was sent."
		}
	}
	return http.StatusBadGateway, "The message network cannot be reached. Look at the conversation before you send it again."
}
