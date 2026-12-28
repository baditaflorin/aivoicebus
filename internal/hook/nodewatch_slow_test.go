package hook

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/baditaflorin/aivoicebus/internal/config"
	"github.com/baditaflorin/aivoicebus/internal/server"
	"github.com/baditaflorin/aivoicebus/internal/store"
	"github.com/baditaflorin/aivoicebus/internal/version"
)

// A node that always answers, only slowly, is not silent.
func TestASlowNodeIsNotSilent(t *testing.T) {
	releaseMesh(t, version.Release, version.Release)
	var urls string
	for _, delay := range []time.Duration{0, 1200 * time.Millisecond} {
		s, err := store.Open(t.TempDir(), "n")
		if err != nil {
			t.Fatal(err)
		}
		h := server.NewHandler(s, "tok")
		node := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			time.Sleep(delay)
			h.ServeHTTP(w, r)
		}))
		t.Cleanup(node.Close)
		urls += "," + node.URL
	}
	t.Setenv("AIVOICEBUS_URL", urls[1:])
	watchNodes()
	w := config.LoadNodeWatch()
	if w.Checked.IsZero() {
		t.Fatal("no look was taken")
	}
	if len(w.Silent) != 0 {
		t.Errorf("a node that answered is recorded silent: %+v", w.Silent)
	}
}
