// Package answers is the page's half of answering agents from a web page (docs/passkey-answers.md): it takes the
// questions that wait on the mesh, keeps them for the person and carries the signed answers of their browser back. It is a
// package of its own, outside internal/, so a dashboard can mount it. It holds no key that could answer: every
// machine checks each answer itself. Experimental until 1.0: the JSON shapes may change.
package answers

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log"
	"maps"
	"net/http"
	"os"
	"slices"
	"sort"
	"strconv"
	"strings"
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
	// Every is how often the mesh is asked for news (default 1 second).
	Every time.Duration
	// Key signs what the relay sends (see ParseKey), so the machines can tell its messages from ones that only claim to
	// be its own. It proves which server sent them and nothing about the person. nil: they go out unsigned.
	// A machine that has seen one signed message holds back unsigned ones under the same machine name: once set, keep it.
	Key ed25519.PrivateKey
	// Keep is a file for the open questions and the hold, so that both outlast a restart. "" keeps them in memory only.
	Keep string
}

// ParseKey reads the relay's own machine key: 32 random bytes in base64, what `openssl rand -base64 32` prints and
// what a machine keeps in machine.key.
func ParseKey(text string) (ed25519.PrivateKey, error) {
	seed, err := base64.StdEncoding.DecodeString(strings.TrimSpace(text))
	if err != nil || len(seed) != ed25519.SeedSize || bytes.Equal(seed, make([]byte, ed25519.SeedSize)) {
		return nil, errors.New("the key is not 32 random bytes in base64 (openssl rand -base64 32)")
	}
	return ed25519.NewKeyFromSeed(seed), nil
}

// Item is a question as the page sees it.
type Item struct {
	person.Question
	State string    `json:"state"`         // waiting, sent, or one of person.Outcome
	Why   string    `json:"why,omitempty"` // of a refusal
	From  string    `json:"from"`          // the hook's inbox
	Sent  time.Time `json:"sent"`          // when an answer went out
	Done  time.Time `json:"ended"`         // when it was over
	// Idle is a question its session ended a turn with: nobody waits, no hold is needed, and an answer wakes the session.
	Idle   bool `json:"idle,omitempty"`
	Asleep bool `json:"asleep,omitempty"` // the session's agent does not run now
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
	maxIdle  = 400             // questions of turns that are over, on all machines
	waking   = 7 * time.Minute // longer than a machine gives a woken session to ask again (hook.EndedAskAgain)
	maxBody  = 64 << 10
	maxKeys  = 20
	strange  = 24 * time.Hour // how long a machine's word that it does not know the person's passkey is shown
)

// The relay says on the mesh's roster what a hook would otherwise ask it with a message every time: which relay it is,
// until when questions are kept here and whether the person is looking (person.LabelPage and on).
const (
	stateEvery = time.Minute      // said again this often, unchanged too: a hook takes an old word for none
	hereFor    = 90 * time.Second // after the last look at the page the person still counts as there
)

// Relay has the open questions and the hold that keeps them here.
type Relay struct {
	c       *client.Client
	tell    *client.Client // says the state: a short wait, so that a node that does not answer delays little
	me      string
	every   time.Duration
	file    string
	mu      sync.Mutex
	s       kept
	saved   string
	trouble string
	looked  time.Time  // the last look at the page by somebody who saw it
	saying  sync.Mutex // one declares at a time; it guards the two below
	said    string     // the state last declared, and when
	saidAt  time.Time
	gave    map[string]string // a hook's inbox -> the sign-in (its nonce) it was last sent
}

// kept is what outlasts a restart. Nothing in it can answer: the temporary keys never leave the browsers.
type kept struct {
	// Page names what this file keeps: a relay that starts without it has another, and the hooks then ask it anew.
	Page  string           `json:"page"`
	Items map[string]*Item `json:"items"`
	Hold  person.SignIn    `json:"hold"` // the newest sign-in, for its hold
	// SignIns are the nonces seen and when their hold ends; Ended is true once the person ended the hold. No browser
	// that still has one of those switches it on again by itself.
	SignIns map[string]*seen `json:"sign_ins"`
	// Passkeys are the public keys the person's browsers made for this page, so that any browser can show how a machine
	// enrols one. By is the one behind Hold, "" when it is none of them. Machines never take a key from here.
	Passkeys []string `json:"passkeys,omitempty"`
	By       string   `json:"by,omitempty"`
	// Strangers are the machines that said they take no answers of the person who signed in.
	Strangers map[string]stranger `json:"strangers,omitempty"`
}

type stranger struct {
	At   time.Time `json:"at"`
	None bool      `json:"none,omitempty"` // no passkey at all is enrolled there
}

type seen struct {
	Hold  int64 `json:"hold"`
	Ended bool  `json:"ended"`
}

// New is a relay that does nothing until Run.
func New(o Options) *Relay {
	if o.Me == "" {
		o.Me = person.PageDefault
	}
	if o.Every <= 0 {
		o.Every = time.Second
	}
	// It never signs with the key files of the account it runs in: the relay is a machine of its own. And whatever it
	// signs, the machines act only on what the person signed inside.
	r := &Relay{c: &client.Client{URLs: o.Nodes, Token: o.Token, Warn: io.Discard, NoSign: true, Key: o.Key, Silent: true}, me: o.Me, every: o.Every, file: o.Keep}
	if o.Keep != "" {
		if b, err := os.ReadFile(o.Keep); err == nil && json.Unmarshal(b, &r.s) != nil {
			log.Printf("answers: the kept questions cannot be read; their agents ask in their own apps")
			r.s = kept{}
		}
	}
	r.gave = map[string]string{}
	r.tell = &client.Client{URLs: o.Nodes, Token: o.Token, Timeout: 3 * time.Second, Warn: io.Discard, Silent: true}
	if r.s.Page == "" {
		var id [8]byte
		_, _ = rand.Read(id[:]) // a zero id only makes the hooks ask more
		r.s.Page = hex.EncodeToString(id[:])
	}
	if r.s.Items == nil {
		r.s.Items = map[string]*Item{}
	}
	if r.s.SignIns == nil {
		r.s.SignIns = map[string]*seen{}
	}
	if r.s.Strangers == nil {
		r.s.Strangers = map[string]stranger{}
	}
	return r
}

// save writes what changed. The caller holds the lock.
func (r *Relay) save() {
	b, err := json.Marshal(r.s)
	if err != nil || r.file == "" || string(b) == r.saved {
		return
	}
	tmp := r.file + ".new"
	if err = os.WriteFile(tmp, b, 0o600); err == nil {
		err = os.Rename(tmp, r.file)
	}
	if err != nil {
		log.Printf("answers: the open questions are not saved: %v", err)
		return
	}
	r.saved = string(b)
}

// signer finds which of the known passkeys is behind the hold. The caller holds the lock.
func (r *Relay) signer() {
	r.s.By = ""
	for _, k := range r.s.Passkeys {
		if person.SignedBy(k, r.s.Hold) {
			r.s.By = k
		}
	}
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
			_, err = r.c.Send(msg.Message{ID: msg.NewID(), From: r.me, To: p.to, Prio: msg.PrioFYI, Body: body, TTL: int64(person.WireTTL / time.Second)})
		}
		if err != nil && first == nil {
			first = err
		}
	}
	return first
}

// Run carries questions and answers until ctx ends. The open questions stay: the next Run goes on with them.
func (r *Relay) Run(ctx context.Context) {
	t := time.NewTicker(r.every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			r.turn(time.Now())
			r.declare(time.Now())
		}
	}
}

// declare says the state of the page when it changed, or when it was said a while ago.
func (r *Relay) declare(now time.Time) {
	r.saying.Lock()
	defer r.saying.Unlock()
	r.mu.Lock()
	l := msg.Labels{person.LabelPage: r.s.Page, person.LabelHold: "0", person.LabelHere: "0"}
	if r.s.Hold.Hold > now.Unix() {
		l[person.LabelHold] = strconv.FormatInt(r.s.Hold.Hold, 10)
	}
	if r.s.Hold.Exp > now.Unix() || now.Sub(r.looked) < hereFor {
		l[person.LabelHere] = "1"
	}
	r.mu.Unlock()
	if state := l.String(); state != r.said || now.Sub(r.saidAt) >= stateEvery {
		if r.tell.Declare(person.PageReader(r.me), l) == nil {
			r.said, r.saidAt = state, now
		}
	}
}

// letGo ends the hold and hands every open question back to its agent's app. The caller holds the lock.
func (r *Relay) letGo() []parcel {
	for _, x := range r.s.SignIns {
		x.Ended = true
	}
	r.s.Hold = person.SignIn{}
	var out []parcel
	for _, it := range r.s.Items {
		if it.Done.IsZero() && it.State != Sent && !it.Idle {
			it.State, it.Done = person.Closed, time.Now()
			if it.AppOnly == "" {
				out = append(out, parcel{it.From, person.WireRelease, struct{}{}})
			}
		}
	}
	return out
}

// held is what a machine is told that asks whether questions are kept here. The caller holds the lock.
func (r *Relay) held(to string, now time.Time) []parcel {
	if r.s.Hold.Hold <= now.Unix() {
		return []parcel{{to, person.WireRelease, struct{}{}}}
	}
	return []parcel{{to, person.WireSignIn, r.s.Hold}}
}

func (r *Relay) turn(now time.Time) {
	r.mu.Lock()
	for id, it := range r.s.Items {
		if it.State == Sent && now.Sub(it.Sent) > silent {
			it.State, it.Why = person.Refused, "The computer did not confirm it. Try again, or answer it there."
		}
		if it.State == person.Waking && now.Sub(it.Sent) > waking {
			it.State, it.Why = person.Refused, "The computer went silent after it woke the session. Look at the session there."
		}
		if it.Done.IsZero() && now.Sub(it.At) > person.HoldTTL+time.Hour {
			it.State, it.Done = person.Closed, now // its machine is gone
		}
		if !it.Done.IsZero() && now.Sub(it.Done) > keepDone {
			delete(r.s.Items, id)
		}
	}
	for n, x := range r.s.SignIns {
		if x.Hold <= now.Unix() {
			delete(r.s.SignIns, n)
		}
	}
	for m, x := range r.s.Strangers {
		if now.Sub(x.At) > strange {
			delete(r.s.Strangers, m)
		}
	}
	r.save()
	r.mu.Unlock()
	ms, err := r.c.Peek(r.me)
	r.mu.Lock()
	if r.trouble = ""; err != nil {
		r.trouble = "The message network cannot be reached."
	}
	r.mu.Unlock()
	for _, m := range ms {
		ps := r.take(m, time.Now()) // saved before it is acknowledged, so a stop in between loses no question
		_ = r.c.Ack(m.ID, r.me)
		if err := r.post(ps); err != nil {
			log.Printf("answers: a reply was not sent: %v", err)
		}
	}
}

// take applies one message from a machine and returns what to answer it.
func (r *Relay) take(m msg.Message, now time.Time) []parcel {
	r.mu.Lock()
	defer r.mu.Unlock()
	defer r.save()
	host := msg.HostOf(m.From)
	switch person.WireKind(m.Body) {
	case person.WireHeld:
		delete(r.s.Strangers, host) // it says so again if it still does not know the passkey
	}
	switch person.WireKind(m.Body) {
	case person.WireUnknown:
		var u person.Unknown
		if person.Unwire(m.Body, &u) != nil {
			return nil
		}
		if u == (person.Unknown{}) {
			delete(r.s.Strangers, host)
		} else if (u.None || u.Nonce != "" && u.Nonce == r.s.Hold.Nonce) && len(r.s.Strangers) < maxItems {
			r.s.Strangers[host] = stranger{At: now, None: u.None}
		}
	case person.WireAsk:
		var q person.Question
		var asks []person.Ask
		if person.Unwire(m.Body, &q) != nil || json.Unmarshal([]byte(q.Asked), &asks) != nil || q.ID == "" || q.Machine != msg.HostOf(m.From) ||
			now.Sub(q.At) > time.Minute { // stale
			return []parcel{{m.From, person.WireRelease, struct{}{}}} // never nothing: a hook that has the sign-in waits without a reply
		}
		r.movedOn(q.Machine, q.Session, q.ID)
		ps := r.held(m.From, now)
		if q.AppOnly != "" { // shown, never answered: no hook waits, so nothing is replied. It did not check the passkey either
			if ps[0].kind == person.WireSignIn && r.s.Items[q.ID] == nil && r.count(false) < maxItems {
				r.s.Items[q.ID] = &Item{Question: q, State: Waiting, From: m.From}
			}
			return nil
		}
		delete(r.s.Strangers, host) // it says so again if it still does not know the passkey
		if ps[0].kind != person.WireSignIn {
			return ps
		}
		if r.s.Items[q.ID] == nil {
			if r.count(false) >= maxItems {
				return []parcel{{m.From, person.WireRelease, struct{}{}}}
			}
			r.s.Items[q.ID] = &Item{Question: q, State: Waiting, From: m.From}
		}
		if m.Re == person.HoldRef(r.s.Hold) {
			return nil // the hook has this sign-in already, and said so
		}
		r.gave[m.From] = r.s.Hold.Nonce
		return ps
	case person.WireEnded:
		var e person.Ended
		var asks []person.Ask
		if person.Unwire(m.Body, &e) != nil || json.Unmarshal([]byte(e.Asked), &asks) != nil || e.ID == "" || e.Machine != msg.HostOf(m.From) ||
			now.Sub(e.At) > person.HoldTTL {
			return nil
		}
		r.movedOn(e.Machine, e.Session, e.ID)
		switch it := r.s.Items[e.ID]; {
		case it == nil && r.count(true) < maxIdle:
			r.s.Items[e.ID] = &Item{Question: e.Question, State: Waiting, From: m.From, Idle: true, Asleep: e.Asleep}
		case it != nil && it.Idle && it.From == m.From:
			it.Asleep = e.Asleep
		default:
			return nil
		}
		if r.s.Hold.Exp > now.Unix() && r.gave[m.From] != r.s.Hold.Nonce { // once a sign-in and inbox, however many questions it offers
			r.gave[m.From] = r.s.Hold.Nonce
			delete(r.s.Strangers, host)                            // it says so again if it still does not know the passkey
			return []parcel{{m.From, person.WireSignIn, r.s.Hold}} // the person may answer any moment
		}
	case person.WireHeld:
		var h person.Held
		if person.Unwire(m.Body, &h) != nil {
			return nil
		}
		if it := r.s.Items[h.ID]; h.ID != "" && (it == nil || !it.Done.IsZero() || it.From != m.From) {
			return []parcel{{m.From, person.WireRelease, struct{}{}}} // forgotten here: the app asks
		}
		return r.held(m.From, now)
	case person.WireOutcome:
		var o person.Outcome
		if person.Unwire(m.Body, &o) != nil {
			return nil
		}
		if o.ID != "" {
			if it := r.s.Items[o.ID]; it != nil && it.Idle && it.From == m.From && it.Done.IsZero() {
				if o.State == person.Closed && it.State == person.Refused {
					it.Done = now // keep why
					return nil
				}
				it.State, it.Why = o.State, o.Why
				switch o.State {
				case person.Delivered, person.Closed:
					it.Done = now
				case person.Waking:
					it.Sent = now
				}
			}
			return nil
		}
		for id, it := range r.s.Items {
			if it.Idle || it.From != m.From || it.State == person.Delivered {
				continue
			}
			if it.AppOnly != "" && o.State == person.Closed {
				delete(r.s.Items, id) // its app answered it: nothing to show, and no place held
				continue
			}
			switch {
			case o.State == person.Closed && it.State == person.Refused:
				it.Done = now // keep why
			case o.State == person.Delivered || o.State == person.Closed:
				it.State, it.Done = o.State, now
			default:
				it.State, it.Why = person.Refused, o.Why
			}
		}
	}
	return nil
}

// movedOn drops what was shown as waiting in session's app once the session brings another question: it went on. The
// caller holds the lock.
func (r *Relay) movedOn(machine, session, but string) {
	for id, it := range r.s.Items {
		if it.AppOnly != "" && id != but && it.Machine == machine && it.Session == session && session != "" {
			delete(r.s.Items, id)
		}
	}
}

// count is how many questions are here, of turns that are over or of agents that wait. The caller holds the lock.
func (r *Relay) count(idle bool) (n int) {
	for _, it := range r.s.Items {
		if it.Idle == idle {
			n++
		}
	}
	return n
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

// Handler serves GET / (the questions; with ?hidden=1 it does not count as the person looking), and POST /signin, /passkey (a public key the browser made), /unhold, /answer, /touched, /release and /check (which of some texts a page may not decide, and for which word). Whoever mounts it lets only
// the person's own web session in, and refuses requests from other sites.
func (r *Relay) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, q *http.Request) {
		if q.URL.Query().Get("hidden") != "1" { // a tab nobody sees is nobody looking
			r.mu.Lock()
			r.looked = time.Now()
			r.mu.Unlock()
		}
		r.list(w)
	})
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
			r.declare(time.Now()) // at once: a hook that asks right after this finds it
			r.list(w)
		})
	}
	post("/signin", func(d *json.Decoder) ([]parcel, int, string) {
		var s person.SignIn
		now, late := time.Now(), 2*time.Minute
		if d.Decode(&s) != nil || s.Key == "" || s.Nonce == "" || s.Exp > now.Add(person.SignInTTL+late).Unix() || s.Hold < s.Exp || s.Hold <= now.Unix() || s.Hold > now.Add(person.HoldTTL+late).Unix() {
			return nil, http.StatusBadRequest, "That is not a sign-in for 20 minutes or less, with questions kept for 8 hours or less."
		}
		r.mu.Lock()
		defer r.mu.Unlock()
		if x := r.s.SignIns[s.Nonce]; x != nil && x.Ended {
			return nil, http.StatusConflict, "Keeping questions was ended. Sign in again to start it."
		}
		if len(r.s.SignIns) >= maxItems {
			return nil, http.StatusTooManyRequests, "Too many sign-ins in a few hours."
		}
		if s.Nonce != r.s.Hold.Nonce { // another passkey perhaps: the machines say again who does not know it
			for m, x := range r.s.Strangers {
				if !x.None {
					delete(r.s.Strangers, m)
				}
			}
		}
		r.s.SignIns[s.Nonce], r.s.Hold = &seen{Hold: s.Hold}, s
		r.signer()
		var ps []parcel
		told := map[string]bool{}      // the questions of turns that are over share one inbox a machine
		for _, it := range r.s.Items { // what waits already now waits for as long as this says
			if it.Done.IsZero() && it.AppOnly == "" && !told[it.From] {
				told[it.From] = true
				r.gave[it.From] = s.Nonce
				ps = append(ps, parcel{it.From, person.WireSignIn, s})
			}
		}
		r.save()
		return ps, 0, ""
	})
	post("/passkey", func(d *json.Decoder) ([]parcel, int, string) {
		var b struct {
			Public string `json:"public"`
		}
		if d.Decode(&b) != nil {
			return nil, http.StatusBadRequest, "That is not a passkey's public key."
		}
		_, raw, err := person.ParsePublic(b.Public)
		if err != nil {
			return nil, http.StatusBadRequest, "That is not a passkey's public key."
		}
		k := base64.StdEncoding.EncodeToString(raw)
		r.mu.Lock()
		defer r.mu.Unlock()
		if slices.Contains(r.s.Passkeys, k) {
			return nil, 0, ""
		}
		if len(r.s.Passkeys) >= maxKeys {
			return nil, http.StatusTooManyRequests, "Too many passkeys were made for this page."
		}
		r.s.Passkeys = append(r.s.Passkeys, k)
		r.signer()
		r.save()
		return nil, 0, ""
	})
	post("/unhold", func(*json.Decoder) ([]parcel, int, string) {
		r.mu.Lock()
		defer r.mu.Unlock()
		defer r.save()
		return r.letGo(), 0, ""
	})
	post("/release", func(d *json.Decoder) ([]parcel, int, string) {
		var b struct {
			ID string `json:"id"`
		}
		_ = d.Decode(&b)
		r.mu.Lock()
		defer r.mu.Unlock()
		it := r.s.Items[b.ID]
		if it == nil || !it.Done.IsZero() {
			return nil, http.StatusConflict, "That question no longer waits here."
		}
		it.State, it.Done = person.Closed, time.Now()
		r.save()
		if it.Idle || it.AppOnly != "" {
			return nil, 0, "" // nobody waits
		}
		return []parcel{{it.From, person.WireRelease, struct{}{}}}, 0, ""
	})
	post("/answer", func(d *json.Decoder) ([]parcel, int, string) {
		var a person.Answer
		if d.Decode(&a) != nil {
			return nil, http.StatusBadRequest, "That is not a signed answer."
		}
		r.mu.Lock()
		defer r.mu.Unlock()
		it := r.s.Items[a.Question]
		if it == nil || !it.Done.IsZero() || it.State != Waiting && it.State != person.Refused {
			return nil, http.StatusConflict, "That question no longer waits here."
		}
		if it.AppOnly != "" {
			return nil, http.StatusConflict, "That one can only be answered on " + it.Machine + "."
		}
		if it.Touch != "" {
			return nil, http.StatusConflict, "That one needs a touch of its own."
		}
		it.State, it.Why, it.Sent = Sent, "", time.Now()
		r.save()
		return []parcel{{it.From, person.WireAnswer, a}}, 0, ""
	})
	// A touched answer is one the passkey signed itself. The relay only carries it: the machine checks it.
	post("/touched", func(d *json.Decoder) ([]parcel, int, string) {
		var t person.Touched
		if d.Decode(&t) != nil || t.KeyID != "" {
			return nil, http.StatusBadRequest, "That is not an answer signed with a passkey."
		}
		r.mu.Lock()
		defer r.mu.Unlock()
		it := r.s.Items[t.Question]
		if it == nil || !it.Done.IsZero() || it.State != Waiting && it.State != person.Refused {
			return nil, http.StatusConflict, "That question no longer waits here."
		}
		if it.Touch == "" || !slices.Contains(it.By, person.TouchPasskey) {
			return nil, http.StatusConflict, "That computer takes no touched answer to it from this page."
		}
		it.State, it.Why, it.Sent = Sent, "", time.Now()
		r.save()
		return []parcel{{it.From, person.WireTouched, t}}, 0, ""
	})
	mux.HandleFunc("POST /check", func(w http.ResponseWriter, q *http.Request) {
		var b struct {
			Texts []string `json:"texts"`
		}
		d := json.NewDecoder(http.MaxBytesReader(w, q.Body, maxBody))
		d.DisallowUnknownFields()
		if d.Decode(&b) != nil || len(b.Texts) > maxItems {
			bad(w, http.StatusBadRequest, "Send at most 200 texts.")
			return
		}
		kept := make([]string, len(b.Texts))
		for i, t := range b.Texts {
			kept[i] = person.KeptBy(t)
		}
		reply(w, http.StatusOK, map[string][]string{"kept": kept})
	})
	return mux
}

func (r *Relay) list(w http.ResponseWriter) {
	type item struct { // without the hook's inbox and the relay's own times
		person.Question
		State string `json:"state"`
		Why   string `json:"why,omitempty"`
		Over  bool   `json:"over"` // it no longer waits

		Asleep bool `json:"asleep,omitempty"` // of an ended one: its session is paused, an answer is kept until it runs
	}
	type unknown struct {
		Machine string `json:"machine"`
		None    bool   `json:"none,omitempty"`
	}
	now := time.Now()
	r.mu.Lock()
	out := struct {
		Questions []item `json:"questions"`
		Ended     []item `json:"ended"`      // of turns that are over: nobody waits, an answer wakes the session
		AppOnly   []item `json:"app_only"`   // waiting in their agent's app: shown with where, never answered here
		Until     int64  `json:"held_until"` // unix seconds; 0: questions are not kept here
		Now       int64  `json:"now"`
		Trouble   string `json:"trouble,omitempty"`

		Passkeys []string  `json:"passkeys"`          // public keys made for this page
		Passkey  string    `json:"passkey,omitempty"` // the one of the sign-in that is on, when it is one of them
		Unknown  []unknown `json:"unknown"`           // machines that take no answers of whoever signed in
	}{Questions: []item{}, Ended: []item{}, AppOnly: []item{}, Now: now.UnixMilli(), Trouble: r.trouble, Passkeys: append([]string{}, r.s.Passkeys...), Unknown: []unknown{}}
	if r.s.Hold.Hold > now.Unix() {
		out.Until, out.Passkey = r.s.Hold.Hold, r.s.By
	}
	for _, m := range slices.Sorted(maps.Keys(r.s.Strangers)) {
		out.Unknown = append(out.Unknown, unknown{m, r.s.Strangers[m].None})
	}
	for _, it := range r.s.Items {
		l := &out.Questions
		if it.Idle {
			l = &out.Ended
		}
		if it.AppOnly != "" {
			if !it.Done.IsZero() {
				continue
			}
			l = &out.AppOnly
		}
		*l = append(*l, item{it.Question, it.State, it.Why, !it.Done.IsZero(), it.Asleep})
	}
	r.mu.Unlock()
	for _, l := range [][]item{out.Questions, out.Ended, out.AppOnly} {
		sort.Slice(l, func(i, j int) bool { return l[i].At.Before(l[j].At) || l[i].At.Equal(l[j].At) && l[i].ID < l[j].ID })
	}
	reply(w, http.StatusOK, out)
}
