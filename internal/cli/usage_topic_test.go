package cli

import (
	"strings"
	"testing"

	"github.com/baditaflorin/aivoicebus/internal/assets"
)

func TestUsageTopicPrintsOneSectionAndSaysWhichThereAre(t *testing.T) {
	for word, want := range map[string]string{"tasks": "aivoicebus claim <id>", "share": "aivoicebus share put <id> FILE", "Standby": "aivoicebus wait --for 30m"} {
		code, out, e := run(t, "", "usage", word)
		if code != 0 || !strings.HasPrefix(out, "# aivoicebus usage: ") || !strings.Contains(out, want) || len(out) > 3000 {
			t.Errorf("usage %s: %d %q, %d bytes:\n%s", word, code, e, len(out), out)
		}
	}
	code, out, e := run(t, "", "usage", "weather")
	if code != exitUsage || out != "" || !strings.Contains(e, `no topic "weather"`) || !strings.Contains(e, strings.Join(assets.UsageTopics(), " ")) {
		t.Errorf("an unknown topic: %d %q %q", code, out, e)
	}
	if got := completions(t, "usage", "ta"); strings.Join(got, " ") != "targets tasks" {
		t.Errorf("completion: %q", got)
	}
}
