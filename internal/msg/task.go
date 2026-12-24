package msg

import "time"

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
