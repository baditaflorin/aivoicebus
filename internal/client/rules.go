package client

import (
	"net/url"

	"github.com/baditaflorin/aivoicebus/internal/msg"
)

// Rules is the messages shaped like standing rules that reach me, read or not, with each signature and
// person mark judged here (msg.StandingRules picks what stands). A node that predates them answers
// that it has no such thing, and the list is empty: a new session then has the rules among its unread.
func (c *Client) Rules(me string) ([]msg.Message, error) {
	q := "/v1/rules?me=" + url.QueryEscape(me)
	if l := c.declared().String(); l != "" {
		q += "&" + msg.ParamLabels + "=" + url.QueryEscape(l)
	}
	var ms []msg.Message
	if err := c.do(c.URLs, "GET", q, nil, &ms); err != nil {
		if IsNotFound(err) {
			return nil, nil
		}
		return nil, err
	}
	Check(ms)
	return c.keepLane(ms), nil
}
