package msg

import (
	"slices"
	"time"
)

// A task is work for ONE session among those its address reaches, usually every session on one
// machine (`aivoicebus task laptop-b "..."`). Every one of them is shown it until a session takes
// it; from then on only that session is. A session takes a task with a claim, or by answering it
// (an answer to a task is a claim too). Two sessions may claim at nearly the same time, on
// different nodes: the earliest claim wins, by the time the node stamped on it and then by id, so
// every node and every client names the same owner once it holds both claims.

// TakeRef is one claim (or answer) to a task, as TaskOwner weighs it.
type TakeRef struct {
	ID   string
	From string
	At   time.Time
}

// Takes reports whether m takes the task named by its Re: a claim or an answer.
func Takes(m Message) bool { return (m.Kind == KindClaim || m.Kind == KindAnswer) && m.Re != "" }

// Earlier orders claims: by time, then by id, so the order is the same everywhere.
func (a TakeRef) Earlier(b TakeRef) bool {
	if !a.At.Equal(b.At) {
		return a.At.Before(b.At)
	}
	return a.ID < b.ID
}

// An [end] that answers a task closes it, and so does the state done or declined said about it:
// whoever says so has done it, or it will not be done. The nodes then offer and show it to no
// session, nobody can claim it and nobody is told that it went untaken. Unlike a claim it makes
// nobody its owner, so it counts from any session the task reached (one that passed it on and did it
// later, on its user's yes, says it this way), and an [end] from its sender calls it off. A decline
// is not this: it passes the task to the next session.

// Closes reports whether m closes task: it answers it with [end], or with a final state (never its
// sender's, which moves no state: ThreadState.CheckMove). A task for the person is closed only by a
// person or by its sender, as only they settle it. A withdrawn message closes nothing, which a node
// judges by its retractions and a client by Message.Retracted.
func Closes(task, m Message) bool {
	if m.Re != task.ID || m.Retracted != nil || IsSystemSender(m.From) {
		return false
	}
	if m.Kind != KindEnd {
		if state, _, ok := StateOf(m); !ok || !FinalState(state) || m.From == task.From {
			return false
		}
	}
	return m.From == task.From || IsHuman(m.From) || !PersonOnly(task)
}

// TaskClosed is the earliest message in ms that closes task, and false when none does.
func TaskClosed(task Message, ms []Message) (TakeRef, bool) {
	var best TakeRef
	found := false
	for _, m := range ms {
		if t := (TakeRef{ID: m.ID, From: m.From, At: m.At}); Closes(task, m) && (!found || t.Earlier(best)) {
			best, found = t, true
		}
	}
	return best, found
}

// TaskOwner is the session that holds a task sent by from, given the claims on it that still
// stand (not withdrawn): the earliest one not made by the task's own sender. False when nobody
// has taken it.
func TaskOwner(from string, takes []TakeRef) (TakeRef, bool) {
	var best TakeRef
	found := false
	for _, t := range takes {
		if t.From == from {
			continue
		}
		if !found || t.Earlier(best) {
			best, found = t, true
		}
	}
	return best, found
}

// ClaimLapse is how long the session that claimed a task may say nothing in its thread before the claim
// stops counting and the task is open again. A session at work says how it goes every few minutes.
const ClaimLapse = 12 * time.Hour

// ClaimLapsed reports whether by's claim on task taskID no longer counts at now: by has said nothing in
// the thread for ClaimLapse, had not answered or ended the task (that work was done), and its last word
// was not that it is stuck (it waits for somebody, often the person). Once another session claimed after
// such a silence the old claim stays lapsed, so a late word does not take the task back. thread is the
// task's thread; a withdrawn message says nothing.
func ClaimLapsed(taskID, by string, thread []Message, now time.Time) bool {
	var words []Message
	for _, m := range thread {
		if m.From == by && m.Retracted == nil {
			words = append(words, m)
		}
	}
	slices.SortStableFunc(words, func(a, b Message) int { return a.At.Compare(b.At) })
	silentAt := func(t time.Time) bool {
		var last *Message
		for i := range words {
			if words[i].At.After(t) {
				break
			}
			if (words[i].Kind == KindAnswer || words[i].Kind == KindEnd) && words[i].Re == taskID {
				return false
			}
			last = &words[i]
		}
		if last == nil || IsStuck(last.Body) {
			return false
		}
		if state, _, ok := StateOf(*last); ok && state == StateStuck {
			return false
		}
		return t.Sub(last.At) >= ClaimLapse
	}
	for _, m := range thread {
		if m.Kind == KindClaim && m.Re == taskID && m.From != by && m.Retracted == nil && silentAt(m.At) {
			return true
		}
	}
	return silentAt(now)
}
