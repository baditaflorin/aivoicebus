package store

import (
	"testing"
	"time"

	"github.com/baditaflorin/aivoicebus/internal/msg"
)

// A receipt that says nothing new is not written; one that says the message was read in full, after it was
// only counted, is, and so is a peer's copy, whose log must stay whole.
func TestAReceiptThatSaysNothingNewIsNotWritten(t *testing.T) {
	s, clock := retractStore(t)
	const reader = "lap/claude.a1"
	m := mustSend(t, s, msg.Message{From: "desk/claude.b2", To: reader, Body: "hello"})
	ack := func(via string) uint64 {
		t.Helper()
		before := s.VV()["n1"]
		*clock = clock.Add(time.Second)
		if err := s.AckWith(msg.Ack{ID: m.ID, By: reader, Via: via}); err != nil {
			t.Fatal(err)
		}
		return s.VV()["n1"] - before
	}
	for i, c := range []struct {
		via  string
		want uint64
	}{{msg.ViaHookCount, 1}, {msg.ViaHookCount, 0}, {msg.ViaInbox, 1}, {msg.ViaInbox, 0}, {msg.ViaCLI, 0}, {msg.ViaHookCount, 0}, {"", 1}} {
		if got := ack(c.via); got != c.want {
			t.Errorf("ack %d (%q) wrote %d records, want %d", i, c.via, got, c.want)
		}
	}
	rc, _ := s.Receipts(m.ID)
	if len(rc.Reads) != 1 || rc.Reads[0].Via != msg.ViaInbox {
		t.Errorf("receipts: %+v", rc.Reads)
	}
	if n, err := s.Merge([]msg.Record{{Origin: "n2", Seq: 1, Ack: &msg.Ack{ID: m.ID, By: reader, Via: msg.ViaInbox, At: *clock}}}); err != nil || n != 1 || s.VV()["n2"] != 1 {
		t.Errorf("a peer's copy: %d %v, vv %v", n, err, s.VV())
	}
}
