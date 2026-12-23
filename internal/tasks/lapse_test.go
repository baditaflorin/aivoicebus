package tasks

import (
	"context"
	"errors"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/baditaflorin/aivoicebus/internal/client"
	"github.com/baditaflorin/aivoicebus/internal/msg"
	"github.com/baditaflorin/aivoicebus/internal/server"
	"github.com/baditaflorin/aivoicebus/internal/store"
)

// The node saying that nobody took a task is not a reply to it: a wait for replies in its thread
// goes on and leaves the line unread, and a wait that shows progress shows it.
func TestANodesUntakenLineIsNotAReply(t *testing.T) {
	const me = "desk/claude.z9"
	var shift atomic.Int64
	s, err := store.Open(t.TempDir(), "n1")
	if err != nil {
		t.Fatal(err)
	}
	s.SetClock(func() time.Time { return time.Now().Add(time.Duration(shift.Load())) })
	srv := httptest.NewServer(server.NewHandler(s, "tok"))
	defer srv.Close()
	c := &client.Client{URLs: []string{srv.URL}, Token: "tok"}
	task, err := c.Send(msg.Message{ID: msg.NewID(), From: me, To: "lap", Kind: msg.KindTask, Body: "build the docs"})
	if err != nil {
		t.Fatal(err)
	}
	shift.Store(int64(msg.EscalateAfter + time.Minute))
	got, err := Wait(context.Background(), c, me, Filter{Thread: task.Thread}, 200*time.Millisecond, 50*time.Millisecond)
	if !errors.Is(err, ErrTimeout) {
		t.Fatalf("the line ended the wait: %+v %v", got, err)
	}
	var shown []msg.Message
	_, err = Wait(context.Background(), c, me, Filter{Thread: task.Thread, Progress: func(m msg.Message) { shown = append(shown, m) }}, 200*time.Millisecond, 50*time.Millisecond)
	if !errors.Is(err, ErrTimeout) || len(shown) != 1 || !msg.IsLapse(shown[0]) {
		t.Fatalf("shown = %+v (%v): the first wait must leave it unread", shown, err)
	}
}
