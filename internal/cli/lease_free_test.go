package cli

import (
	"strings"
	"testing"
)

// "free KEY" may be a question (is it free?) as much as an order, so it gives nothing up: it says which
// command does which.
func TestLeaseFreeReleasesNothing(t *testing.T) {
	mesh(t)
	t.Setenv("AIVOICEBUS_ME", sa)
	const key = "repo/branch"
	if code, _, e := run(t, "", "lease", "take", key, "--settle", "0s"); code != 0 {
		t.Fatal(e)
	}
	code, out, e := run(t, "", "lease", "free", key)
	if code != exitUsage || strings.Contains(out, "released") {
		t.Errorf("lease free: code %d, %q %q", code, out, e)
	}
	for _, want := range []string{"aivoicebus lease list " + key, "aivoicebus lease release " + key} {
		if !strings.Contains(e, want) {
			t.Errorf("no %q in %q", want, e)
		}
	}
	if _, out, _ := run(t, "", "lease", "list", key); !strings.Contains(out, key) || strings.Contains(out, "is free") || strings.Contains(out, "no leases") {
		t.Errorf("the lease is gone: %q", out)
	}
}

// Two different times for one lease are not guessed between.
func TestLeaseTakeRefusesBothTTLAndFor(t *testing.T) {
	mesh(t)
	t.Setenv("AIVOICEBUS_ME", sa)
	for _, args := range [][]string{
		{"--ttl", "1h", "--for", "2h"},
		{"--for=2h", "--ttl=1h"},
		{"-for", "2h", "-ttl", "2h"},
	} {
		code, out, e := run(t, "", append([]string{"lease", "take", "k", "--settle", "0s"}, args...)...)
		if code != exitUsage || out != "" || !strings.Contains(e, "--ttl") || !strings.Contains(e, "--for") {
			t.Errorf("%q: code %d, %q %q", args, code, out, e)
		}
	}
	if _, out, _ := run(t, "", "lease", "list"); !strings.Contains(out, "no leases") {
		t.Errorf("one was taken: %q", out)
	}
	// a --for that is a note's text is text
	if code, out, e := run(t, "", "lease", "take", "k", "--note", "--for", "--settle", "0s"); code != 0 || !strings.Contains(out, "you hold k") {
		t.Errorf("a note that reads like a flag: code %d, %q %q", code, out, e)
	}
}
