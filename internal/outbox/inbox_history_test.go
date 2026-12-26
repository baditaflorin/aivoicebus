package outbox

import (
	"strings"
	"testing"

	"github.com/baditaflorin/aivoicebus/internal/msg"
)

func TestInboxHistoryRejectsAnUnsafeOrAmbiguousContinuation(t *testing.T) {
	const unsafe = "peer marker\nmore"
	if _, _, err := InboxHistoryPage([]msg.Message{{ID: unsafe}, {ID: "0123456789"}}, "", 1); err == nil || strings.Contains(err.Error(), unsafe) {
		t.Fatalf("unsafe next cursor was accepted or echoed: %v", err)
	}
	if _, _, err := InboxHistoryPage([]msg.Message{{ID: "0123456789"}, {ID: "0123456789"}}, "0123456789", 1); err == nil || !strings.Contains(err.Error(), "not unique") {
		t.Fatalf("ambiguous cursor: %v", err)
	}
}
