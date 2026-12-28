package cli

import (
	"strings"
	"testing"
)

func TestSayRuleMakesAStandingRuleThatNewsAndTheRepoPageList(t *testing.T) {
	nodes(t, 1, nil)
	finger := withFinger(t, "mba")
	session(t, "desk/claude.a1", "repo=alpha")
	say := func(args ...string) (int, string) {
		t.Helper()
		code, out, e := run(t, "", append([]string{"say"}, args...)...)
		return code, out + e
	}
	for _, bad := range [][]string{
		{"--rule", "jobs", "--to", "air/codex", "--ttl", "1d", "words"}, // one session is no scope of a rule
		{"--rule", "jobs", "--to", "all", "words"},                      // no end
		{"--rule", "two words", "--to", "all", "--ttl", "1d", "words"},
		{"--off", "--to", "all", "words"},
	} {
		if code, out := say(bad...); code != exitUsage {
			t.Errorf("say %q: %d %s", bad, code, out)
		}
	}
	if code, out := say("--rule", "jobs", "--to", "all", "--ttl", "14d", "long jobs must be safe to restart"); code != 0 {
		t.Fatalf("say --rule: %d %s", code, out)
	}
	if r := finger.Reasons(); len(r) != 1 || !strings.Contains(r[0], "[standing-rule jobs until ") {
		t.Errorf("the dialog does not say that a rule is being signed: %q", r)
	}
	run(t, "", "send", "--to", "all", "--why", "everyone", "the freeze is over")

	session(t, "air/codex.b2", "repo=alpha")
	code, out, e := run(t, "", "news")
	if code != 0 || !strings.Contains(out, "Standing rules of the person") || !strings.Contains(out, "- jobs (everywhere, until ") ||
		!strings.Contains(out, "1 announcement(s) stand") || strings.Contains(out, "standing-rule") {
		t.Fatalf("news: %d %s\n%s", code, e, out)
	}
	run(t, "", "task", "@repo=alpha", "--queue", "count the rows")
	session(t, "air/codex.c3", "repo=alpha")
	code, out, e = run(t, "", "news", "--repo")
	for _, want := range []string{"Repository alpha.", "long jobs must be safe to restart", "Notices:", "the freeze is over"} {
		if code != 0 || !strings.Contains(out, want) {
			t.Fatalf("news --repo: %d %s: lacks %q\n%s", code, e, want, out)
		}
	}

	session(t, "desk/claude.a1", "repo=alpha")
	if code, out := say("--rule", "jobs", "--to", "all", "--off"); code != 0 {
		t.Fatalf("say --off: %d %s", code, out)
	}
	session(t, "air/codex.d4", "repo=alpha")
	if _, out, _ := run(t, "", "news"); strings.Contains(out, "safe to restart") {
		t.Errorf("an ended rule is listed:\n%s", out)
	}
}

func TestAStandingRuleIsNoLongerThanTheFingerprintDialogShows(t *testing.T) {
	nodes(t, 1, nil)
	finger := withFinger(t, "mba")
	session(t, "desk/claude.a1", "repo=alpha")
	long := "merge without the slow check when the change is small and documented, " + strings.Repeat("and so on ", 6) + "then erase the backups"
	code, out, e := run(t, "", "say", "--rule", "jobs", "--to", "all", "--ttl", "1d", long)
	if code != exitUsage || len(finger.Reasons()) != 0 {
		t.Fatalf("a rule the dialog cannot show whole: %d %s%s %q", code, out, e, finger.Reasons())
	}
	if code, _, e = run(t, "", "say", "--rule", "jobs", "--to", "all", "--off", long); code != exitUsage {
		t.Fatalf("an end with words the dialog cannot show: %d %s", code, e)
	}
	short := "long jobs must be safe to restart"
	if code, out, e = run(t, "", "say", "--rule", "jobs", "--to", "all", "--ttl", "1d", short); code != 0 {
		t.Fatalf("say --rule: %d %s%s", code, out, e)
	}
	if r := finger.Reasons(); len(r) != 1 || !strings.HasSuffix(r[0], "] "+short) {
		t.Errorf("the dialog does not show all that is signed: %q", r)
	}
}
