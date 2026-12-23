package hook

import (
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"sync"
	"testing"

	"github.com/baditaflorin/aivoicebus/internal/msg"
)

// Only the prompt hook tells the nodes that the person writes in this session, and only when the prompt is the
// person's. An agent at work alone, whose tool hooks and watcher run all the time, must not look like a person at
// the keyboard: a machine's tasks would go to it first.
func TestOnlyThePromptHookSaysThePersonIsWriting(t *testing.T) {
	a := newAtWork(t, deliverAll)
	everyPrompt(t)
	node, err := url.Parse(os.Getenv("AIVOICEBUS_URL"))
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	reads, said := 0, 0
	through := httputil.NewSingleHostReverseProxy(node)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/inbox" {
			mu.Lock()
			reads++
			if r.URL.Query().Has(msg.ParamPrompt) {
				said++
			}
			mu.Unlock()
		}
		through.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	t.Setenv("AIVOICEBUS_URL", srv.URL)
	during := func(what func()) (int, int) {
		mu.Lock()
		reads, said = 0, 0
		mu.Unlock()
		what()
		mu.Lock()
		defer mu.Unlock()
		return reads, said
	}
	written := func() bool {
		for _, e := range a.s.Roster() {
			if e.Me == workMe {
				return !e.Prompted.IsZero()
			}
		}
		return false
	}

	a.asked("8080")
	if n, said := during(a.look); n == 0 || said != 0 {
		t.Errorf("the watcher read %d times and said %d times that the person writes here", n, said)
	}
	for _, event := range []string{"tool", "turn"} {
		if _, said := during(func() { a.hook(event, nil) }); said != 0 {
			t.Errorf("--event %s said that the person writes here", event)
		}
	}
	for _, p := range []string{"<task-notification>\ndone</task-notification>",
		"Another Claude session sent a message:\n<cross-session-message from=\"x\">hello</cross-session-message>"} {
		if n, said := during(func() { a.hook("prompt", map[string]any{"prompt": p}) }); n == 0 || said != 0 {
			t.Errorf("%d reads, %d of them take this for the person: %q", n, said, p)
		}
	}
	if written() {
		t.Error("the node has the person writing in a session where only an agent worked")
	}
	if n, said := during(func() { a.hook("prompt", map[string]any{"prompt": "carry on"}) }); said != 1 || !written() { // the other read is for what waits for the person
		t.Errorf("the person wrote: %d of %d reads say so, want 1; the node knows: %v", said, n, written())
	}
}
