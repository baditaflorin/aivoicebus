// Package listen is the per-Mac listener (`aivoicebus listen`): the `received` trackpad tap, in real time,
// with no session open.
//
// Without it the tap fires only when a session reads its inbox (a hook, `inbox`, `wait`, the MCP tools), so
// a Mac nobody has a session on stays still however much mail arrives. The listener looks at what waits
// unread for this machine from outside: for the person (<host>/human, which also hears everything sent to
// the whole machine or to all) and for each session of this machine the roster shows live. It reads with
// Client.Peek, which a node answers without making the reader a session, and it needs no session of its own.
//
// It never acknowledges, sends or prints anything, and it keeps no message text: what it remembers of a
// message is its id, in the record every session shares (client.NoteHeard), so a message it tapped for is
// not tapped for again when a session reads it, and one a session read first is not tapped for at all.
// The tap itself is client.TapArrivals, the one a session's read makes: it tells what the news is (a task, an
// urgent message, one that waits for the person...) and plays it in the voice of the machine it came from through
// sound.Play, which respects everything it respects elsewhere: the setting, quiet hours and a macOS Focus. Mail
// from another session of this same Mac is news too, and is the faint `local` tick of sessions talking to each
// other; the person's own words are not.
package listen

import (
	"context"
	"errors"
	"math/rand/v2"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/baditaflorin/aivoicebus/internal/client"
	"github.com/baditaflorin/aivoicebus/internal/msg"
	"github.com/baditaflorin/aivoicebus/internal/sound"
	"github.com/baditaflorin/aivoicebus/internal/view"
)

// The listener's pace. It runs all day, so it asks little: one small health read every couple of seconds,
// and the inboxes (which carry every unread broadcast again for each identity) only when the node says its
// message count moved, or now and then in case it did not say.
const (
	PollMin = 2 * time.Second // the gap between looks while the mesh answers: a random time between these two
	PollMax = 3 * time.Second

	BackoffFirst = 5 * time.Second  // after a failed look; it doubles up to BackoffMax, with jitter
	BackoffMax   = 60 * time.Second // also the gap after a refused token or no node list: only a person fixes those

	IdleEvery     = 15 * time.Second // taps off: nothing is asked of the mesh, the setting is looked at this often
	OldNodesEvery = 5 * time.Minute  // a node too old to be looked at safely: looked at again this often
	FeatureEvery  = 10 * time.Minute // how often every node is asked whether it can be looked at safely
	SweepEvery    = 5 * time.Minute  // the inboxes are read at least this often, whatever the nodes say

	// FreshFor is how old a message may be when the listener first sees it and still tap: a tap says
	// "something just arrived", and one for mail from last night (a Mac that slept, a listener just
	// installed on a machine with a day of unread broadcasts) would be noise. A session that reads such
	// a message later taps for it as it always did.
	FreshFor = time.Hour

	// MaxSessions bounds how many live sessions are looked at in one sweep (the newest ones).
	MaxSessions = 12

	// WakeGap is how much more wall-clock time than the listener's own pace has to have passed between two
	// looks for it to conclude that the Mac slept (a process is frozen then, not stopped).
	WakeGap = 3 * time.Minute

	heartbeat = 30 * time.Second // a state that did not change is still written this often, so `listen status` sees it alive
	seenFor   = 6 * time.Hour    // how long an id seen is remembered in memory, so that a message is looked at once per run
)

// Source is what the listener asks of the nodes. *client.Client is one.
type Source interface {
	Health() (msg.Health, error)
	Healths() ([]msg.Health, error)
	RosterSince(t time.Time) ([]msg.RosterEntry, error)
	Peek(me string) ([]msg.Message, error)
}

var _ Source = (*client.Client)(nil)

// ErrNoToken is what Open returns when this machine has no token to ask with.
var ErrNoToken = errors.New("no token: run `aivoicebus join` to connect this machine, or ask the person for the token")

// Mode is what the listener is doing.
type Mode string

const (
	ModeStarting  Mode = "starting"
	ModeListening Mode = "listening" // looking, and the mesh answers
	ModeIdle      Mode = "idle"      // taps are off: it asks the mesh nothing
	ModeWaiting   Mode = "waiting"   // a node is too old to be looked at without being marked present
	ModeBackoff   Mode = "backoff"   // the mesh did not answer, or refused the token
	ModeStopped   Mode = "stopped"
)

// What a Problem says, for a script; State.Note says it in words.
const (
	ProblemToken    = "token"     // no token, or a node refused it
	ProblemNoNodes  = "no-nodes"  // no node address is set
	ProblemOldNodes = "old-nodes" // a node cannot be looked at without marking the reader present
)

// State is what `aivoicebus listen status` shows, kept in ~/.config/aivoicebus/listen-state. It holds
// identities and counts, never a message's text or id.
type State struct {
	Mode    Mode   `json:"mode"`
	Note    string `json:"note,omitempty"`    // what the mode means now, in words
	Problem string `json:"problem,omitempty"` // Problem*: why nothing is being looked at, "" when something is

	Started     time.Time `json:"started,omitzero"`
	Updated     time.Time `json:"updated"`
	LastPoll    time.Time `json:"last_poll,omitzero"`  // the last look at a node that was answered
	LastSweep   time.Time `json:"last_sweep,omitzero"` // the last time the inboxes were read
	LastTap     time.Time `json:"last_tap,omitzero"`   // the last time a tap was asked for (quiet hours and a Focus may have kept it still)
	Taps        int       `json:"taps"`                // taps asked for since the listener started: one per sweep that found news
	Fresh       int       `json:"fresh"`               // messages that were news
	Rounds      int       `json:"rounds"`              // looks that reached a node
	Failures    int       `json:"failures"`            // looks that did not
	Watching    []string  `json:"watching"`            // the identities read at the last sweep
	LastError   string    `json:"last_error,omitempty"`
	LastErrorAt time.Time `json:"last_error_at,omitzero"`
}

// Listener is one run of the listener. Its exported fields are seams: a test sets them, the command uses the
// defaults New gives.
type Listener struct {
	Host string // this machine's name: the mail it listens for is the mail of this host

	Open     func() (Source, error)                    // builds the nodes' client; asked again after a refusal, so a repaired token is picked up
	Now      func() time.Time                          // the clock
	Rand     func() float64                            // [0,1): the jitter
	Enabled  func() bool                               // whether anything is on to announce mail: the taps or the keyboard light (sound.Active)
	Tap      func(string, []msg.Message)               // the tap for what is news, given this machine's name: the most pressing of it, in its sender's voice, the faint local one for another session of this machine (client.TapArrivals)
	Heard    func(string, []msg.Message) []msg.Message // the record shared with sessions (client.NoteHeard)
	Save     func(State)                               // where the state goes; nil keeps it in memory only
	Logf     func(format string, args ...any)          // said once when what the listener is doing changes; nil says nothing
	Tick     func()                                    // run between looks by Run (the periodic auto-update check); nil does nothing
	Replaced func() bool                               // reports that the program's own file was replaced (an update): Run then ends with ErrReplaced

	src      Source
	st       State
	fails    int
	lastWall time.Time // the wall clock at the last look, without the monotonic reading, which stops while a Mac sleeps
	featAt   time.Time
	tooOld   string
	fp       string // what the node said of its messages at the last sweep
	sweptAt  time.Time
	live     []string
	lastErr  error
	seen     map[string]time.Time
	savedAt  time.Time
	dirty    bool
}

// New is a listener for host that builds its client with open.
func New(host string, open func() (Source, error)) *Listener {
	return &Listener{
		Host: strings.ToLower(host), Open: open, Now: time.Now, Rand: rand.Float64,
		Enabled: sound.Active,
		Tap:     client.TapArrivals,
		Heard:   client.NoteHeard,
		seen:    map[string]time.Time{},
		st:      State{Mode: ModeStarting, Watching: []string{}},
	}
}

// State is what the listener is doing now.
func (l *Listener) State() State {
	st := l.st
	st.Updated = l.Now()
	st.Watching = slices.Clone(st.Watching)
	return st
}

// ErrReplaced is Run's answer when the program's own file was replaced (an update): it ends, with a code a
// service restarts on, so the new release is the one that runs.
var ErrReplaced = errors.New("the listener's binary was replaced; restart it to run the new one")

// Err is why the last look failed, nil when it went through.
func (l *Listener) Err() error { return l.lastErr }

// Run looks at the mesh until ctx ends, then says it stopped. It ends early, with ErrReplaced, when the
// program was replaced on disk.
func (l *Listener) Run(ctx context.Context) error {
	t := time.NewTimer(0)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			l.Stop()
			return nil
		case <-t.C:
		}
		if l.Tick != nil {
			l.Tick()
		}
		if l.Replaced != nil && l.Replaced() {
			l.Stop()
			return ErrReplaced
		}
		t.Reset(l.Step())
	}
}

// Stop records that the listener ended.
func (l *Listener) Stop() {
	l.st.Mode, l.st.Note = ModeStopped, "stopped" // what was wrong, and the last error, stay in the state: `listen status` still says them
	l.dirty = true
	l.flush(l.Now(), true)
}

// Step makes one look and returns how long to wait before the next.
func (l *Listener) Step() time.Duration {
	now := l.Now()
	d := l.step(now)
	l.flush(now, false)
	return d
}

func (l *Listener) step(now time.Time) time.Duration {
	if l.st.Started.IsZero() {
		l.st.Started = now
	}
	if wall := now.Round(0); !l.lastWall.IsZero() && wall.Sub(l.lastWall) > WakeGap {
		l.afterSleep()
	}
	l.lastWall = now.Round(0)

	if !l.Enabled() {
		l.transition(ModeIdle, "", "taps are off, so the mesh is not asked anything (`aivoicebus sound on` turns them on; `aivoicebus light on` flashes the keyboard instead)")
		return IdleEvery
	}
	if l.src == nil {
		src, err := l.Open()
		if err != nil {
			return l.fail(now, err)
		}
		l.src = src
	}
	if l.featAt.IsZero() || now.Sub(l.featAt) >= l.featureEvery() {
		wait, err := l.checkNodes(now)
		if err != nil {
			return l.fail(now, err)
		}
		if wait {
			return OldNodesEvery
		}
	}
	h, err := l.src.Health() // small: whether anything new arrived on the node, without reading any inbox
	if err != nil {
		return l.fail(now, err)
	}
	if fp := h.Node + "/" + strconv.Itoa(h.Messages); fp != l.fp || l.sweptAt.IsZero() || now.Sub(l.sweptAt) >= SweepEvery {
		if err := l.sweep(now); err != nil {
			return l.fail(now, err)
		}
		l.fp, l.sweptAt = fp, now
	}
	l.succeed(now)
	return PollMin + time.Duration(l.Rand()*float64(PollMax-PollMin))
}

// afterSleep forgets what a Mac that slept cannot trust: the nodes may have changed, and mail arrived.
func (l *Listener) afterSleep() {
	l.fails = 0
	l.featAt, l.sweptAt = time.Time{}, time.Time{}
}

func (l *Listener) featureEvery() time.Duration {
	if l.tooOld != "" {
		return OldNodesEvery
	}
	return FeatureEvery
}

// checkNodes asks every node that answers whether it can be looked at without marking the reader present
// (msg.FeatureInboxPeek). A node that cannot treats a peek as a real inbox read, which would make this
// Mac's person and every identity looked at a session on its roster, so with one in the mesh (a read may
// fall to it whenever another does not answer) the listener reads nothing and says why.
func (l *Listener) checkNodes(now time.Time) (wait bool, err error) {
	hs, err := l.src.Healths()
	if err != nil {
		return false, err
	}
	if len(hs) == 0 {
		return false, errors.New("no node answered")
	}
	l.featAt = now
	l.tooOld = ""
	for _, h := range hs {
		if !h.Has(msg.FeatureInboxPeek) {
			l.tooOld = "node " + view.OneLine(h.Node, 40) + " (" + view.OneLine(h.Version, 20) + ")"
			break
		}
	}
	if l.tooOld == "" {
		return false, nil
	}
	l.st.LastPoll = now
	l.transition(ModeWaiting, ProblemOldNodes, l.tooOld+" cannot be looked at without marking the reader present, so nothing is read until it is updated; looked at again every "+OldNodesEvery.String())
	return true, nil
}

// sweep reads what waits unread for the person and for each live session of this machine, and taps once if any
// of it is news.
func (l *Listener) sweep(now time.Time) error {
	ids := append([]string{msg.HumanOf(l.Host)}, l.sessions(now)...)
	var waiting []msg.Message
	listed := map[string]bool{}
	for _, id := range ids {
		ms, err := l.src.Peek(id)
		if err != nil {
			return err
		}
		for _, m := range ms {
			if strings.EqualFold(m.From, id) { // a session's own send, which a node does not deliver to its sender: if one did, it is not news
				continue
			}
			if !listed[m.ID] {
				listed[m.ID] = true
				waiting = append(waiting, m)
			}
		}
	}
	l.st.LastSweep = now
	if !slices.Equal(l.st.Watching, ids) {
		l.st.Watching = ids
		l.dirty = true
	}
	var news []msg.Message
	for _, m := range waiting {
		if l.eligible(m, now) {
			l.seen[m.ID] = now
			news = append(news, m)
		}
	}
	for id, at := range l.seen {
		if now.Sub(at) > seenFor {
			delete(l.seen, id)
		}
	}
	fresh := l.Heard(l.Host, news)
	if len(fresh) == 0 {
		return nil
	}
	l.st.Fresh += len(fresh)
	l.st.Taps++
	l.st.LastTap = now
	l.dirty = true
	l.Tap(l.Host, fresh)
	return nil
}

// eligible says whether m can be news here: not looked at in this run, not the person's own words (a Mac
// does not need to be told what its person wrote), not from the bus checking itself, not taken back, and not
// old. Mail from another session of this machine is news: the tap for it is the faint `local` one
// (client.TapArrivals), told apart from mail of other machines by the machine name the tap is given.
func (l *Listener) eligible(m msg.Message, now time.Time) bool {
	switch {
	case l.wasSeen(m.ID):
		return false
	case m.Retracted != nil || m.IsTest() || msg.IsProbe(m.From):
		return false
	case msg.HostOf(m.From) == l.Host && msg.IsHuman(m.From):
		return false
	}
	return now.Sub(m.At) <= FreshFor
}

func (l *Listener) wasSeen(id string) bool {
	_, ok := l.seen[id]
	return ok
}

// sessions is the sessions of this machine heard from within msg.RoleLive, newest first and at most
// MaxSessions. It is asked at every sweep, and a sweep only happens when the node says something arrived, so a
// session that started a moment ago is looked at for the mail that just came. The person (<host>/human) is read
// separately, and a join probe is no session. A roster that cannot be read leaves the last list in place: the
// person's mail is still read.
func (l *Listener) sessions(now time.Time) []string {
	es, err := l.src.RosterSince(now.Add(-msg.RoleLive))
	if err != nil {
		return l.live
	}
	sort.SliceStable(es, func(i, j int) bool { return es[i].Seen.After(es[j].Seen) })
	l.live = l.live[:0:0]
	for _, e := range es {
		if len(l.live) == MaxSessions {
			break
		}
		if msg.HostOf(e.Me) != l.Host || !strings.Contains(e.Me, "/") || !msg.ValidIdentity(e.Me) || msg.IsProbe(e.Me) || msg.IsHuman(e.Me) ||
			now.Sub(e.Seen) > msg.RoleLive || slices.Contains(l.live, e.Me) {
			continue
		}
		l.live = append(l.live, e.Me)
	}
	return l.live
}

// succeed records a look that went through.
func (l *Listener) succeed(now time.Time) {
	l.fails, l.lastErr = 0, nil
	l.st.Rounds++
	l.st.LastPoll = now
	l.transition(ModeListening, "", "")
}

// fail records a look that did not, and returns how long to wait: doubling from BackoffFirst to BackoffMax
// with jitter, never faster; a token that is missing or refused and a mesh with no address wait the longest,
// because only a person can fix them. It is said once, when it starts, and stays in `listen status`.
func (l *Listener) fail(now time.Time, err error) time.Duration {
	l.fails++
	l.lastErr = err
	l.st.Failures++
	l.st.LastError = view.OneLine(err.Error(), 200)
	l.st.LastErrorAt = now
	l.dirty = true
	d := BackoffFirst
	for i := 1; i < l.fails && d < BackoffMax; i++ {
		d *= 2
	}
	d = min(d, BackoffMax)
	var se *client.StatusError
	switch {
	case errors.Is(err, ErrNoToken) || client.IsRejected(err):
		l.src, d = nil, BackoffMax // the next look builds the client again, so a token put right meanwhile is found
		l.transition(ModeBackoff, ProblemToken, "the token is missing or the nodes refuse it, so nothing is read; looked at again every "+BackoffMax.String()+": "+l.st.LastError)
	case errors.Is(err, client.ErrNoURL):
		l.src, d = nil, BackoffMax
		l.transition(ModeBackoff, ProblemNoNodes, "no node address is set, so nothing is read; looked at again every "+BackoffMax.String()+": "+l.st.LastError)
	default:
		if errors.As(err, &se) && se.RetryAfter > d {
			d = min(se.RetryAfter, 10*time.Minute)
		}
		l.transition(ModeBackoff, "", "the mesh did not answer, so nothing is read; trying again with growing gaps up to "+BackoffMax.String()+": "+l.st.LastError)
	}
	return l.jitter(d)
}

// jitter spreads d by up to 20% either way, so Macs that start together do not ask together, and never
// beyond BackoffMax.
func (l *Listener) jitter(d time.Duration) time.Duration {
	return min(time.Duration(float64(d)*(0.8+0.4*l.Rand())), max(d, BackoffMax))
}

// transition records what the listener is doing, and says so when that changed.
func (l *Listener) transition(mode Mode, problem, note string) {
	prev := l.st.Mode
	changed := prev != mode || l.st.Problem != problem
	l.st.Mode, l.st.Problem, l.st.Note = mode, problem, note
	if !changed {
		return
	}
	l.dirty = true
	if l.Logf == nil {
		return
	}
	switch {
	case mode == ModeListening && prev == ModeBackoff:
		l.Logf("the mesh answers again")
	case mode == ModeListening && prev == ModeWaiting:
		l.Logf("the nodes can be looked at now")
	case mode == ModeListening:
		l.Logf("listening")
	case note != "":
		l.Logf("%s", note)
	}
}

// flush hands the state on when it changed, or when it was last handed on a while ago.
func (l *Listener) flush(now time.Time, force bool) {
	if l.Save == nil || !(force || l.dirty || now.Sub(l.savedAt) >= heartbeat) {
		return
	}
	l.dirty = false
	l.savedAt = now
	st := l.st
	st.Updated = now
	st.Watching = slices.Clone(st.Watching)
	l.Save(st)
}
