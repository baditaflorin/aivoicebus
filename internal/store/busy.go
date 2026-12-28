package store

import (
	"time"

	"github.com/baditaflorin/aivoicebus/internal/msg"
)

// A session with work of its own in hand (a task it claimed and is at, or a lease) is offered a new task
// only when no other session is about to take it: showing it one costs it a model request to say no.

// claimsKept bounds the claims remembered for one session.
const claimsKept = 16

// indexClaimLocked notes claim i (m) for the session that made it.
func (s *Store) indexClaimLocked(i int, m msg.Message) {
	if m.Kind != msg.KindClaim || m.Re == "" || s.forged[m.ID] {
		return
	}
	c := append(s.claimed[m.From], i)
	s.claimed[m.From] = c[max(len(c)-claimsKept, 0):]
}

// yieldBusyLocked moves the busy sessions of tiers behind every other one, when one of the others is
// about to read it (msg.OfferTier 0 to 2: listening, prompted or open). Otherwise nothing changes: a
// task is shown to a busy session before it is shown to nobody. A session that declares offers=all
// stands where it would anyway.
func (s *Store) yieldBusyLocked(tiers map[string]int, now time.Time) {
	var holds map[string]bool
	var busy []string
	ready := false
	for k, t := range tiers {
		if holds == nil {
			holds = s.leaseHoldersLocked(now)
		}
		switch {
		case s.seen[k].labels[msg.OffersLabel] != msg.OffersAll && (holds[k] || s.atTaskLocked(k, now)):
			busy = append(busy, k)
		case t <= msg.OfferReadySoon:
			ready = true
		}
	}
	if ready {
		for _, k := range busy {
			tiers[k] += msg.OfferBusyTiers
		}
	}
}

// leaseHoldersLocked is who holds a lease on work now: a record kept as a lease (msg.IsRecordKey) is no work.
func (s *Store) leaseHoldersLocked(now time.Time) map[string]bool {
	var live []msg.Lease
	for _, i := range s.leases {
		m := s.msgs[i]
		if l, ok := msg.LeaseOf(m); ok && !msg.IsRecordKey(l.Key) && l.Until.After(now) && !s.forged[m.ID] && !s.retractedLocked(m.ID, m.From) {
			live = append(live, l)
		}
	}
	out := map[string]bool{}
	for _, h := range msg.Holders(live) {
		out[h.By] = true
	}
	return out
}

// atTaskLocked reports whether session k has a task in progress: one it holds that is not done, that
// it has neither answered nor ended, and in whose thread it said something within msg.OfferBusyFor.
func (s *Store) atTaskLocked(k string, now time.Time) bool {
	for _, i := range s.claimed[k] {
		c := s.msgs[i]
		t, ok := s.byIDLocked(c.Re)
		if !ok || t.Kind != msg.KindTask || t.Expired(now) || s.retractedLocked(c.ID, c.From) {
			continue
		}
		if owner, taken := s.taskOwnerLocked(t); !taken || owner.From != k {
			continue
		}
		if _, done := s.taskDoneLocked(t); done {
			continue
		}
		var last time.Time
		over := false
		for _, j := range s.threads[t.Thread] {
			w := s.msgs[j]
			if w.From != k || s.retractedLocked(w.ID, w.From) {
				continue
			}
			over = over || (w.Kind == msg.KindAnswer || w.Kind == msg.KindEnd) && !w.At.Before(c.At)
			if w.At.After(last) {
				last = w.At
			}
		}
		if !over && now.Sub(last) < msg.OfferBusyFor {
			return true
		}
	}
	return false
}
