package viewer

import (
	"crypto/sha256"
	"sort"
	"time"

	"github.com/baditaflorin/aivoicebus/internal/msg"
)

// Traffic is the machine-by-machine view of the board: who sent how much to whom (a matrix per
// window), and every message as an arrow between machines in time order (events, which the page also
// replays). It is built from what the viewer's replica already holds, as pure functions of that data:
// no request goes out, and no message body leaves this file (an event is addressing, kind, priority and
// times, never text), so the page shows no more than the conversation list does.
//
// Counting (docs/reference.md repeats this; the page states it under the matrix):
//   - One message is counted once for the machine its address names: `host/tool.session`, `host/tool`,
//     `host/*` or `host`. A message to a session on its own machine lands on the diagonal.
//   - A broadcast (`all`, `*/tool`, a selector) names no machine, and the roster of today says nothing about
//     who it reached back then. It is counted once for every machine where a session has read it (the
//     read receipts the replica holds), and once in the sender's "unread" count while nobody has.
//     Row totals can therefore exceed the messages sent; Sent is the number of messages.
//   - A lease is a note to the mesh, not a conversation, and is left out, as it is on the conversation list.
//
// Time to first read is measured as the first read receipt of a session on the receiving machine minus
// the message's own timestamp. Both are stamped by nodes, so clock skew between nodes can make it
// negative (such a sample is dropped, not clamped), and it measures how long until a session looked at the
// message, which for an idle session is hours: it is not network latency.
type Traffic struct {
	Now     time.Time      `json:"now"`
	Hosts   []string       `json:"hosts"` // every machine seen as a sender, a recipient or on the roster, sorted
	Windows []TrafficCount `json:"windows"`
	// Events are the messages of the longest window, oldest first, with fan-out copies collapsed into one.
	Events []TrafficEvent `json:"events"`
	// Omitted is how many older events were left out of Events to keep the answer small; the counts
	// in Windows still include them.
	Omitted int `json:"omitted,omitempty"`
}

// Window is one of the spans a matrix is counted over.
type Window struct {
	Key   string
	Label string
	Span  time.Duration
}

// TrafficWindows are the spans offered, shortest first; the last one bounds Traffic.Events.
var TrafficWindows = []Window{
	{"1h", "last hour", time.Hour},
	{"24h", "last 24 hours", 24 * time.Hour},
	{"7d", "last 7 days", 7 * 24 * time.Hour},
}

// TrafficCount is the matrix of one window, sparse: only the pairs that exchanged something.
type TrafficCount struct {
	Key      string        `json:"key"`
	Label    string        `json:"label"`
	Since    time.Time     `json:"since"`
	Messages int           `json:"messages"` // messages sent in the window
	Cells    []TrafficCell `json:"cells"`
	Senders  []TrafficSent `json:"senders"`
}

// TrafficCell is one sender machine to one recipient machine.
type TrafficCell struct {
	From      string `json:"from"`
	To        string `json:"to"`
	N         int    `json:"n"`                   // messages counted for this pair (see Traffic)
	Withdrawn int    `json:"withdrawn,omitempty"` // of them, withdrawn by their sender
	// Reads is how many of them have a time to first read, and MedianReadMs the median of those: the
	// first read receipt of a session on the receiving machine minus the message's own time.
	Reads        int    `json:"reads,omitempty"`
	MedianReadMs *int64 `json:"median_read_ms,omitempty"`
}

// TrafficSent is what one sender machine sent in the window: how many messages (each once, however
// many machines it reached), how many were broadcasts nobody has read, and how many it withdrew.
type TrafficSent struct {
	Host      string `json:"host"`
	Sent      int    `json:"sent"`
	Unread    int    `json:"unread,omitempty"`
	Withdrawn int    `json:"withdrawn,omitempty"`
}

// Hop is a message arriving at one machine. N is how many copies of a fanned-out message went there.
type Hop struct {
	Host   string `json:"host"`
	N      int    `json:"n"`
	ReadMs *int64 `json:"read_ms,omitempty"` // time to first read, see Traffic
}

// TrafficEvent is one message, or the copies of one message sent to several sessions, as an arrow.
type TrafficEvent struct {
	ID     string    `json:"id"`
	Thread string    `json:"thread"`
	At     time.Time `json:"at"`
	From   string    `json:"from"`   // sender machine
	Sender string    `json:"sender"` // sender identity
	To     string    `json:"to"`     // the address as written
	Kind   string    `json:"kind,omitempty"`
	Prio   string    `json:"prio"`
	Reply  bool      `json:"reply,omitempty"`
	Copies int       `json:"copies"`
	Hops   []Hop     `json:"hops"`
	// Audience: a broadcast, which names no machine; its hops are the machines that read it so far.
	Audience  bool       `json:"audience,omitempty"`
	Unread    bool       `json:"unread,omitempty"` // a broadcast nobody has read
	Withdrawn *time.Time `json:"withdrawn,omitempty"`
}

// maxEvents bounds Traffic.Events: a week of a busy mesh is thousands of messages, and the page
// keeps them all in memory to replay them.
const maxEvents = 4000

// sent is one message resolved to machines.
type sent struct {
	m        msg.Message
	from     string
	audience bool
	hops     []Hop // N is 1 on each
}

// addressedHost is the machine an address names, and false for an audience that names none.
func addressedHost(to string) (string, bool) {
	if to == "all" || msg.IsSelector(to) {
		return "", false
	}
	h := msg.HostOf(to)
	if h == "" || h == "*" {
		return "", false
	}
	return h, true
}

// readMs is the time from a message's own time to a read receipt, in milliseconds, or nil when it is
// negative (the nodes that stamped the two disagree on the time): such a sample is dropped, not clamped.
func readMs(sentAt, readAt time.Time) *int64 {
	d := readAt.Sub(sentAt).Milliseconds()
	if d < 0 {
		return nil
	}
	return &d
}

// resolve turns a message into the machines it reached, from the reads the replica holds.
func resolve(m msg.Message, reads []msg.Receipt, showHidden bool) sent {
	s := sent{m: m, from: clean(msg.HostOf(m.From), nameShown)}
	if host, direct := addressedHost(m.To); direct {
		h := Hop{Host: clean(host, nameShown), N: 1}
		for _, r := range reads { // earliest first
			if msg.HostOf(r.By) == host {
				h.ReadMs = readMs(m.At, r.At)
				break
			}
		}
		s.hops = []Hop{h}
		return s
	}
	s.audience = true
	at := map[string]int{}
	for _, r := range reads {
		if r.By == m.From || (!showHidden && Automated(r.By)) {
			continue
		}
		host := clean(msg.HostOf(r.By), nameShown)
		if host == "" {
			continue
		}
		if _, seen := at[host]; seen {
			continue // reads are earliest first: this machine's first read is already in
		}
		at[host] = len(s.hops)
		s.hops = append(s.hops, Hop{Host: host, N: 1, ReadMs: readMs(m.At, r.At)})
	}
	sort.Slice(s.hops, func(i, j int) bool { return s.hops[i].Host < s.hops[j].Host })
	return s
}

// hiddenTraffic reports whether the page leaves a message out by default: an automation identity
// (a probe, a test) talking to nobody but other automation or to a whole audience.
func hiddenTraffic(m msg.Message) bool {
	return Automated(m.From) && (!oneSession(m.To) || Automated(m.To))
}

// BuildTraffic builds the view from the messages the replica holds, the roster (which adds machines
// that were around but silent), and receipts, which says who read a message (store.Receipts). A
// message is left out when it is older than the longest window; automation traffic only with
// showHidden, as on the session and conversation lists.
func BuildTraffic(ms []msg.Message, roster []msg.RosterEntry, receipts func(id string) (msg.Receipts, bool), now time.Time, showHidden bool) Traffic {
	longest := TrafficWindows[len(TrafficWindows)-1]
	cutoff := now.Add(-longest.Span)
	ordered := make([]msg.Message, 0, len(ms))
	for _, m := range ms {
		if m.From == "" || m.Kind == msg.KindLease || m.At.Before(cutoff) || msg.IsSystemSender(m.From) || (!showHidden && hiddenTraffic(m)) {
			continue
		}
		ordered = append(ordered, m)
	}
	sort.SliceStable(ordered, func(i, j int) bool { return ordered[i].At.Before(ordered[j].At) })

	all := make([]sent, 0, len(ordered))
	hosts := map[string]bool{}
	for _, m := range ordered {
		var reads []msg.Receipt
		if rc, ok := receipts(m.ID); ok {
			reads = rc.Reads
		}
		s := resolve(m, reads, showHidden)
		all = append(all, s)
		hosts[s.from] = true
		for _, h := range s.hops {
			hosts[h.Host] = true
		}
	}
	for _, e := range roster {
		if e.Seen.Before(cutoff) || (!showHidden && Automated(e.Me)) {
			continue
		}
		if h := clean(msg.HostOf(e.Me), nameShown); h != "" {
			hosts[h] = true
		}
	}
	t := Traffic{Now: now, Hosts: []string{}, Events: []TrafficEvent{}}
	for h := range hosts {
		t.Hosts = append(t.Hosts, h)
	}
	sort.Strings(t.Hosts)
	for _, w := range TrafficWindows {
		t.Windows = append(t.Windows, count(all, w, now))
	}
	events := collapse(all)
	if len(events) > maxEvents {
		t.Omitted = len(events) - maxEvents
		events = events[t.Omitted:]
	}
	t.Events = events
	return t
}

// count is the matrix of window w: each message once for the machine it names, or once for each
// machine that read it when it names none.
func count(all []sent, w Window, now time.Time) TrafficCount {
	type pair struct{ from, to string }
	type acc struct {
		n, withdrawn int
		samples      []int64
	}
	cells := map[pair]*acc{}
	senders := map[string]*TrafficSent{}
	out := TrafficCount{Key: w.Key, Label: w.Label, Since: now.Add(-w.Span), Cells: []TrafficCell{}, Senders: []TrafficSent{}}
	for _, s := range all {
		if s.m.At.Before(out.Since) {
			continue
		}
		out.Messages++
		row := senders[s.from]
		if row == nil {
			row = &TrafficSent{Host: s.from}
			senders[s.from] = row
		}
		row.Sent++
		withdrawn := s.m.Retracted != nil
		if withdrawn {
			row.Withdrawn++
		}
		if s.audience && len(s.hops) == 0 {
			row.Unread++
		}
		for _, h := range s.hops {
			c := cells[pair{s.from, h.Host}]
			if c == nil {
				c = &acc{}
				cells[pair{s.from, h.Host}] = c
			}
			c.n++
			if withdrawn {
				c.withdrawn++
			}
			if h.ReadMs != nil {
				c.samples = append(c.samples, *h.ReadMs)
			}
		}
	}
	for p, c := range cells {
		cell := TrafficCell{From: p.from, To: p.to, N: c.n, Withdrawn: c.withdrawn, Reads: len(c.samples)}
		if len(c.samples) > 0 {
			med := median(c.samples)
			cell.MedianReadMs = &med
		}
		out.Cells = append(out.Cells, cell)
	}
	sort.Slice(out.Cells, func(i, j int) bool {
		if out.Cells[i].From != out.Cells[j].From {
			return out.Cells[i].From < out.Cells[j].From
		}
		return out.Cells[i].To < out.Cells[j].To
	})
	for _, r := range senders {
		out.Senders = append(out.Senders, *r)
	}
	sort.Slice(out.Senders, func(i, j int) bool { return out.Senders[i].Host < out.Senders[j].Host })
	return out
}

// median of a non-empty list: the middle value, or the mean of the two in the middle.
func median(xs []int64) int64 {
	s := append([]int64(nil), xs...)
	sort.Slice(s, func(i, j int) bool { return s[i] < s[j] })
	if n := len(s); n%2 == 1 {
		return s[n/2]
	}
	return (s[len(s)/2-1] + s[len(s)/2]) / 2
}

// collapse turns the messages into events, oldest first. Copies of one message sent to several
// sessions (the same sender, kind, priority and text, none a reply or withdrawn, within fanoutWindow of
// the first) become one event with several hops, the way a thread shows them (Collapse). The text is
// compared by its hash and never leaves this function.
func collapse(all []sent) []TrafficEvent {
	type key struct {
		from, kind, prio string
		body             [sha256.Size]byte
	}
	open := map[key]int{} // key -> index in out of the event still taking copies
	var out []TrafficEvent
	for _, s := range all {
		m := s.m
		kind, prio := clean(m.Kind, 16), clean(m.Priority(), 8)
		if m.Re == "" && m.Retracted == nil {
			k := key{m.From, kind, prio, sha256.Sum256([]byte(m.Body))}
			if i, ok := open[k]; ok && m.At.Sub(out[i].At) <= fanoutWindow {
				e := &out[i]
				e.Copies++
				e.Hops = mergeHops(e.Hops, s.hops)
				e.Unread = e.Audience && len(e.Hops) == 0
				if e.To != clean(m.To, nameShown) {
					e.To = "several sessions"
				}
				continue
			}
			open[k] = len(out)
		}
		e := TrafficEvent{ID: clean(m.ID, msg.MaxRef), Thread: clean(m.Thread, msg.MaxRef), At: m.At, From: s.from,
			Sender: clean(m.From, nameShown), To: clean(m.To, nameShown), Kind: kind, Prio: prio, Reply: m.Re != "", Copies: 1,
			Hops: mergeHops(nil, s.hops), Audience: s.audience}
		e.Unread = e.Audience && len(e.Hops) == 0
		if m.Retracted != nil {
			at := m.Retracted.At
			e.Withdrawn = &at
		}
		if e.Thread == "" {
			e.Thread = e.ID
		}
		out = append(out, e)
	}
	return out
}

// mergeHops adds the hops in add to into, one per machine: copies add up, and the earlier first read wins.
func mergeHops(into, add []Hop) []Hop {
	if into == nil {
		into = []Hop{}
	}
	for _, a := range add {
		merged := false
		for i := range into {
			if into[i].Host != a.Host {
				continue
			}
			into[i].N += a.N
			if a.ReadMs != nil && (into[i].ReadMs == nil || *a.ReadMs < *into[i].ReadMs) {
				v := *a.ReadMs
				into[i].ReadMs = &v
			}
			merged = true
			break
		}
		if !merged {
			into = append(into, a)
		}
	}
	sort.Slice(into, func(i, j int) bool { return into[i].Host < into[j].Host })
	return into
}
