package cli

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/baditaflorin/aivoicebus/internal/server"
	"github.com/baditaflorin/aivoicebus/internal/store"
)

func TestStatsIsTheScorecard(t *testing.T) {
	mesh(t)
	present(t, sa)
	id := sendTask(t, boss, "lap", "build the docs")
	t.Setenv("AIVOICEBUS_ME", sa)
	for _, args := range [][]string{{"claim", id, "--settle", "1ms"}, {"reply", "--re", id, "built them"}} {
		if code, out, e := run(t, "", args...); code != 0 {
			t.Fatalf("%v: %d %q %q", args, code, out, e)
		}
	}
	code, out, e := run(t, "", "stats", "--json")
	var v statsView
	if code != 0 || json.Unmarshal([]byte(out), &v) != nil || v.Tasks == nil {
		t.Fatalf("stats --json: %d %q %q", code, out, e)
	}
	if v.Tasks.Sent != 1 || v.Tasks.Taken != 1 || v.Tasks.Closed != 1 || v.Tasks.ClosedAlone != 1 || v.NodesLive != 1 || v.Nodes != 1 {
		t.Errorf("stats = %+v %+v", v, *v.Tasks)
	}
	_, text, _ := run(t, "", "stats")
	for _, want := range []string{"closed without the person", "1 of 1 closed (100%)", "time to claim", "characters printed per session", "live nodes", "1 of 1"} {
		if !strings.Contains(text, want) {
			t.Errorf("stats lacks %q:\n%s", want, text)
		}
	}
	if code, _, _ := run(t, "", "stats", "--since", "soon"); code != exitUsage {
		t.Errorf("--since soon: %d", code)
	}
}

// A node from before it counted tasks leaves the rest of the scorecard standing.
func TestStatsOnAnOldNodeSaysSo(t *testing.T) {
	st, err := store.Open(t.TempDir(), "n1")
	if err != nil {
		t.Fatal(err)
	}
	h := server.NewHandler(st, "tok")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/stats" {
			http.NotFound(w, r)
			return
		}
		h.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("AIVOICEBUS_URL", srv.URL)
	t.Setenv("AIVOICEBUS_TOKEN", "tok")
	code, out, e := run(t, "", "stats")
	if code != 0 || !strings.Contains(out, "from before they counted tasks") || !strings.Contains(out, "live nodes") {
		t.Errorf("%d %q %q", code, out, e)
	}
}
