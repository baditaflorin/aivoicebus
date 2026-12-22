package mcp

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/baditaflorin/aivoicebus/internal/config"
)

// A tool call that fails leaves a record for `aivoicebus retro`: the tool and a cause word, not the
// error's text or what was sent.
func TestAFailedToolCallIsRecordedAsACauseOnly(t *testing.T) {
	s, _ := start(t)
	if err := os.MkdirAll(config.Dir(), 0o700); err != nil { // a machine that is set up
		t.Fatal(err)
	}
	r := s.rpc("tools/call", map[string]any{"name": "aivoicebus_claim", "arguments": map[string]any{"id": "0123456789"}})
	res, _ := r["result"].(map[string]any)
	if res["isError"] != true {
		t.Fatalf("claiming an unknown task did not fail: %v", r)
	}
	var got []config.UsageLine
	for _, u := range config.ReadUsage(time.Time{}) {
		if u.Friction != "" {
			got = append(got, u)
		}
	}
	if len(got) != 1 || got[0].What != "mcp:aivoicebus_claim" || got[0].Friction != "not-found" || got[0].Me != "me/mcp.test" || strings.Contains(got[0].Friction, " ") {
		t.Errorf("friction = %+v", got)
	}
}
