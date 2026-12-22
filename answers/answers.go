// Package answers is the page's half of answering agents from a web page (docs/passkey-answers.md): it takes the
// questions that wait on the mesh, hands them to a signed-in browser and carries its signed answers back. It is a
// package of its own, outside internal/, so a dashboard can mount it. It holds no key that could answer: every
// machine checks each answer itself. Experimental until 1.0: the JSON shapes may change.
package answers

import (
	"context"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"sort"
	"sync"
	"time"

	"github.com/baditaflorin/aivoicebus/internal/client"
	"github.com/baditaflorin/aivoicebus/internal/msg"
	"github.com/baditaflorin/aivoicebus/internal/person"
)

// Options configure New.
type Options struct {
	// Nodes are the node URLs, and Token the machine token of the machine Me is on: the page needs no more.
	Nodes []string
	Token string
	// Me is the identity the machines ask (default "hub/answers").
	Me string
	// Every is how often the mesh is asked for news while someone is signed in (default 1 second), and Away how long
	// a signed-in page may be silent before the questions go back to the agents' own apps (default 3 minutes).
	Every, Away time.Duration
}

// Item is a question as the page sees it.
type Item struct {
	person.Question
	State string `json:"state"`         // waiting, sent, delivered, refused or closed
	Why   string `json:"why,omitempty"` // of a refusal
	from  string
	sent  time.Time // when an answer went out
	done  time.Time // when it was over
}

// The states of an Item that are not an Outcome's.
const (
	Waiting = "waiting"
	Sent    = "sent"
)

const (
	keepDone = 10 * time.Minute // a finished question stays on the page, so its outcome is seen
	silent   = 30 * time.Second // an answer nobody confirmed by then can be given again
	maxItems = 200
	maxBody  = 64 << 10
)

// Relay holds the open questions and the sign-ins that may answer them, in memory only.
type Relay struct {
	c           *client.Client
	me          string
	every, away time.Duration
	mu          sync.Mutex
	items       map[string]*Item
	signIns     map[string]person.SignIn // by temporary key
	seen        time.Time                // when a signed-in page last looked
	trouble     string
}

// New is a relay that does nothing until Run.
func New(o Options) *Relay {
	if o.Me == "" {
		o.Me = person.PageDefault
	}
	if o.Every <= 0 {
		o.Every = time.Second
	}
	if o.Away <= 0 {
		o.Away = 3 * time.Minute
	}
	// What the relay sends is unsigned by a machine key: the machines trust only what the person signed inside it.
	return &Relay{c: &client.Client{URLs: o.Nodes, Token: o.Token, Warn: io.Discard, NoSign: true, Silent: true}, me: o.Me, every: o.Every, away: o.Away,
		items: map[string]*Item{}, signIns: map[string]person.SignIn{}}
}

type parcel struct {
	to, kind string
	v        any
}

func (r *Relay) post(ps []parcel) error {
	var first error
	for _, p := range ps {
		body, err := person.Wire(p.kind, p.v)
		if err == nil {
			_, err = r.c.Send(msg.Message{ID: msg.NewID(), From: r.me, To: p.to, Prio: msg.PrioFYI, Body: body})
		}
		if err != nil && first == nil {
			first = err
		}
	}
	return first
}

// Run carries questions and answers until ctx ends, then lets every open question go.
func (r *Relay) Run(ctx context.Context) {
	t := time.NewTicker(r.every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			_ = r.post(r.letGo())
			return
		case <-t.C:
			r.turn(time.Now())
		}
	}
}

// letGo drops the sign-ins and hands every open question back to its agent's app.
func (r *Relay) letGo() []parcel {
	r.mu.Lock()
	defer r.mu.Unlock()
	clear(r.signIns)
	var out []parcel
	for _, it := range r.items {
		if it.State == Waiting || it.State == person.Refused {
			it.State, it.done = person.Closed, time.Now()
			out = append(out, parcel{it.from, person.WireRelease, struct{}{}})
		}
	}
	return out
}

// best is the sign-in that lasts longest. The caller holds the lock.
func (r *Relay) best(now time.Time) (s person.SignIn, ok bool) {
	for k, x := range r.signIns {
		if x.Exp <= now.Unix() {
			delete(r.signIns, k)
		} else if x.Exp > s.Exp {
			s, ok = x, true
		}
	}
	return s, ok
}

func (r *Relay) turn(now time.Time) {
	r.mu.Lock()
	_, in := r.best(now)
	away := in && now.Sub(r.seen) > r.away
	open := false
	for id, it := range r.items {
		if it.State == Sent && now.Sub(it.sent) > silent {
			it.State, it.Why = person.Refused, "The computer did not confirm it. Try again, or answer it there."
		}
		if it.done.IsZero() && now.Sub(it.At) > 2*time.Hour {
			it.State, it.done = person.Closed, now // its machine is gone
		}
		if !it.done.IsZero() && now.Sub(it.done) > keepDone {
			delete(r.items, id)
		} else if it.done.IsZero() {
			open = true
		}
	}
	r.mu.Unlock()
	if away {
		_ = r.post(r.letGo())
	}
	if !in && !open {
		return // nobody could answer: the machines get no reply and ask in their own apps
	}
	ms, err := r.c.Peek(r.me)
	r.mu.Lock()
	if r.trouble = ""; err != nil {
		r.trouble = "The message network cannot be reached."
	}
	r.mu.Unlock()
	for _, m := range ms {
		_ = r.c.Ack(m.ID, r.me)
		if err := r.post(r.take(m, time.Now())); err != nil {
			log.Printf("answers: a reply was not sent: %v", err)
		}
	}
}

// take applies one message from a machine and returns what to answer it.
func (r *Relay) take(m msg.Message, now time.Time) []parcel {
	r.mu.Lock()
	defer r.mu.Unlock()
	switch person.WireKind(m.Body) {
	case person.WireAsk:
		var q person.Question
		var asks []person.Ask
		if person.Unwire(m.Body, &q) != nil || json.Unmarshal([]byte(q.Asked), &asks) != nil || q.ID == "" || q.Machine != msg.HostOf(m.From) || len(r.items) >= maxItems || r.items[q.ID] != nil {
			return nil
		}
		s, in := r.best(now)
		if !in || now.Sub(q.At) > time.Minute { // asked while nobody was here: it is in the app already
			return nil
		}
		r.items[q.ID] = &Item{Question: q, State: Waiting, from: m.From}
		return []parcel{{m.From, person.WireSignIn, s}}
	case person.WireOutcome:
		var o person.Outcome
		if person.Unwire(m.Body, &o) != nil {
			return nil
		}
		for _, it := range r.items {
			if it.from != m.From || it.State == person.Delivered {
				continue
			}
			switch {
			case o.State == person.Closed && it.State == person.Refused:
				it.done = now // keep why
			case o.State == person.Delivered || o.State == person.Closed:
				it.State, it.done = o.State, now
			default:
				it.State, it.Why = person.Refused, o.Why
			}
		}
	}
	return nil
}

func reply(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func bad(w http.ResponseWriter, code int, why string) {
	reply(w, code, map[string]string{"error": why})
}

// Handler serves GET / (the questions), and POST /signin, /signout, /answer and /release. Whoever mounts it lets only
// the person's own web session in, and refuses requests from other sites.
func (r *Relay) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, _ *http.Request) { r.list(w) })
	post := func(path string, do func(d *json.Decoder) (ps []parcel, code int, why string)) {
		mux.HandleFunc("POST "+path, func(w http.ResponseWriter, q *http.Request) {
			d := json.NewDecoder(http.MaxBytesReader(w, q.Body, maxBody))
			d.DisallowUnknownFields()
			ps, code, why := do(d)
			if why != "" {
				bad(w, code, why)
				return
			}
			if r.post(ps) != nil {
				bad(w, http.StatusBadGateway, "The message network cannot be reached. Nothing was sent.")
				return
			}
			r.list(w)
		})
	}
	post("/signin", func(d *json.Decoder) ([]parcel, int, string) {
		var s person.SignIn
		now := time.Now()
		if d.Decode(&s) != nil || s.Key == "" || s.Exp <= now.Unix() || s.Exp > now.Add(person.SignInTTL+2*time.Minute).Unix() {
			return nil, http.StatusBadRequest, "That is not a sign-in for 20 minutes or less."
		}
		r.mu.Lock()
		defer r.mu.Unlock()
		if len(r.signIns) >= 20 {
			return nil, http.StatusTooManyRequests, "Too many sign-ins at once."
		}
		r.signIns[s.Key], r.seen = s, now
		var ps []parcel
		for _, it := range r.items { // a renewed sign-in holds the questions that wait already
			if it.State == Waiting {
				ps = append(ps, parcel{it.from, person.WireSignIn, s})
			}
		}
		return ps, 0, ""
	})
	post("/signout", func(*json.Decoder) ([]parcel, int, string) { return r.letGo(), 0, "" })
	post("/release", func(d *json.Decoder) ([]parcel, int, string) {
		var b struct {
			ID string `json:"id"`
		}
		_ = d.Decode(&b)
		r.mu.Lock()
		defer r.mu.Unlock()
		it := r.items[b.ID]
		if it == nil || !it.done.IsZero() {
			return nil, http.StatusConflict, "That question no longer waits here."
		}
		it.State, it.done = person.Closed, time.Now()
		return []parcel{{it.from, person.WireRelease, struct{}{}}}, 0, ""
	})
	post("/answer", func(d *json.Decoder) ([]parcel, int, string) {
		var a person.Answer
		if d.Decode(&a) != nil {
			return nil, http.StatusBadRequest, "That is not a signed answer."
		}
		r.mu.Lock()
		defer r.mu.Unlock()
		it := r.items[a.Question]
		if it == nil || !it.done.IsZero() || it.State == Sent {
			return nil, http.StatusConflict, "That question no longer waits here."
		}
		it.State, it.Why, it.sent = Sent, "", time.Now()
		return []parcel{{it.from, person.WireAnswer, a}}, 0, ""
	})
	return mux
}

func (r *Relay) list(w http.ResponseWriter) {
	now := time.Now()
	r.mu.Lock()
	s, in := r.best(now)
	if in {
		r.seen = now
	}
	out := struct {
		Questions []Item `json:"questions"`
		Until     int64  `json:"signed_until"` // unix seconds; 0: nobody is signed in
		Now       int64  `json:"now"`
		Trouble   string `json:"trouble,omitempty"`
	}{Questions: []Item{}, Until: s.Exp, Now: now.UnixMilli(), Trouble: r.trouble}
	for _, it := range r.items {
		out.Questions = append(out.Questions, *it)
	}
	r.mu.Unlock()
	sort.Slice(out.Questions, func(i, j int) bool { return out.Questions[i].At.Before(out.Questions[j].At) })
	reply(w, http.StatusOK, out)
}
