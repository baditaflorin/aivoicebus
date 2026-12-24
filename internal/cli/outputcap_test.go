package cli

import (
	"fmt"
	"io"
	"strings"
	"testing"
	"unicode/utf8"
)

// A node's record of one machine up to 2026-12-24: 7 reads of 405 were half of all the characters sessions
// read, the longest 115,000.
func TestALongAnswerKeepsItsBeginningAndItsEnd(t *testing.T) {
	var out, errs strings.Builder
	c := &capped{to: &out, limit: 1000}
	for i := range 500 {
		fmt.Fprintf(c, "line %03d é\n", i)
	}
	c.release(&errs, "who")
	got := out.String()
	if !strings.HasPrefix(got, "line 000 é\n") || !strings.HasSuffix(got, "line 499 é\n") {
		t.Errorf("the ends are gone:\n%s", got)
	}
	if !strings.Contains(got, "characters cut here") || !strings.Contains(errs.String(), "AIVOICEBUS_OUTPUT_MAX=0") || !strings.Contains(errs.String(), "who @repo=NAME") {
		t.Errorf("it does not say what was cut or how to get it: %q %q", got, errs.String())
	}
	if n := utf8.RuneCountInString(got); n > 1000+60 {
		t.Errorf("%d characters shown of a limit of 1000", n)
	}
	for _, l := range strings.Split(strings.TrimSuffix(got, "\n"), "\n") {
		if !strings.HasPrefix(l, "line ") && !strings.HasPrefix(l, "[aivoicebus]") {
			t.Errorf("half a line: %q", l)
		}
	}
}

func TestAShortAnswerAndOneLongLine(t *testing.T) {
	var out strings.Builder
	c := &capped{to: &out, limit: 100}
	_, _ = io.WriteString(c, "short\n")
	c.release(io.Discard, "inbox")
	if out.String() != "short\n" {
		t.Errorf("a short answer changed: %q", out.String())
	}
	out.Reset()
	c = &capped{to: &out, limit: 100}
	_, _ = io.WriteString(c, strings.Repeat("x", 500))
	c.release(io.Discard, "thread")
	if n := strings.Count(out.String(), "x"); n != 100 {
		t.Errorf("one long line: %d of its characters shown, want 100", n)
	}
}

func TestWhichCommandsAreCut(t *testing.T) {
	t.Setenv("AIVOICEBUS_AGENT", "claude.cap1")
	for _, tc := range []struct {
		command string
		args    []string
		want    int
	}{
		{"who", nil, outputMax},
		{"inbox", []string{"--full", "--all"}, outputMax},
		{"usage", []string{"--full"}, outputMax},
		{"inbox", []string{"--ack"}, 0},
		{"inbox", []string{"--watch=20s"}, 0},
		{"inbox", []string{"--json"}, 0},
		{"wait", nil, 0},
		{"send", nil, 0},
		{"share", []string{"get", "x"}, 0},
	} {
		if got := outputLimit(tc.command, tc.args); got != tc.want {
			t.Errorf("%s %v: limit %d, want %d", tc.command, tc.args, got, tc.want)
		}
	}
	t.Setenv(outputMaxEnv, "0")
	if got := outputLimit("who", nil); got != 0 {
		t.Errorf("with %s=0 the limit is %d", outputMaxEnv, got)
	}
}
