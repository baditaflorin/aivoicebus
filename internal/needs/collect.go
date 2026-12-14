package needs

import (
	"github.com/baditaflorin/aivoicebus/internal/client"
	"github.com/baditaflorin/aivoicebus/internal/msg"
)

// NodesTooOld is what a list says when the nodes cannot be looked through without marking the person
// present on their roster (they predate msg.FeatureInboxPeek).
const NodesTooOld = "the nodes are too old to look without marking the person present"

// ForMachine asks the nodes what waits unread for host's person (a look on their behalf: it never
// makes the person a session on the roster and acknowledges nothing) and returns it as items. A
// machine token reaches only its own machine's person; the second result says, when it is not "", why
// the person's inbox was not looked at.
func ForMachine(c *client.Client, host string, o Options) (items []Item, notChecked string, err error) {
	h, err := c.Health()
	if err != nil {
		return nil, "", err
	}
	if !h.Has(msg.FeatureInboxPeek) {
		return nil, NodesTooOld, nil
	}
	ms, err := c.Peek(host + "/human")
	if err != nil {
		return nil, "", err
	}
	return FromMessages(host, ms, o), "", nil
}
