package tasks

import (
	"testing"
	"time"

	"github.com/baditaflorin/aivoicebus/internal/msg"
)

func TestALeaseHolderAnswersOnlyWhileAskedAndThere(t *testing.T) {
	now := time.Now()
	roster := []msg.RosterEntry{
		{Me: "air/claude.k2", Seen: now.Add(-time.Minute), Labels: msg.Labels{"repo": "shop"}},
		{Me: "air/claude.old", Seen: now.Add(-3 * time.Hour), Labels: msg.Labels{"repo": "shop"}},
		{Me: "air/claude.wait", Seen: now.Add(-3 * time.Hour), Listening: true, Labels: msg.Labels{"repo": "shop"}},
	}
	for by, answers := range map[string]bool{"air/claude.k2": true, "air/claude.wait": true, "air/claude.old": false, "air/claude.gone": false} {
		if why := notAsked(roster, by, "@repo=shop", now); (why == "") != answers {
			t.Errorf("%s: %q", by, why)
		}
	}
	if why := notAsked(roster, "air/claude.k2", "@repo=other", now); why == "" {
		t.Error("a holder the target does not reach answered for it")
	}
}

func TestOnlyATargetThatNamesAnAudienceIsAGroup(t *testing.T) {
	for to, want := range map[string]bool{"all": true, "@repo=shop": true, "*/claude": true, "lap": true,
		"": false, "lap/claude": false, "lap/claude.a1b2": false, "owner:service:gateway": false, "@build": false, "claude.a1b2": false} {
		if got := askedGroup(to); got != want {
			t.Errorf("askedGroup(%q) = %v, want %v", to, got, want)
		}
	}
}
