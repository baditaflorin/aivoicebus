package hook

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/baditaflorin/aivoicebus/internal/msg"
	"github.com/baditaflorin/aivoicebus/internal/wants"
)

// A hook with no time left to ask a tool does not say the machine lacks it.
func TestNoTimeToAskIsNotMissing(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell scripts")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	local := filepath.Join(home, ".local", "bin")
	if err := os.MkdirAll(local, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", local)
	if err := os.WriteFile(filepath.Join(local, "gh"), []byte("#!/bin/sh\necho gh version 9.0.0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	records := []msg.Message{{ID: "0123456789", At: time.Now(), Body: msg.DesiredTag + " tool:gh>=1.0"}}
	if got := desiredLine(wants.LocalWithin(0), records, time.Now(), false); got != "" {
		t.Errorf("said of a tool that was not asked: %s", got)
	}
}

// What was said once is not said again because a slow tool drops out of the list for one run.
func TestTheSameLackIsNotSaidAgainWhenPartOfItCannotBeChecked(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	rec := func(id, cond string) msg.Message {
		return msg.Message{ID: id, At: time.Now(), Body: msg.DesiredTag + " " + cond}
	}
	both := []msg.Message{rec("0123456789", "hook:claude"), rec("1123456789", "hook:codex")}
	env, now := wants.Env{Hook: func(string) bool { return false }}, time.Now()
	if got := desiredLine(env, both, now, false); !strings.Contains(got, "lacks 2 thing(s)") {
		t.Fatalf("%q", got)
	}
	if got := desiredLine(env, both[:1], now.Add(time.Minute), false); got != "" {
		t.Errorf("part of what was said is no news: %q", got)
	}
	if got := desiredLine(env, both, now.Add(2*time.Minute), false); got != "" {
		t.Errorf("nothing new: %q", got)
	}
	if got := desiredLine(env, append(both, rec("2123456789", "hook:gemini")), now.Add(3*time.Minute), false); !strings.Contains(got, "lacks 3 thing(s)") {
		t.Errorf("something new is missing: %q", got)
	}
}
