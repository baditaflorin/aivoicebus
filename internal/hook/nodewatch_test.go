package hook

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/baditaflorin/aivoicebus/internal/config"
	"github.com/baditaflorin/aivoicebus/internal/server"
	"github.com/baditaflorin/aivoicebus/internal/store"
	"github.com/baditaflorin/aivoicebus/internal/version"
)

// A node that stays silent while another answers is said once to the person, and said again only
// after it came back and went again.
func TestASilentNodeIsToldOnce(t *testing.T) {
	releaseMesh(t, version.Release, version.Release)
	start0 := startNodeWatch // in this process, so that the next start sees what it found
	startNodeWatch = watchNodes
	t.Cleanup(func() { startNodeWatch = start0 })
	s, err := store.Open(t.TempDir(), "n1")
	if err != nil {
		t.Fatal(err)
	}
	up := httptest.NewServer(server.NewHandler(s, "tok"))
	t.Cleanup(up.Close)
	var silent atomic.Bool
	silent.Store(true)
	other, err := store.Open(t.TempDir(), "n2")
	if err != nil {
		t.Fatal(err)
	}
	h := server.NewHandler(other, "tok")
	flaky := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if silent.Load() {
			http.Error(w, "away", http.StatusBadGateway)
			return
		}
		h.ServeHTTP(w, r)
	}))
	t.Cleanup(flaky.Close)
	t.Setenv("AIVOICEBUS_URL", up.URL+","+flaky.URL)

	now := time.Date(2026, 10, 1, 8, 0, 0, 0, time.UTC)
	set := at(t, now)
	const line = "gets no answer from the bus node "
	start := func(after time.Duration) string {
		set(now.Add(after))
		return runHook(t, "")
	}
	for _, after := range []time.Duration{0, 30 * time.Minute, 61 * time.Minute} {
		if got := start(after); strings.Contains(got, line) {
			t.Fatalf("told too soon, at %s: %q", after, got)
		}
	}
	if n := config.LoadNodeWatch().Silent[flaky.URL].Checks; n != 3 {
		t.Fatalf("looks that found it silent = %d, want 3", n)
	}
	got := start(62 * time.Minute)
	host := strings.TrimPrefix(flaky.URL, "http://")
	if !strings.Contains(got, "For the person, not the agent: this machine "+line+host+" (since 2026-10-01 08:00Z)") || strings.Contains(got, strings.TrimPrefix(up.URL, "http://")) {
		t.Fatalf("the line for the silent node only: %q", got)
	}
	if again := start(3 * time.Hour); strings.Contains(again, line) {
		t.Errorf("told twice: %q", again)
	}

	silent.Store(false)
	start(4 * time.Hour)
	if left := config.LoadNodeWatch().Silent; len(left) != 0 {
		t.Fatalf("it answers again, and is still recorded: %+v", left)
	}
	silent.Store(true)
	for _, after := range []time.Duration{5 * time.Hour, 6 * time.Hour, 7 * time.Hour} {
		start(after)
	}
	if got := start(8 * time.Hour); !strings.Contains(got, line+host) {
		t.Errorf("a new silence is told again: %q", got)
	}
}
