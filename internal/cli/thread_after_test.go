package cli

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/baditaflorin/aivoicebus/internal/msg"
	"github.com/baditaflorin/aivoicebus/internal/view"
)

func TestThreadAfterKeepsTailAndWholeThreadState(t *testing.T) {
	mesh(t)
	t.Setenv("AIVOICEBUS_ME", "imac/claude")
	code, out, errOut := run(t, "", "send", "--to", "air/codex", "Fixture subject\n"+strings.Repeat("older fixture detail ", 170))
	if code != 0 {
		t.Fatalf("fixture send: %d %q", code, errOut)
	}
	root := strings.Fields(out)[1]
	t.Setenv("AIVOICEBUS_ME", "air/codex")
	code, out, errOut = run(t, "", "reply", "--re", root, "new progress receipt")
	if code != 0 {
		t.Fatalf("fixture reply: %d %q", code, errOut)
	}
	last := strings.Fields(out)[1]
	_, full, _ := run(t, "", "thread", root)
	code, tail, errOut := run(t, "", "thread", root, "--after", root)
	if code != 0 || !strings.Contains(tail, "new progress receipt") || strings.Contains(tail, "older fixture detail") || !strings.Contains(tail, "Fixture subject") || !strings.HasPrefix(tail, view.UntrustedBanner) || !strings.Contains(tail, "Earlier messages may have changed") {
		t.Fatalf("tail: %d %q %q", code, tail, errOut)
	}
	if len(tail) >= len(full)/2 {
		t.Fatalf("tail should be substantially smaller than full: %d vs %d", len(tail), len(full))
	}
	t.Logf("thread replay bytes: full=%d after=%d, saved=%d", len(full), len(tail), len(full)-len(tail))
	code, data, errOut := run(t, "", "thread", root, "--after", root, "--json")
	var messages []msg.Message
	if err := json.Unmarshal([]byte(data), &messages); err != nil || code != 0 || len(messages) != 1 || messages[0].ID != last {
		t.Fatalf("tail JSON: %d %s %s %v", code, data, errOut, err)
	}
	if code, tail, _ := run(t, "", "thread", root, "--after", last); code != 0 || !strings.Contains(tail, "no messages after this id") {
		t.Fatalf("empty tail: %d %q", code, tail)
	}
	if code, _, errOut := run(t, "", "thread", root, "--after", "0000000000"); code != exitNotFound || !strings.Contains(errOut, "not in this thread") {
		t.Fatalf("missing cursor: %d %q", code, errOut)
	}
	if code, _, _ := run(t, "", "thread", root, "--after", root[:5]); code != exitUsage {
		t.Fatalf("short cursor: %d", code)
	}
	if code, _, _ := run(t, "", "thread", root, "--after", root, "--digest"); code != exitUsage {
		t.Fatalf("incompatible flags: %d", code)
	}
	if code, _, _ := run(t, "", "thread", root, "--after", ""); code != exitUsage {
		t.Fatalf("empty cursor: %d", code)
	}
	if code, _, _ := run(t, "", "thread", root, "--after", " ", "--close-stale"); code != exitUsage {
		t.Fatalf("empty cursor with write flag: %d", code)
	}
}
