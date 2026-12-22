package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/baditaflorin/aivoicebus/internal/config"
)

// A command that fails leaves one record: which command, a cause word, who, when. Never the text of
// what was sent, of the error, or of a word that is not a command. `retro` ranks the causes.
func TestRetroRanksWhatGotInTheWayWithoutKeepingText(t *testing.T) {
	mesh(t)
	t.Setenv("AIVOICEBUS_ME", sa)
	if err := os.MkdirAll(config.Dir(), 0o700); err != nil { // a machine that is set up
		t.Fatal(err)
	}
	credential := "gh" + "p_" + strings.Repeat("A1b2", 9) // built from parts: never a literal
	for _, args := range [][]string{
		{"send", "--bogus-flag"},
		{"send", "--bogus-flag"},
		{"send", "--to", "lap", "the token is", credential},
		{"zorgle-the-words"},
		{"wait", "--for", "1s"}, // standing by: nothing came, nothing was in the way
		{"wait", "--thread", "0123456789", "--for", "1s"},
		{"whoami"}, // works: no record
	} {
		run(t, "", args...)
	}
	raw, err := os.ReadFile(filepath.Join(config.Dir(), "usage.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{credential, "the token is", "zorgle", "bogus-flag"} {
		if strings.Contains(string(raw), text) {
			t.Errorf("the log holds %q:\n%s", text, raw)
		}
	}
	code, js, e := run(t, "", "retro", "--json")
	var v retroView
	if code != 0 || json.Unmarshal([]byte(js), &v) != nil {
		t.Fatalf("retro --json: %d %q %q", code, js, e)
	}
	got := map[string]frictionRow{}
	for _, r := range v.Rows {
		got[r.Where+" "+r.Cause] = r
	}
	for key, count := range map[string]int{"cli:send usage": 2, "cli:send secret": 1, "cli:unknown unknown-command": 1, "cli:wait timeout": 1} {
		if got[key].Count != count {
			t.Errorf("%s: %+v, want %d of it (all: %+v)", key, got[key], count, v.Rows)
		}
	}
	if v.Total != 5 || len(v.Rows) != 4 || v.Rows[0].Cause != "usage" || v.Rows[0].Retries != 1 || v.Rows[0].Sessions != 1 || v.Rows[0].Hint == "" {
		t.Errorf("retro = %+v, want 5 in all, usage first with one retry and a hint", v)
	}
	if _, text, _ := run(t, "", "retro", "--top", "1"); !strings.Contains(text, "(5 in all)") || !strings.Contains(text, "usage") || strings.Contains(text, "secret") {
		t.Errorf("--top 1:\n%s", text)
	}
	// Friction lines are not context: `tokens` does not count a session for them.
	_, tk, _ := run(t, "", "tokens", "--json")
	var tv tokensView
	if json.Unmarshal([]byte(tk), &tv) != nil {
		t.Fatalf("tokens: %q", tk)
	}
	for _, s := range tv.Sessions {
		if s.EstTokens == 0 && s.HookChars+s.MCPChars+s.CLIChars == 0 {
			t.Errorf("tokens lists a session with no context: %+v", s)
		}
	}
	if code, _, e := run(t, "", "retro", "--since", "soon"); code != exitUsage {
		t.Errorf("--since soon: %d %q", code, e)
	}
}

func TestRetroReadsTheWorkersOutcomesNotItsWords(t *testing.T) {
	mesh(t)
	if err := os.MkdirAll(config.Dir(), 0o700); err != nil {
		t.Fatal(err)
	}
	log := `{"at":"` + nowRFC() + `","task":"aaaaaaaaaa","from":"desk/claude.z9","outcome":"skipped","why":"private words"}
{"at":"` + nowRFC() + `","task":"aaaaaaaaaa","from":"desk/claude.z9","outcome":"skipped","why":"private words"}
{"at":"` + nowRFC() + `","task":"bbbbbbbbbb","from":"desk/claude.z9","outcome":"error","timed_out":true}
{"at":"` + nowRFC() + `","task":"cccccccccc","from":"desk/claude.z9","outcome":"ran"}
`
	if err := os.WriteFile(filepath.Join(config.Dir(), "worker.log"), []byte(log), 0o600); err != nil {
		t.Fatal(err)
	}
	_, out, _ := run(t, "", "retro")
	if !strings.Contains(out, "worker-skipped") || !strings.Contains(out, "worker-timeout") || !strings.Contains(out, "(2 in all)") || strings.Contains(out, "private words") {
		t.Errorf("retro:\n%s", out)
	}
}

func TestRetroWithNothingToSay(t *testing.T) {
	mesh(t)
	if code, out, e := run(t, "", "retro"); code != 0 || !strings.Contains(out, "nothing got in the way") {
		t.Errorf("%d %q %q", code, out, e)
	}
	if _, out, _ := run(t, "", "retro", "--json"); !strings.Contains(out, `"causes": []`) {
		t.Errorf("--json: %s", out)
	}
}

func nowRFC() string { return time.Now().UTC().Format(time.RFC3339) }
