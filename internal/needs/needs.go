// Package needs is the one list of what waits for the person: a question an agent asked
// (ask-human), an approval request, a [token hand] or any task meant for the person, an agent that
// said it is stuck, a task nobody took that was told to the person, a plain message to them, and
// what was held back from agents. Each item says how long it has waited, on which machine, who it is
// from, what it is (a safe one line) and the exact command the person types, which is printed and
// never run: answering, approving and denying stay the person's, typed in their own terminal.
//
// The list is read-only and has no notion of "settled" of its own. What the nodes still hand the
// person (Peek of <machine>/human: not read, not retracted, not expired, not settled, not replaced)
// is what waits, less the two things a client judges, a `fleet update` task for a release this
// machine already runs and a message whose done-when is met here. `status`, the hooks, the viewer and
// `aivoicebus needs` all classify and filter with this package, so they cannot disagree.
package needs

import (
	"fmt"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/baditaflorin/aivoicebus/internal/msg"
	"github.com/baditaflorin/aivoicebus/internal/release"
	"github.com/baditaflorin/aivoicebus/internal/view"
)

// What an item is. A word each, in the order a summary names them.
const (
	KindApproval  = "approval"  // a write-mode worker's task or a token install, decided with the approver key
	KindToken     = "token"     // a [token hand] task: it replaces this machine's credential
	KindQuestion  = "question"  // ask-human: an agent asks and waits
	KindStuck     = "stuck"     // an agent says it is blocked and asked for the person
	KindTask      = "task"      // any other task meant for the person (task --person)
	KindEscalated = "escalated" // a task nobody took, told to the person (msg.EscalationID)
	KindMessage   = "message"   // a plain message to the person
	KindHeld      = "held"      // kept from agents on this machine, for the person to review
	KindProposal  = "proposal"  // an agent's proposal, approved or rejected with the approver key
)

// Kinds are the kinds in summary order.
var Kinds = []string{KindApproval, KindToken, KindQuestion, KindStuck, KindTask, KindEscalated, KindProposal, KindMessage, KindHeld}

// SubjectRunes is the longest subject an item carries: less than the 160 characters of a hook's
// whole person line, so no display shows more of a peer's words than the existing ones do.
const SubjectRunes = 100

// MaxItems bounds what one list carries (a hostile sender can address as many machines as it likes).
const MaxItems = 500

// Command is one command line for the person. It is text to type in their own terminal; nothing in
// this program runs it, offers to run it for an agent, or works around the refusal agents get.
type Command struct {
	Do  string `json:"do"`  // a verb: answer, approve, deny, install, claim, done, read, review, unhold
	Run string `json:"run"` // the whole command line
}

// Item is one thing that waits for a person.
type Item struct {
	ID      string `json:"id"` // the message id every command takes (a held share's id is its version's)
	Thread  string `json:"thread,omitempty"`
	Kind    string `json:"kind"`
	Machine string `json:"machine"` // whose person it waits for
	// Here is true when Machine is the machine that ran this: the commands are typed here. Otherwise
	// they are typed on Machine.
	Here    bool       `json:"here,omitempty"`
	From    string     `json:"from,omitempty"` // the sending session as a reader is shown it ("" for held)
	At      time.Time  `json:"at"`
	AgeSec  int64      `json:"age_seconds"`
	Prio    string     `json:"prio,omitempty"`
	Subject string     `json:"subject"`           // safe: one line, sanitised, cut; peer text is quoted
	Choices []string   `json:"choices,omitempty"` // a question's offered answers
	Expires *time.Time `json:"expires,omitempty"` // when it stops being delivered, when the sender set one
	// Held is true for a message agents are not shown (see `aivoicebus held`).
	Held     bool      `json:"held,omitempty"`
	Commands []Command `json:"commands"`
}

// Options say how to read a list.
type Options struct {
	Now     time.Time
	Release string // the release this machine runs: a fleet-update task for it or an older one is done
	Here    string // the machine that ran this ("" in the viewer, which is none)
	// Agent is true for a session an agent drives: what is held from agents is not described, only counted.
	Agent bool
	// Local judges what only this machine can: a message whose done-when is met here (wants.Split). It is
	// applied to Here's own list and to no other machine's, whose state is not known.
	Local func([]msg.Message) []msg.Message
}

// Waiting is ms (what the nodes still hand the person) less what is not the person's or is done:
// a retracted message, a message that is not for a person at all (PersonOnly), and a `fleet update`
// task for a release this machine already runs. The one filter status, the hooks, the viewer and
// `needs` share.
func Waiting(ms []msg.Message, rel string) []msg.Message {
	out := make([]msg.Message, 0, len(ms))
	decided := map[string]bool{} // proposals whose decision is here too: decided on another machine
	for _, m := range ms {
		if msg.IsProposalDecision(m) {
			decided[m.Re] = true
		}
	}
	for _, m := range ms {
		if m.Retracted != nil || !msg.PersonOnly(m) || UpdateDone(m, rel) {
			continue
		}
		// A proposal is one item until it is decided; what is said about it later is not another.
		if msg.IsProposalDecision(m) || msg.IsProposalEvidence(m) || (msg.IsProposal(m) && decided[m.ID]) {
			continue
		}
		out = append(out, m)
	}
	return out
}

// UpdateDone reports whether m is a `fleet update` task (msg.UpdateTaskRelease) for a release this
// machine, which runs rel, already runs: what it asked for is done, so it waits for nobody.
func UpdateDone(m msg.Message, rel string) bool {
	v := msg.UpdateTaskRelease(m)
	return v != "" && release.ValidVersion(rel) && !release.Newer(v, rel)
}

// Classify is what kind of thing m is, for a message already known to wait for the person. The tags this
// program writes decide, never the rest of the text: the first match wins, as the sounds' table does
// (an escalation, a stuck agent, what must be answered, then a task).
func Classify(m msg.Message) string {
	line, _, _ := strings.Cut(strings.TrimSpace(m.Body), "\n")
	switch {
	case msg.IsEscalation(m), msg.IsLapse(m):
		return KindEscalated
	case msg.IsStuck(m.Body):
		return KindStuck
	case strings.HasPrefix(line, msg.ApprovalTag):
		return KindApproval
	case strings.HasPrefix(m.Body, msg.AskPrefix):
		return KindQuestion
	case strings.HasPrefix(line, msg.TokenHandTag):
		return KindToken
	case msg.IsProposal(m):
		return KindProposal
	case m.Kind == msg.KindTask:
		return KindTask
	}
	return KindMessage
}

// FromMessages is the items for ms, what the nodes handed host's person (Peek of host/human), after
// Waiting: oldest first. A message already past its expiry is left out, as a node leaves it out.
func FromMessages(host string, ms []msg.Message, o Options) []Item {
	rel := ""
	if o.Here != "" && strings.EqualFold(host, o.Here) { // this machine's release and state say nothing of another's
		rel = o.Release
		if o.Local != nil {
			ms = o.Local(ms)
		}
	}
	var items []Item
	for _, m := range Waiting(ms, rel) {
		if m.Exp != nil && !o.Now.IsZero() && !m.Exp.After(o.Now) {
			continue
		}
		items = append(items, item(host, m, o))
	}
	Sort(items)
	return items
}

func item(host string, m msg.Message, o Options) Item {
	kind := Classify(m)
	it := Item{
		ID: m.ID, Thread: view.OneLine(m.Thread, msg.MaxRef), Kind: kind, Machine: view.Name(host, msg.MaxIdentity),
		Here: o.Here != "" && strings.EqualFold(host, o.Here),
		From: view.Name(m.From, msg.MaxIdentity), At: m.At.UTC(), Prio: m.Priority(),
		Subject: subject(kind, m), Expires: m.Exp,
	}
	if it.Prio == msg.PrioAsk { // the default: said only when it differs
		it.Prio = ""
	}
	if kind == KindQuestion {
		it.Choices = msg.AskChoices(m.Body)
	}
	if !o.Now.IsZero() {
		it.AgeSec = max(int64(o.Now.Sub(m.At).Seconds()), 0)
	}
	it.Commands = commands(kind, m.ID)
	if msg.IsLapse(m) { // the node made this line up: there is no thread under its own id, only the task's
		it.Commands = []Command{{"read", "aivoicebus thread " + m.Re}, {"done", "aivoicebus done " + m.ID}}
	}
	return it
}

// subject is what an item is about, safe to print: fixed words for a [token hand] and an approval
// (their text is never quoted, as the hooks never quote it), a stand-in sentence for a message that is
// sealed for another machine or held from agents, else the first line of the sender's words with the
// tag this program put on it taken off, on one line, cut to SubjectRunes.
func subject(kind string, m msg.Message) string {
	switch kind {
	case KindToken:
		return "a [token hand] task: it replaces this machine's token"
	case KindApproval:
		return "an approval request"
	}
	if _, replaced := view.Shown(m); replaced {
		return view.Gist(m, SubjectRunes)
	}
	if msg.IsExpiredLapse(m) {
		return view.OneLine("task "+view.OneLine(m.Re, msg.MaxRef)+" expired: nobody took it, so it was not done", SubjectRunes)
	}
	if kind == KindEscalated {
		s := "nobody took task " + view.OneLine(m.Re, msg.MaxRef)
		if _, rest, ok := strings.Cut(m.Body, `It says: "`); ok {
			// the sender's words, quoted by tasks.EscalationBody; the whole subject stays within SubjectRunes
			if room := SubjectRunes - utf8.RuneCountInString(s) - 5; room >= 10 {
				if q, _, _ := strings.Cut(rest, `"`); q != "" {
					s += `: "` + view.OneLine(view.Sanitise(q), room) + `"`
				}
			}
		}
		return view.OneLine(s, SubjectRunes)
	}
	g := view.Gist(m, SubjectRunes+40)
	for _, tag := range []string{msg.PersonTag, msg.AskPrefix, msg.StuckPrefix, msg.ProposalTag} {
		g = strings.TrimSpace(strings.TrimPrefix(g, strings.TrimSpace(tag)))
	}
	return view.OneLine(g, SubjectRunes)
}

// commands are the lines the person types for an item of kind, in the order to try them. They
// mirror msg.PersonStep, which the hooks print (a test keeps the two together).
func commands(kind, id string) []Command {
	read := Command{"read", "aivoicebus thread " + id}
	switch kind {
	case KindQuestion, KindStuck:
		return []Command{{"answer", "aivoicebus answer " + id}, read}
	case KindApproval:
		return []Command{{"approve", "aivoicebus approve " + id}, {"deny", "aivoicebus deny " + id}, read}
	case KindToken:
		return []Command{{"install", "aivoicebus token install " + id}, read}
	case KindTask:
		return []Command{{"claim", "aivoicebus claim " + id}, {"done", "aivoicebus done " + id}, read}
	case KindHeld:
		return []Command{{"review", "aivoicebus held"}, {"unhold", "aivoicebus unhold " + id}}
	case KindProposal:
		return []Command{{"approve", "aivoicebus proposal approve " + id}, {"reject", "aivoicebus proposal reject " + id}, {"read", "aivoicebus proposal show " + id}}
	}
	return []Command{read, {"done", "aivoicebus done " + id}} // escalated, a plain message
}

// HeldRecord is one message or shared file kept from agents, as `aivoicebus held` lists it.
type HeldRecord struct {
	ID     string
	Reason string // what msg.HoldReason said (the program's words, a peer's machine name in one)
	At     time.Time
	Share  bool // a version in a thread's shared space
	Thread string
}

// FromHeld is the held items for host's person. An agent is not told why or what: only that something
// is held and where the person reviews it (`held` itself refuses an agent's session, as it shows the
// text that was kept from agents).
func FromHeld(host string, hs []HeldRecord, o Options) []Item {
	var items []Item
	for _, h := range hs {
		sub := "held back from agents: " + view.OneLine(h.Reason, SubjectRunes)
		if h.Share {
			sub = "a shared file held back from agents: " + view.OneLine(h.Reason, SubjectRunes)
		}
		if o.Agent {
			sub = "something held back from agents (the user reviews it with `aivoicebus held`)"
		}
		it := Item{ID: view.OneLine(h.ID, msg.MaxRef), Thread: view.OneLine(h.Thread, msg.MaxRef), Kind: KindHeld, Machine: view.Name(host, msg.MaxIdentity),
			Here: o.Here != "" && strings.EqualFold(host, o.Here), At: h.At.UTC(), Subject: sub, Held: true}
		if !o.Now.IsZero() {
			it.AgeSec = max(int64(o.Now.Sub(h.At).Seconds()), 0)
		}
		it.Commands = commands(KindHeld, it.ID)
		items = append(items, it)
	}
	return items
}

// Merge puts a held record's message together with the item the nodes' list already has for it (a
// held question is one thing, not two): the held flag goes on the item, and a record with no item of its own stays.
func Merge(items, held []Item) []Item {
	byID := map[string]int{}
	for i, it := range items {
		byID[it.Machine+"/"+it.ID] = i
	}
	for _, h := range held {
		if i, ok := byID[h.Machine+"/"+h.ID]; ok {
			items[i].Held = true
			continue
		}
		items = append(items, h)
	}
	Sort(items)
	return items
}

// Sort puts the oldest first (ties by machine then id, so a list is stable).
func Sort(items []Item) {
	sort.SliceStable(items, func(i, j int) bool {
		a, b := items[i], items[j]
		switch {
		case !a.At.Equal(b.At):
			return a.At.Before(b.At)
		case a.Machine != b.Machine:
			return a.Machine < b.Machine
		}
		return a.ID < b.ID
	})
}

// Within keeps the items that arrived within d of now (d <= 0: all) and counts the older ones left
// out. It goes by the time itself, not by AgeSec, which is cut to whole seconds. An item with no
// time is kept: nothing says it is old.
func Within(items []Item, d time.Duration, now time.Time) (kept []Item, older int) {
	if d <= 0 {
		return items, 0
	}
	for _, it := range items {
		if !it.At.IsZero() && now.Sub(it.At) > d {
			older++
			continue
		}
		kept = append(kept, it)
	}
	return kept, older
}

// Count is how many items there are of each kind.
func Count(items []Item) map[string]int {
	n := map[string]int{}
	for _, it := range items {
		n[it.Kind]++
	}
	return n
}

// Summary is "3 wait for the person: 1 approval, 2 questions, the oldest 2h ago", "" for none. It
// is the one line `status` shows, and the head of `needs`.
func Summary(items []Item) string { return SummaryOf(Count(items), Oldest(items)) }

// SummaryOf is Summary from counts by kind and the greatest age in seconds (status counts ids, not items).
func SummaryOf(n map[string]int, oldest int64) string {
	total := 0
	var parts []string
	for _, k := range Kinds {
		if n[k] > 0 {
			total += n[k]
			parts = append(parts, plural(k, n[k]))
		}
	}
	if total == 0 {
		return ""
	}
	verb := "wait"
	if total == 1 {
		verb = "waits"
	}
	return fmt.Sprintf("%d %s for the person: %s; the oldest %s ago", total, verb, strings.Join(parts, ", "), Age(oldest))
}

func plural(kind string, n int) string {
	word := kind
	switch kind {
	case KindQuestion, KindApproval, KindToken, KindTask, KindMessage, KindProposal:
		if n != 1 {
			word += "s"
		}
	case KindStuck:
		word = "stuck agent"
		if n != 1 {
			word += "s"
		}
	case KindEscalated:
		word = "untaken task"
		if n != 1 {
			word += "s"
		}
	case KindHeld:
		word = "held from agents"
	}
	return fmt.Sprintf("%d %s", n, word)
}

// Oldest is the greatest age among items, in seconds.
func Oldest(items []Item) int64 {
	var o int64
	for _, it := range items {
		o = max(o, it.AgeSec)
	}
	return o
}

// Age is a span in seconds as a short word: 45s, 12m, 2h14m, 3d4h.
func Age(sec int64) string {
	d := time.Duration(sec) * time.Second
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds", sec)
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d/time.Minute))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh%02dm", int(d/time.Hour), int(d%time.Hour/time.Minute))
	}
	return fmt.Sprintf("%dd%dh", int(d/(24*time.Hour)), int(d%(24*time.Hour)/time.Hour))
}
