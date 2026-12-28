package msg

import (
	"strings"
	"time"
)

// Which offers a session takes. A side session with one fixed job, and a worker that runs named
// commands only, used to be offered every task sent to their machine and to pass each one on: a
// decline is a message in two contexts, and each of them cost the task a turn. Such a session says so
// once, in a label it declares with every read, and the nodes offer the task to the others.
const (
	// OffersLabel says which tasks sent to an audience a session is offered; absent: any. A task sent
	// to the session by name reaches it whatever it says.
	OffersLabel = "offers"
	// OffersNone is the label of a session that takes none: it has a job of its own.
	OffersNone = "none"
	// OffersAll is the label of a session that wants offers even while it holds a lease or is at a task.
	OffersAll = "all"
	// OffersRun is the label of a worker that runs named commands only: it takes [run] tasks.
	OffersRun = "run"

	// FeatureOffersLabel is what a node advertises when it goes by OffersLabel.
	FeatureOffersLabel = "offers-label"

	// RunTag starts the body of a task that asks a worker for one of its named commands.
	RunTag = "[run] "

	// ParamPrompt=1 on an inbox read says the person has just written in that session. A node before
	// FeatureOffersLabel ignores it.
	ParamPrompt = "prompt"
	// OfferPromptedWithin is how recently the person must have written in a session for it to be
	// offered a task before the other ones they have open. Short, because a task waits for that
	// session to read again.
	OfferPromptedWithin = 5 * time.Minute
)

// TakesOffer reports whether a session that declares l may be offered task m. sure is false when only
// opening the task would tell: a sealed one may or may not ask for a named command.
func (l Labels) TakesOffer(m Message) (takes, sure bool) {
	switch l[OffersLabel] {
	case OffersNone:
		return false, true
	case OffersRun:
		if IsSealed(m.Body) {
			return true, false
		}
		return strings.HasPrefix(m.Body, RunTag), true
	}
	return true, true
}

// WithOffers is l saying that its session takes only offers what (OffersNone, OffersRun). A full set
// gives up the hardware product for it, which no message is routed by.
func (l Labels) WithOffers(what string) Labels {
	if _, has := l[OffersLabel]; !has && len(l) >= MaxLabels {
		cut := Labels{}
		for k, v := range l {
			if k != "product" {
				cut[k] = v
			}
		}
		l = cut
	}
	return l.Overlay(Labels{OffersLabel: what})
}
