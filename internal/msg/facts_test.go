package msg

import (
	"slices"
	"strings"
	"testing"
)

// A fact's version is advertised only when it can be nothing but a version: whatever a version
// file or a --version printed instead (a key, a path, a sentence) is dropped.
func TestCleanVersionKeepsOnlyVersions(t *testing.T) {
	for in, want := range map[string]string{
		"0.3.13":                     "0.3.13",
		"v0.3.13\n":                  "0.3.13",
		"fleet-ctx 0.2.0":            "0.2.0",
		"0.13.1-rc1":                 "0.13.1-rc1",
		"1":                          "1",
		"":                           "",
		"/Users/live/x":              "",
		"0.3.13+build7":              "",
		"-----BEGIN KEY---":          "",
		"c2lnbmluZy1zZWVk":           "",
		"0.3.13 trailing":            "",
		"12345678901234567890.1.2.3": "",
	} {
		if got := CleanVersion(in); got != want {
			t.Errorf("CleanVersion(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestSSHWordLeavesTheBastionSuffixOffAndRefusesWhatIsNoAlias(t *testing.T) {
	for in, want := range map[string]string{
		"0own_bastion":   "0own",
		"0MCP_Bastion":   "0mcp",
		"node-c":         "node-c",
		"_bastion":       "",
		"-oProxyCommand": "",
		"a b":            "",
		"~/.ssh/config":  "",
		"host/x":         "",
	} {
		if got := SSHWord(in); got != want {
			t.Errorf("SSHWord(%q) = %q, want %q", in, got, want)
		}
	}
}

// The first words survive a cut, whole; nothing at all is "none", which still says "I looked".
func TestFactValueKeepsTheOrderAndCutsAtAWholeWord(t *testing.T) {
	if got := FactValue([]string{"signing-key", "deploy-token", "fleet-guard-0.3.13"}); got != "signing-key+deploy-token+fleet-guard-0.3.13" {
		t.Errorf("order: %q", got)
	}
	if got := FactValue(nil); got != FactNone {
		t.Errorf("no words: %q", got)
	}
	if got := FactValue([]string{"a b", "", "ok"}); got != "ok" {
		t.Errorf("words that are no words are dropped: %q", got)
	}
	long := []string{"signing-key", strings.Repeat("x", 40), strings.Repeat("y", 20)}
	if got := FactValue(long); got != "signing-key+"+strings.Repeat("x", 40) {
		t.Errorf("cut at a whole word within %d: %q", MaxLabelValue, got)
	}
}

func TestFactsOfReadsTheLabelsAndSaysWhenNothingWasSaid(t *testing.T) {
	if f := FactsOf(Labels{"repo": "x", SSHLabel: "0own"}); f.Known {
		t.Errorf("no has label: nothing was said, an ssh label alone does not count: %+v", f)
	}
	f := FactsOf(Labels{HasLabel: "signing-key+fleet-guard-0.3.13+fleet-ctx-bad+junk", SSHLabel: "0own+0mcp+0own"})
	if !f.Known || !f.SigningKey || f.DeployToken || f.Tools[FactFleetGuard] != "0.3.13" || f.Tools[FactFleetCtx] != "" || !slices.Equal(f.SSH, []string{"0mcp", "0own"}) {
		t.Fatalf("%+v", f)
	}
	if got := strings.Join(f.Words(), " "); got != "signing-key fleet-guard:0.3.13 ssh:0mcp,0own" {
		t.Errorf("words: %q", got)
	}
	if f := FactsOf(Labels{HasLabel: FactNone}); !f.Known || len(f.Words()) != 0 {
		t.Errorf("none: said, and has nothing: %+v", f)
	}
}

func TestParseFactQueryAcceptsTheFactsAndExplainsTheRest(t *testing.T) {
	for in, want := range map[string]FactQuery{
		"signing-key":          {Name: FactSigningKey},
		"Release-Signing.Key":  {Name: FactSigningKey},
		"deploy-token":         {Name: FactDeployToken},
		"fleet-guard":          {Name: FactFleetGuard},
		"fleet-guard:0.3.*":    {Name: FactFleetGuard, Pattern: "0.3.*"},
		"fleet-ctx:0.2.0":      {Name: FactFleetCtx, Pattern: "0.2.0"},
		"ssh:0own_bastion":     {Name: FactSSH, Pattern: "0own"},
		"ssh:0own":             {Name: FactSSH, Pattern: "0own"},
		"ssh:*":                {Name: FactSSH, Pattern: "*"},
		" ssh:node-c_bastion ": {Name: FactSSH, Pattern: "node-c"},
	} {
		got, err := ParseFactQuery(in)
		if err != nil || got.Name != want.Name || got.Pattern != want.Pattern {
			t.Errorf("ParseFactQuery(%q) = %+v, %v; want %+v", in, got, err, want)
		}
		if got.String() != strings.ToLower(strings.TrimSpace(in)) {
			t.Errorf("%q is shown as %q: as typed", in, got.String())
		}
	}
	for _, in := range []string{"", "token", "signing-key:yes", "ssh", "ssh:", "ssh:a b", "fleet-guard:0.3;rm", "fleet-ctx:"} {
		_, err := ParseFactQuery(in)
		if err == nil || !strings.Contains(err.Error(), "the facts are signing-key, release-key, deploy-token") {
			t.Errorf("ParseFactQuery(%q): %v", in, err)
		}
	}
}

func TestFactQueryMatch(t *testing.T) {
	f := FactsOf(Labels{HasLabel: "deploy-token+fleet-guard-0.3.13", SSHLabel: "0docker+0own"})
	for q, want := range map[string]struct {
		yes bool
		v   string
	}{
		"signing-key":       {false, ""},
		"deploy-token":      {true, ""},
		"fleet-guard":       {true, "0.3.13"},
		"fleet-guard:0.3.*": {true, "0.3.13"},
		"fleet-guard:0.4.*": {false, "0.3.13"},
		"fleet-ctx":         {false, ""},
		"ssh:0own_bastion":  {true, "0own"},
		"ssh:0mcp_bastion":  {false, ""},
		"ssh:0d*":           {true, "0docker"},
	} {
		fq, err := ParseFactQuery(q)
		if err != nil {
			t.Fatal(err)
		}
		if yes, v := fq.Match(f); yes != want.yes || v != want.v {
			t.Errorf("%s: %v %q, want %v %q", q, yes, v, want.yes, want.v)
		}
	}
}

func TestValidFactsAcceptsOnlyWhatCouldHaveBeenWorkedOut(t *testing.T) {
	for _, ok := range [][2]string{{"none", ""}, {"signing-key+fleet-ctx-0.2.0", "0mcp+0own"}, {"deploy-token", "builder"}} {
		if !ValidFacts(ok[0], ok[1]) {
			t.Errorf("%q %q is valid", ok[0], ok[1])
		}
	}
	for _, bad := range [][2]string{{"", ""}, {"/home/me/.config/aivoicebus/token", ""}, {"signing-key+secret", ""}, {"none", "0own_bastion"}, {"none", "a b"}, {"none", "0own++0mcp"}, {"fleet-guard-x", ""}} {
		if ValidFacts(bad[0], bad[1]) {
			t.Errorf("%q %q is not", bad[0], bad[1])
		}
	}
}

func TestReleaseKeyIsAFact(t *testing.T) {
	q, err := ParseFactQuery("release-key")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ParseFactQuery("release-key:x"); err == nil {
		t.Error("release-key is yes or no")
	}
	yes := FactsOf(Labels{HasLabel: "signing-key+release-key"})
	no := FactsOf(Labels{HasLabel: "signing-key"})
	if ok, _ := q.Match(yes); !ok {
		t.Errorf("%+v does not match release-key", yes)
	}
	if ok, _ := q.Match(no); ok {
		t.Errorf("%+v matches release-key", no)
	}
	if w := strings.Join(yes.Words(), " "); w != "signing-key release-key" {
		t.Errorf("Words = %q", w)
	}
}

// The yes/no facts are capabilities too, so a release task can go to any machine that can sign.
func TestFactsAreNeeds(t *testing.T) {
	signer := Labels{HasLabel: "signing-key+release-key+fleet-guard-0.3.13", "origin": "baditaflorin/aivoicebus"}
	stale := Labels{HasLabel: "signing-key", "origin": "baditaflorin/aivoicebus"}
	needs, err := ParseNeeds("release-key,repo:baditaflorin/aivoicebus")
	if err != nil {
		t.Fatal(err)
	}
	if l := Lacks("mac14/claude.a1", signer, needs); len(l) != 0 {
		t.Errorf("a trusted signer lacks %v", l)
	}
	if l := Lacks("old/claude.a1", stale, needs); !slices.Equal(l, []string{"release-key"}) {
		t.Errorf("a key no binary trusts: lacks %v", l)
	}
	if l := Lacks("old/claude.a1", stale, []string{"signing-key"}); len(l) != 0 {
		t.Errorf("signing-key: lacks %v", l)
	}
}

// ---- the taps fact ----

func TestTheTapsFactIsReadWrittenAndQueried(t *testing.T) {
	f := FactsOf(Labels{HasLabel: "signing-key+fleet-guard-0.3.16+tap+snd"})
	if !f.Known || !f.SigningKey || !f.TapTrackpad || !f.TapSpeaker || f.Tools["fleet-guard"] != "0.3.16" {
		t.Fatalf("%+v", f)
	}
	if got, want := strings.Join(f.Words(), " "), "signing-key fleet-guard:0.3.16 taps:trackpad taps:speaker"; got != want {
		t.Fatalf("words %q, want %q", got, want)
	}
	only := FactsOf(Labels{HasLabel: "tap"})
	if !only.TapTrackpad || only.TapSpeaker {
		t.Fatalf("%+v", only)
	}
	for _, c := range []struct {
		q       string
		f       Facts
		yes     bool
		value   string
		display string
	}{
		{"taps", f, true, "trackpad+speaker", "taps"},
		{"taps", only, true, "trackpad", "taps"},
		{"taps:trackpad", only, true, "", "taps:trackpad"},
		{"taps:speaker", only, false, "", "taps:speaker"},
		{"TAPS:Speaker", f, true, "", "taps:speaker"},
		{"taps", FactsOf(Labels{HasLabel: "snd"}), true, "speaker", "taps"},
		{"taps", FactsOf(Labels{HasLabel: "signing-key"}), false, "", "taps"},
	} {
		q, err := ParseFactQuery(c.q)
		if err != nil {
			t.Fatalf("%q: %v", c.q, err)
		}
		if yes, v := q.Match(c.f); yes != c.yes || v != c.value || q.String() != c.display {
			t.Errorf("%q: %v %q shown %q, want %v %q shown %q", c.q, yes, v, q.String(), c.yes, c.value, c.display)
		}
	}
	for _, bad := range []string{"taps:both", "taps:", "taps:haptic"} {
		if _, err := ParseFactQuery(bad); err == nil || !strings.Contains(err.Error(), "trackpad or speaker") {
			t.Errorf("%q: %v", bad, err)
		}
	}
	if _, err := ParseFactQuery("nonsense"); err == nil || !strings.Contains(err.Error(), "taps[:trackpad|speaker]") {
		t.Errorf("the facts listed in an error include taps: %v", err)
	}
}

func TestTheTapsWordsAreFactsSoTheirCacheIsValidAndAnOlderClientIgnoresThem(t *testing.T) {
	for _, has := range []string{"tap", "snd", "tap+snd", "signing-key+deploy-token+fleet-guard-0.3.16+fleet-ctx-0.3.0+tap"} {
		if !ValidFacts(has, "") {
			t.Errorf("%q is a has label", has)
		}
	}
	if ValidFacts("tap+tapping", "") || ValidFacts("haptic", "") {
		t.Error("only the two words are facts")
	}
	// what an older client does with them: FactsOf ignores a word it does not know, so nothing else changes
	f := FactsOf(Labels{HasLabel: "signing-key+tap"})
	f.TapTrackpad = false
	if f.Words()[0] != FactSigningKey || len(f.Words()) != 1 {
		t.Errorf("%v", f.Words())
	}
}

func TestACapableMachineIsReachedByNeedsHapticOrSpeaker(t *testing.T) {
	caps := CapsOf("imac-m1-imac/claude.x", Labels{HasLabel: "signing-key+snd"})
	if !slices.Contains(caps, NeedSpeaker) || slices.Contains(caps, NeedHaptic) || !slices.Contains(caps, FactSigningKey) {
		t.Fatalf("%v", caps)
	}
	caps = CapsOf("mba/claude.x", Labels{HasLabel: "tap"})
	if !slices.Contains(caps, NeedHaptic) || slices.Contains(caps, NeedSpeaker) {
		t.Fatalf("%v", caps)
	}
	if caps = CapsOf("x/claude.y", Labels{HasLabel: "none"}); slices.Contains(caps, NeedHaptic) {
		t.Fatalf("%v", caps)
	}
}
