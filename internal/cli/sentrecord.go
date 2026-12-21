package cli

import (
	"github.com/baditaflorin/aivoicebus/internal/client"
	"github.com/baditaflorin/aivoicebus/internal/outbox"
)

// sentRecord hands the client what this machine remembers sending (the outbox's sent.json: ids, senders,
// never text), so that a claim or an answer to one of those is felt by the person who sent it
// (client/sound_mine.go). The client cannot read it itself: the outbox imports the client.
func sentRecord(host string) map[string]string {
	ids := map[string]string{}
	for _, s := range outbox.SentFrom(host) {
		ids[s.ID] = s.From
	}
	return ids
}

func init() { client.SentRecord = sentRecord }
