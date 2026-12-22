package transcript

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestUsesOf(t *testing.T) {
	only, both, none := use{bus: true}, use{bus: true, other: true}, use{other: true}
	for command, want := range map[string]use{
		"aivoicebus inbox": only,
		"cd ~/src && aivoicebus inbox --all 2>&1 | grep -c x":       only,
		"env -u FOO timeout 60 ~/.local/bin/aivoicebus who":         only,
		`echo "me: $(aivoicebus whoami)"`:                           only,
		"for i in 1 2; do aivoicebus ack $i; done":                  only,
		"ssh lap 'aivoicebus inbox | head'":                         only,
		"aivoicebus reply --re ab12 \"done; go on & rest\"":         only,
		"git status; aivoicebus inbox":                              both,
		"aivoicebus lease run k -- make test":                       both,
		"go test ./...":                                             none,
		"cat > note.md <<'EOF'\nrun aivoicebus inbox\nEOF":          {},
		"gh pr list -R someone/aivoicebus --state open":             none,
		`grep -n "aivoicebus inbox" README.md && git add README.md`: none,
		"command -v aivoicebus":                                     {},
		"aivoicebus wait --for 30m":                                 {bus: true, waits: true},
		"aivoicebus reply --re ab12 --wait-reply 10m 'and now?'":    {bus: true, waits: true},
	} {
		if got := usesOf(command); got != want {
			t.Errorf("%q: %+v, want %+v", command, got, want)
		}
	}
}

// line is one transcript record at minute min.
func line(typ string, min int, fields map[string]any) string {
	r := map[string]any{"type": typ, "timestamp": t0.Add(time.Duration(min) * time.Minute)}
	for k, v := range fields {
		r[k] = v
	}
	var b strings.Builder
	e := json.NewEncoder(&b)
	e.SetEscapeHTML(false) // as Claude Code writes them
	_ = e.Encode(r)
	return strings.TrimSpace(b.String())
}

var t0 = time.Date(2026, 1, 2, 10, 0, 0, 0, time.UTC)

func answer(min int, id string, read, written int, calls ...map[string]any) string {
	return line("assistant", min, map[string]any{"message": map[string]any{"id": id, "content": calls,
		"usage": map[string]any{"cache_read_input_tokens": read, "cache_creation_input_tokens": written}}})
}

func call(id, name string, input map[string]any) map[string]any {
	return map[string]any{"type": "tool_use", "id": id, "name": name, "input": input}
}

func bash(id, command string) map[string]any {
	return call(id, "Bash", map[string]any{"command": command})
}

func came(min int, id string, content any) string {
	return line("user", min, map[string]any{"message": map[string]any{"content": []any{
		map[string]any{"type": "tool_result", "tool_use_id": id, "content": content}}}})
}

func said(min int, text string) string {
	return line("user", min, map[string]any{"message": map[string]any{"content": text}})
}

func TestReadCountsWhatReachedTheModel(t *testing.T) {
	wait := call("w1", "Bash", map[string]any{"command": "aivoicebus wait --for 30m", "run_in_background": true})
	in := strings.Join([]string{
		said(0, "look at the usage of aivoicebus"),
		answer(1, "m1", 100, 10, bash("c1", "aivoicebus inbox --all | grep -c x")),
		answer(1, "m1", 100, 10, bash("c2", "aivoicebus who")), // the same request: its second line
		came(1, "c1", "12345"),
		came(1, "c2", []any{map[string]any{"type": "text", "text": "ăîș"}}),
		`{"type":"api-request-blob","message":{"content":[{"type":"tool_result","tool_use_id":"c1","content":"12345"}]}}`,
		answer(2, "m2", 200, 20, bash("c3", "aivoicebus status"), bash("c4", "make")),
		came(2, "c3", "1234567"),
		came(2, "c4", "not the bus's"),
		answer(3, "m3", 300, 30, call("c5", "mcp__aivoicebus__aivoicebus_inbox", map[string]any{})),
		came(3, "c5", "12"),
		line("attachment", 4, map[string]any{"attachment": map[string]any{"type": "hook_success", "content": "[aivoicebus] 1 unread"}}),
		line("attachment", 4, map[string]any{"attachment": map[string]any{"type": "hook_success", "content": "another program's, about aivoicebus"}}),
		answer(5, "m4", 400, 40, wait),
		said(100, "<task-notification><tool-use-id>w1</tool-use-id></task-notification>"),
		answer(100, "m5", 0, 5000),
		said(200, "good morning"),
		answer(200, "m6", 0, 6000),
	}, "\n") + "\n"
	got, err := read(strings.NewReader(in), time.Time{})
	want := Session{Requests: 6, Bus: 4, BusOnly: 3, OnlyRead: 800, OnlyWritten: 80, CommandChars: 17, OnlyChars: 17, HookChars: 21,
		Cold: 2, ColdWritten: 11000, BusWakes: 1, BusCold: 1, BusColdWritten: 5000}
	if err != nil || got != want {
		t.Errorf("\ngot  %+v\nwant %+v (%v)", got, want, err)
	}
	// Only what falls in the period, but the pause before its first request is a pause all the same.
	got, _ = read(strings.NewReader(in), t0.Add(150*time.Minute))
	if want := (Session{Requests: 1, Cold: 1, ColdWritten: 6000}); got != want {
		t.Errorf("since minute 150: %+v, want %+v", got, want)
	}
}

func TestReadTakesEveryProjectAndSurvivesABadFile(t *testing.T) {
	dir := t.TempDir()
	for name, text := range map[string]string{
		"a/s1.jsonl": answer(1, "m1", 1, 1, bash("c1", "aivoicebus inbox")) + "\n",
		"b/s2.jsonl": "{not json \"usage\" aivoicebus\n" + strings.Repeat("x", 600<<10) + "\n" + answer(1, "m1", 1, 1) + "\n",
		"b/s3.jsonl": "",
	} {
		p := filepath.Join(dir, name)
		_ = os.MkdirAll(filepath.Dir(p), 0o700)
		if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	got := Read(dir, time.Time{})
	if len(got) != 2 || got[0].ID != "s1" || got[0].BusOnly != 1 || got[1].ID != "s2" || got[1].Requests != 1 {
		t.Errorf("%+v", got)
	}
	if got := Read(filepath.Join(dir, "none"), time.Time{}); len(got) != 0 {
		t.Errorf("no folder: %+v", got)
	}
}
