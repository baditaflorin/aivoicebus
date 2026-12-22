package server

import (
	"net/http"
	"time"

	"github.com/baditaflorin/aivoicebus/internal/store"
)

// taskStats is GET /v1/stats?since=RFC3339: how the tasks for agents sent since then went, as counts
// only (msg.TaskStats), so whoever may read the node's health may read it.
func taskStats(s *store.Store, js func(http.ResponseWriter, any)) principalHandler {
	return func(w http.ResponseWriter, r *http.Request, _ Principal) {
		since, err := time.Parse(time.RFC3339, r.URL.Query().Get("since"))
		if err != nil {
			http.Error(w, "bad request: since is a time like 2026-12-01T00:00:00Z", http.StatusBadRequest)
			return
		}
		js(w, s.TaskStats(since))
	}
}
