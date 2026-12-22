package client

import (
	"net/url"
	"time"

	"github.com/baditaflorin/aivoicebus/internal/msg"
)

// TaskStats asks every node how the tasks sent since since went, and takes the answer of the one that
// has seen the most of them (a node that is behind has counted fewer). A node from before it answers
// 404.
func (c *Client) TaskStats(since time.Time) (msg.TaskStats, error) {
	all, err := gather[msg.TaskStats](c, "/v1/stats?since="+url.QueryEscape(since.UTC().Format(time.RFC3339)))
	if err != nil {
		return msg.TaskStats{}, err
	}
	best := all[0]
	for _, st := range all[1:] {
		if st.Sent > best.Sent {
			best = st
		}
	}
	return best, nil
}
