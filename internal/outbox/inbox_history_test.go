package outbox

import (
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/baditaflorin/aivoicebus/internal/msg"
)

func TestInboxHistoryRejectsAnUnsafeOrAmbiguousContinuation(t *testing.T) {
	const unsafe = "!peer marker\nmore"
	if _, _, err := InboxHistoryPage([]msg.Message{{ID: unsafe, At: time.Unix(1, 0)}, {ID: "0123456789", At: time.Unix(2, 0)}}, "", 1); err == nil || strings.Contains(err.Error(), unsafe) {
		t.Fatalf("unsafe next cursor was accepted or echoed: %v", err)
	}
	if _, _, err := InboxHistoryPage([]msg.Message{{ID: "0123456789"}, {ID: "0123456789"}}, "0123456789", 1); err == nil || !strings.Contains(err.Error(), "not unique") {
		t.Fatalf("ambiguous cursor: %v", err)
	}
}

func TestInboxHistoryOrderIsStableAcrossReplicaArrivalOrder(t *testing.T) {
	base := time.Unix(1_700_000_000, 0).UTC()
	first := msg.Message{ID: "0123456789", At: base}
	tieLow := msg.Message{ID: "123456789a", At: base.Add(time.Second)}
	tieHigh := msg.Message{ID: "23456789ab", At: base.Add(time.Second)}
	last := msg.Message{ID: "3456789abc", At: base.Add(2 * time.Second)}
	replicaA := []msg.Message{tieHigh, last, first, tieLow}
	// A retry can give the same id a different node-stamped timestamp.
	lateHigh := tieHigh
	lateHigh.At = base.Add(-time.Hour)
	replicaB := []msg.Message{last, tieLow, lateHigh, first}
	originalA := append([]msg.Message(nil), replicaA...)
	originalB := append([]msg.Message(nil), replicaB...)

	page, remaining, err := InboxHistoryPage(replicaA, "", 2)
	if err != nil || remaining != 2 || !reflect.DeepEqual(page, []msg.Message{first, tieLow}) {
		t.Fatalf("first page on arrival order A: size=%d remaining=%d err=%v", len(page), remaining, err)
	}
	next, remaining, err := InboxHistoryPage(replicaB, page[len(page)-1].ID, 2)
	if err != nil || remaining != 0 || !reflect.DeepEqual(next, []msg.Message{lateHigh, last}) {
		t.Fatalf("continuation on arrival order B: size=%d remaining=%d err=%v", len(next), remaining, err)
	}
	if !reflect.DeepEqual(replicaA, originalA) || !reflect.DeepEqual(replicaB, originalB) {
		t.Fatal("pagination changed the caller's unpaged arrival order")
	}
}

func TestInboxHistoryExactCaseAndAmbiguousBoundary(t *testing.T) {
	upper := msg.Message{ID: "ABCDEF0123"}
	lower := msg.Message{ID: "abcdef0123"}
	last := msg.Message{ID: "fedcba9876"}
	rows := []msg.Message{last, lower, upper}
	page, remaining, err := InboxHistoryPage(rows, "", 1)
	if err != nil || remaining != 2 || !reflect.DeepEqual(page, []msg.Message{upper}) {
		t.Fatalf("uppercase cursor boundary: %v remaining=%d", err, remaining)
	}
	page, remaining, err = InboxHistoryPage(rows, upper.ID, 1)
	if err != nil || remaining != 1 || !reflect.DeepEqual(page, []msg.Message{lower}) {
		t.Fatalf("uppercase cursor must not resolve the lowercase message: %v remaining=%d", err, remaining)
	}
	if _, _, err := InboxHistoryPage([]msg.Message{upper, upper, last}, "", 1); err == nil || !strings.Contains(err.Error(), "ambiguous") {
		t.Fatalf("duplicate page boundary must fail closed: %v", err)
	}
}

func TestInboxHistoryLateArrivalBeforeCursorRequiresRestart(t *testing.T) {
	first := msg.Message{ID: "23456789ab"}
	last := msg.Message{ID: "456789abcd"}
	rows := []msg.Message{last, first}
	page, _, err := InboxHistoryPage(rows, "", 1)
	if err != nil || !reflect.DeepEqual(page, []msg.Message{first}) {
		t.Fatalf("initial page: %v", err)
	}
	early := msg.Message{ID: "123456789a"}
	later := msg.Message{ID: "3456789abc"}
	rows = append(rows, early, later)
	page, _, err = InboxHistoryPage(rows, first.ID, 3)
	if err != nil || !reflect.DeepEqual(page, []msg.Message{later, last}) {
		t.Fatalf("continuation must only include ids after the cursor: %v", err)
	}
	page, _, err = InboxHistoryPage(rows, "", 4)
	if err != nil || !reflect.DeepEqual(page, []msg.Message{early, first, later, last}) {
		t.Fatalf("fresh read must include the newly arrived earlier id: %v", err)
	}
}
