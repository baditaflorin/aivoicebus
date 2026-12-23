package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/baditaflorin/aivoicebus/internal/config"
	"github.com/baditaflorin/aivoicebus/internal/hook"
	"github.com/baditaflorin/aivoicebus/internal/transcript"
	"github.com/baditaflorin/aivoicebus/internal/worker"
)

// tokens adds up what the hooks, MCP and an agent's CLI reads put into each session (counts only,
// never the text), and what the worker's runs reported.
func TestTokensReportsContextAndWorkerRuns(t *testing.T) {
	mesh(t)
	t.Setenv("AIVOICEBUS_ME", boss)
	run(t, "", "send", "--to", sa, "--queue", "a fairly long message so the hook has something to show "+strings.Repeat("x", 400))
	t.Setenv("AIVOICEBUS_ME", sa)
	var out strings.Builder
	hook.Run([]string{"--tool", "claude"}, strings.NewReader(`{"session_id":"s1"}`), &out)
	if out.Len() == 0 {
		t.Fatal("the hook showed nothing")
	}
	t.Setenv("AIVOICEBUS_AGENT", "claude.a1") // an agent's own CLI read counts too
	run(t, "", "inbox", "--all")
	b, _ := os.ReadFile(config.Dir() + "/usage.jsonl")
	if strings.Contains(string(b), "fairly long message") {
		t.Fatal("the usage log holds the text")
	}
	lines := config.ReadUsage(time.Time{})
	if len(lines) < 2 {
		t.Fatalf("usage lines: %+v", lines)
	}
	l, _ := worker.FileLog(worker.LogPath())
	l(worker.Entry{At: time.Now().UTC(), Task: "t000000001", From: boss, Outcome: "ran", Usage: &worker.Usage{Input: 1000, Cached: 600, Output: 20}})
	code, js, e := run(t, "", "tokens", "--json")
	var v tokensView
	if err := json.Unmarshal([]byte(js), &v); err != nil || code != 0 {
		t.Fatalf("%d %v %s %s", code, err, js, e)
	}
	if len(v.Sessions) != 1 || v.Sessions[0].Me != sa || v.Sessions[0].HookChars == 0 || v.Sessions[0].CLIChars == 0 ||
		v.Sessions[0].Measured != nil || v.Printed == 0 || v.Context != 0 { // no transcript: nothing was measured
		t.Errorf("sessions: %+v", v.Sessions)
	}
	if v.Worker.Runs != 1 || v.Worker.TokensIn != 1000 || v.Worker.Cached != 600 || v.Worker.TokensOut != 20 {
		t.Errorf("worker: %+v", v.Worker)
	}
	if _, text, _ := run(t, "", "tokens"); !strings.Contains(text, "worker runs: 1 (1 reported counts): 1000 tokens in (600 cached), 20 out") {
		t.Errorf("text: %s", text)
	}
}

// A session with a transcript is measured: what a pipe kept from the model is not counted, whatever the
// usage log says was printed. One without is listed apart, as printed.
func TestTokensMeasuresASessionThatHasATranscript(t *testing.T) {
	mesh(t)
	t.Setenv("AIVOICEBUS_HOST", "lap")
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	config.NoteUsage("lap/claude.a1b2", "cli:inbox", 84_000)
	config.NoteUsage("lap/codex.c3d4", "cli:inbox", 4_000)
	dir := filepath.Join(transcript.Dir(), "p")
	_ = os.MkdirAll(dir, 0o700)
	at := time.Now().UTC().Format(time.RFC3339)
	lines := `{"type":"assistant","timestamp":"` + at + `","message":{"id":"m1","usage":{"cache_read_input_tokens":300000},"content":[{"type":"tool_use","id":"c1","name":"Bash","input":{"command":"aivoicebus inbox --all | grep -c secretword"}}]}}
{"type":"user","timestamp":"` + at + `","message":{"content":[{"type":"tool_result","tool_use_id":"c1","content":"` + strings.Repeat("7", 1200) + `"}]}}
`
	if err := os.WriteFile(filepath.Join(dir, "a1b2c3d4-0000.jsonl"), []byte(lines), 0o600); err != nil {
		t.Fatal(err)
	}
	code, js, e := run(t, "", "tokens", "--json")
	var v tokensView
	if err := json.Unmarshal([]byte(js), &v); err != nil || code != 0 || len(v.Sessions) != 2 {
		t.Fatalf("%d %v %s %s", code, err, js, e)
	}
	m := v.Sessions[0].Measured
	if v.Sessions[0].Me != "lap/claude.a1b2" || m == nil || m.BusOnly != 1 || m.OnlyRead != 300000 || m.CommandChars != 1200 || v.Context != 300 {
		t.Errorf("measured: %+v %+v, context %d", v.Sessions[0], m, v.Context)
	}
	if v.Sessions[1].Me != "lap/codex.c3d4" || v.Sessions[1].Measured != nil || v.Printed != 1000 {
		t.Errorf("printed: %+v, %d", v.Sessions[1], v.Printed)
	}
	_, text, _ := run(t, "", "tokens")
	for _, want := range []string{"1 of 1 only ran aivoicebus", "300k tokens from the cache", "printed, not measured", "lap/codex.c3d4"} {
		if !strings.Contains(text, want) {
			t.Errorf("lacks %q:\n%s", want, text)
		}
	}
	if strings.Contains(js+text, "secretword") {
		t.Error("it shows what a command said")
	}
}
