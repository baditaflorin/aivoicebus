package msg

import (
	"strings"
	"testing"
	"time"
)

func TestStandingRulesTakeOnlyThePersonsFingerprintAndTheNewestOfAName(t *testing.T) {
	now := time.Date(2030, 1, 10, 12, 0, 0, 0, time.UTC)
	until := now.Add(48 * time.Hour)
	rule := func(id, to, name, text string, ago time.Duration) Message {
		return Message{ID: id, From: "desk/human", To: to, At: now.Add(-ago), Person: "key", PersonBy: PersonFingerprint, PersonAt: now.Add(-ago),
			Body: RuleBody(name, text, until, false)}
	}
	peer := rule("9", "all", "jobs", "a peer's words", 0)
	peer.Person, peer.PersonBy = "", ""
	passkey := rule("8", "all", "page", "signed on a page", 0)
	passkey.PersonBy = "passkey"
	ran := rule("7", "all", "old", "it has run out", time.Hour)
	ran.Body = RuleBody("old", "it has run out", now.Add(-time.Minute), false)
	short := rule("6", "all", "waiver", "the newer one, which expired", time.Minute)
	past := now.Add(-time.Second)
	short.Exp = &past
	gone := rule("5", "all", "gone", "withdrawn", 0)
	gone.Retracted = &Retraction{}

	got := StandingRules([]Message{
		rule("1", "all", "jobs", "the first words", time.Hour),
		rule("2", "all", "jobs", "long jobs must be safe to restart", time.Minute),
		rule("3", "@repo=alpha", "jobs", "alpha's own", time.Hour),
		peer, passkey, ran, short, gone,
		rule("4", "all", "waiver", "the older one", time.Hour),
		rule("10", "air/codex", "one", "to one session: no scope of a rule", 0),
	}, now)
	var have []string
	for _, r := range got {
		have = append(have, r.Name+" "+r.Scope+" "+r.Text)
	}
	want := []string{"jobs @repo=alpha alpha's own", "jobs all long jobs must be safe to restart"}
	if strings.Join(have, "|") != strings.Join(want, "|") {
		t.Fatalf("got %q, want %q", have, want)
	}
	if !got[1].Until.Equal(until) {
		t.Errorf("until %v", got[1].Until)
	}

	off := rule("11", "all", "jobs", "", 0)
	off.Body = RuleBody("jobs", "", time.Time{}, true)
	if got := StandingRules([]Message{rule("2", "all", "jobs", "words", time.Minute), off}, now); len(got) != 0 {
		t.Errorf("an ended rule stands: %+v", got)
	}
}

func TestARuleLongerThanTheDialogShowsIsNoRule(t *testing.T) {
	now := time.Date(2030, 1, 10, 12, 0, 0, 0, time.UTC)
	m := Message{ID: "1", To: "all", Person: "key", PersonBy: PersonFingerprint, PersonAt: now}
	head := RuleBody("jobs", "", now.Add(time.Hour), false) + " "
	m.Body = RuleBody("jobs", strings.Repeat("x", DialogRunes-len(head)), now.Add(time.Hour), false)
	if _, ok := PersonRule(m); !ok {
		t.Errorf("%d characters are a rule", DialogRunes)
	}
	m.Body += "y"
	if _, ok := PersonRule(m); ok {
		t.Error("text the dialog does not show is a rule")
	}
}

func TestOfTwoRulesSignedInOneSecondTheOneThatEndsItWins(t *testing.T) {
	now := time.Date(2030, 1, 10, 12, 0, 0, 0, time.UTC)
	m := Message{To: "all", Person: "key", PersonBy: PersonFingerprint, PersonAt: now}
	on, off := m, m
	on.ID, on.Body = "2", RuleBody("jobs", "words", now.Add(time.Hour), false)
	off.ID, off.Body = "1", RuleBody("jobs", "", time.Time{}, true)
	for _, ms := range [][]Message{{on, off}, {off, on}} {
		if got := StandingRules(ms, now); len(got) != 0 {
			t.Errorf("%+v stands", got)
		}
	}
}
