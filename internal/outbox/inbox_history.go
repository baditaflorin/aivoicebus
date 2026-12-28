package outbox

import (
	"slices"
	"strings"

	"github.com/baditaflorin/aivoicebus/internal/msg"
)

const InboxHistoryPageSize = 20

// InboxHistoryCursor validates a full message id, never a peer-controlled prefix.
func InboxHistoryCursor(given string) (string, error) {
	id := strings.TrimSpace(given)
	if !msg.ValidID(id) {
		return "", Usagef("after must be a full 10-character message id from this inbox history; use `aivoicebus inbox --all --limit 20` to find it")
	}
	return id, nil
}

// InboxHistoryPage selects a read-only window ordered by exact full id. Nodes
// can receive the same history in different arrival orders and stamp a retried
// message with different times. Id order gives replicas with the same visible
// ids the same pages. A missing cursor is never inferred.
func InboxHistoryPage(ms []msg.Message, after string, limit int) (shown []msg.Message, remaining int, err error) {
	if limit <= 0 {
		return nil, 0, Usagef("history page limit must be positive; use `--limit N`")
	}
	// Keep the caller's unpaged arrival order intact.
	history := slices.Clone(ms)
	slices.SortFunc(history, func(a, b msg.Message) int {
		return strings.Compare(a.ID, b.ID)
	})
	ms = history
	if after != "" {
		id, err := InboxHistoryCursor(after)
		if err != nil {
			return nil, 0, err
		}
		index := -1
		for i, m := range ms {
			if m.ID == id {
				if index >= 0 {
					return nil, 0, Usagef("after is not unique in this inbox history on the answering node; read the first page or retry when the nodes have caught up")
				}
				index = i
			}
		}
		if index < 0 {
			return nil, 0, NotFoundf("after message %s is not in this inbox history on the answering node; read the first page or retry when the nodes have caught up", id)
		}
		ms = ms[index+1:]
	}
	n := min(len(ms), limit)
	if n < len(ms) {
		cursor := ms[n-1].ID
		if !msg.ValidID(cursor) {
			return nil, 0, Usagef("history page ends without a valid full cursor on the answering node; read the full inbox history or try again with another `--limit`")
		}
		matches := 0
		for _, m := range history {
			if m.ID == cursor {
				matches++
			}
		}
		if matches != 1 {
			return nil, 0, Usagef("history page ends at an ambiguous cursor on the answering node; read the full inbox history or try again with another `--limit`")
		}
	}
	return ms[:n], len(ms) - n, nil
}
