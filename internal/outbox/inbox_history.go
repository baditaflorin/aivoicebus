package outbox

import (
	"strings"

	"github.com/baditaflorin/aivoicebus/internal/msg"
)

const InboxHistoryPageSize = 20

// InboxHistoryCursor validates a full message id, never a peer-controlled prefix.
func InboxHistoryCursor(given string) (string, error) {
	id := strings.ToLower(strings.TrimSpace(given))
	if !msg.ValidRetractID(id) {
		return "", Usagef("after must be a full 10-character message id from this inbox history; use `aivoicebus inbox --all --limit 20` to find it")
	}
	return id, nil
}

// InboxHistoryPage selects a read-only window in the answering node's current
// historical inbox order. It retains tombstones, amendments and read messages;
// an absent cursor is an error, never a silent restart or an inferred position.
func InboxHistoryPage(ms []msg.Message, after string, limit int) (shown []msg.Message, remaining int, err error) {
	if limit <= 0 {
		return nil, 0, Usagef("history page limit must be positive; use `--limit N`")
	}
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
	if n < len(ms) && !msg.ValidRetractID(ms[n-1].ID) {
		return nil, 0, Usagef("history page ends without a valid full cursor on the answering node; read the full inbox history or try again with another `--limit`")
	}
	return ms[:n], len(ms) - n, nil
}
