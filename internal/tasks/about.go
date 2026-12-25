package tasks

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/baditaflorin/aivoicebus/internal/client"
	"github.com/baditaflorin/aivoicebus/internal/msg"
	"github.com/baditaflorin/aivoicebus/internal/outbox"
	"github.com/baditaflorin/aivoicebus/internal/view"
)

// What a question to a group asks about (send --about, aivoicebus_send about), answered from what the bus already
// records, so that no session is woken to say it: a live lease on the key (who is on it) and the owner record of
// the subject (who answers for it). The subject is the sender's own word; nothing is guessed from the text. Only
// what is certain holds a question back: a holder the target reaches who is there now, or an owner a message
// would reach. Anything less is said beside the send, and the question goes.

const (
	maxAnswers   = 5   // holders named; the rest are counted
	maxAboutNote = 120 // runes of a lease's note
)

// aboutSubject is a lease key or a glob of them (msg.ValidLeaseKey plus * and ?).
var aboutSubject = regexp.MustCompile(`^[A-Za-z0-9._:/@+*?-]{1,120}$`)

// Recorded is what About found.
type Recorded struct {
	Subject string
	Answers []string // what already answers the question; none: send it
	Ask     []string // whom a follow-up goes to instead of the group: a holder, owner:SUBJECT
	Notes   []string // what was looked at and did not hold the message back
}

// About looks up subject for a message of kind and prio from me to the target to. A target that is not a group
// is not looked at. The only error is a subject that cannot name anything: a lookup that fails is a note, and
// the message goes.
func About(c *client.Client, me, subject, to, kind, prio string, now time.Time) (Recorded, error) {
	subject = strings.TrimSpace(subject)
	if len(subject) >= len(msg.OwnerPrefix) && strings.EqualFold(subject[:len(msg.OwnerPrefix)], msg.OwnerPrefix) {
		subject = subject[len(msg.OwnerPrefix):]
	}
	r := Recorded{Subject: subject}
	if !aboutSubject.MatchString(subject) {
		return r, outbox.Usagef("about takes one lease key or owner subject (deploy:prod, service:gateway) or a glob of lease keys (deploy:*): run it again with one")
	}
	to, err := outbox.ExpandTarget(to)
	if err != nil || !askedGroup(to) { // a target that does not expand is refused by the send itself
		return r, nil
	}
	if !strings.EqualFold(kind, msg.KindQuestion) {
		r.Notes = append(r.Notes, "about holds back a question only (kind question), so this is sent as it is")
		return r, nil
	}
	read := r.leases(c, me, to, now)
	r.owner(c, me, to, prio, now)
	if read && len(r.Answers) == 0 && len(r.Notes) == 0 {
		r.Notes = append(r.Notes, fmt.Sprintf("no held lease or owner record answers for %s, so it is sent", subject))
	}
	return r, nil
}

// askedGroup reports whether to names an audience. An owner target, a role alias and a session named without its
// machine are each one session, though they are written like a machine or a selector.
func askedGroup(to string) bool {
	if _, ok := msg.OwnerSubjectOf(to); ok {
		return false
	}
	if _, ok := msg.IsRoleAlias(to); ok {
		return false
	}
	return to != "" && msg.IsBroadcast(to) && !outbox.BareSession(to)
}

// leases adds who holds a lease on the subject, and reports whether the leases could be read.
func (r *Recorded) leases(c *client.Client, me, to string, now time.Time) bool {
	live, err := c.Leases()
	if err != nil {
		r.Notes = append(r.Notes, fmt.Sprintf("the leases could not be read (%v), so it is sent", err))
		return false
	}
	var held []msg.Lease
	for _, h := range msg.Holders(live) {
		if h.By != me && !msg.IsOwnerKey(h.Key) && msg.MatchKey(r.Subject, h.Key) {
			held = append(held, h)
		}
	}
	if len(held) == 0 {
		if !strings.ContainsAny(r.Subject, "*?") {
			for _, h := range msg.AlikeLeases(live, r.Subject, me) { // another spelling is not the key asked about
				r.Notes = append(r.Notes, "a lease on a key like it, "+leaseSaid(h, now)+" (not the key you named, so it is sent)")
			}
		}
		return true
	}
	roster, err := c.RosterAll()
	if err != nil {
		roster = nil // nobody can be said to be there, so nothing is held back
	}
	more := 0
	for _, h := range held {
		if why := notAsked(roster, h.By, to, now); why != "" {
			r.Notes = append(r.Notes, leaseSaid(h, now)+" ("+why+", so it does not hold the question back)")
			continue
		}
		if len(r.Answers) == maxAnswers {
			more++
			continue
		}
		r.Answers = append(r.Answers, leaseSaid(h, now))
		if !slices.Contains(r.Ask, h.By) {
			r.Ask = append(r.Ask, h.By)
		}
	}
	if more > 0 {
		r.Answers = append(r.Answers, fmt.Sprintf("+%d more: `aivoicebus lease list`", more))
	}
	return true
}

// leaseSaid is a lease in a line. Its note and holder are a peer's words.
func leaseSaid(h msg.Lease, now time.Time) string {
	line := fmt.Sprintf("%s is held by %s for %s more", h.Key, view.Name(h.By, msg.MaxIdentity), msg.SpanWords(h.Until.Sub(now)))
	if h.Note != "" {
		line += ": " + view.OneLine(h.Note, maxAboutNote)
	}
	return line
}

// notAsked is why the holder by does not answer for the group to, "" when it does: it is one of the sessions the
// message would reach and it is there now. A lease can outlast its session, so one that went quiet answers nothing.
func notAsked(roster []msg.RosterEntry, by, to string, now time.Time) string {
	for _, e := range roster {
		if e.Me != by {
			continue
		}
		switch {
		case !msg.MatchesLabeled(to, e.Me, e.Labels):
			return "not one of the sessions asked"
		case !e.Listening && now.Sub(e.Seen) > outbox.LiveWithin:
			return "its holder was last seen " + msg.SpanWords(now.Sub(e.Seen)) + " ago"
		}
		return ""
	}
	return "its holder is not on the roster"
}

// owner adds the recorded owner of the subject, when a message to owner:SUBJECT would reach a narrower target
// than to. A glob or a key an owner record cannot have has no owner.
func (r *Recorded) owner(c *client.Client, me, to, prio string, now time.Time) {
	subject := strings.ToLower(r.Subject)
	if msg.ValidOwnerLookup(subject) != nil {
		return
	}
	route, err := RouteOwner(c, subject, me, OwnerRouteOpts{Urgent: strings.EqualFold(prio, msg.PrioUrgent)})
	switch {
	case errors.Is(err, msg.ErrNoOwner):
	case err != nil:
		r.Notes = append(r.Notes, fmt.Sprintf("the owner record did not hold it back (%v), so it is sent", err))
	case route.Person:
		r.Notes = append(r.Notes, fmt.Sprintf("an owner of %s is recorded on %s, but no session there can be asked now, so it is sent (`aivoicebus owner get %s`)", subject, view.Name(route.Machine, msg.MaxIdentity), subject))
	case route.To == to: // the group asked is the owner already
	default:
		r.Answers = append(r.Answers, route.Res.Line(now))
		r.Ask = append(r.Ask, msg.OwnerPrefix+subject)
	}
}

// Refusal is what the sender of a held question reads: what answers it, whom to ask alone (ask is a command with
// %s for the target) and how to ask the whole group all the same.
func (r Recorded) Refusal(ask, anyway string) string {
	var b strings.Builder
	b.WriteString("not sent: the bus already records what you ask, so nobody was woken for it")
	for _, a := range r.Answers {
		b.WriteString("\n  " + a)
	}
	for _, to := range r.Ask {
		b.WriteString("\n  to ask only them: " + fmt.Sprintf(ask, view.Name(to, msg.MaxIdentity)))
	}
	b.WriteString("\n  to ask everyone you named anyway: " + anyway)
	return b.String()
}
