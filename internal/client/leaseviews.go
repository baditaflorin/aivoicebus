package client

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/baditaflorin/aivoicebus/internal/msg"
)

// LeaseViews is what each node that answers lists as live leases, in that node's own order, which
// msg.JudgeClaim needs: one node's list does not show what the others were told. It returns once a
// majority answered and the rest have had a moment more, so a node that is down costs little, and it
// fails only when no node answered.
func (c *Client) LeaseViews() ([][]msg.Lease, error) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	type result struct {
		view []msg.Lease
		err  error
	}
	got := make(chan result, len(c.URLs))
	for _, u := range c.URLs {
		one := c.attempt()
		one.Timeout = min(c.timeout(), gatherTimeout)
		go func() {
			var r result
			_, r.err = one.onceCtx(ctx, u, http.MethodGet, "/v1/leases", nil, &r.view)
			got <- r
		}()
	}
	var views [][]msg.Lease
	var refusal, last error
	var late <-chan time.Time
	for n := 0; n < len(c.URLs); n++ {
		select {
		case r := <-got:
			var se *StatusError
			switch {
			case r.err == nil:
				views = append(views, r.view)
			case errors.As(r.err, &se):
				refusal = r.err
			default:
				last = r.err
			}
		case <-late:
			return views, nil
		}
		if late == nil && len(views) >= msg.LeaseMajority(len(c.URLs)) {
			t := time.NewTimer(c.hedgeDelay())
			defer t.Stop()
			late = t.C
		}
	}
	switch {
	case len(views) > 0:
		return views, nil
	case refusal != nil:
		return nil, refusal
	case last != nil:
		return nil, unreachable(last)
	}
	return nil, ErrNoURL
}
