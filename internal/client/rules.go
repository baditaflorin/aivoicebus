package client

import (
	"errors"
	"net/url"
	"syscall"

	"github.com/baditaflorin/aivoicebus/internal/config"
	"github.com/baditaflorin/aivoicebus/internal/msg"
	"github.com/baditaflorin/aivoicebus/internal/person"
)

// Rules is the person's standing rules that reach me, read or not: the node picks the latest of each
// name and scope among those a key this machine enrolled has signed, and each is judged again here
// (msg.StandingRules says what stands). A machine that enrolled no key asks nothing. An error means the
// rules were not read, which does not mean that none stand; a node that predates them answers with one.
func (c *Client) Rules(me string) ([]msg.Message, error) {
	keys, err := person.Trusted()
	switch {
	case config.Dir() == "" || errors.Is(err, syscall.ENOTDIR):
		return nil, nil // no home, or a file where its folder would be: no list of keys can ever have been here
	case err != nil || len(keys) == 0:
		return nil, err
	}
	q := url.Values{"me": {me}}
	for _, k := range keys {
		q.Add("key", k.Public)
	}
	if l := c.declared().String(); l != "" {
		q.Set(msg.ParamLabels, l)
	}
	var ms []msg.Message
	if err := c.do(c.URLs, "GET", "/v1/rules?"+q.Encode(), nil, &ms); err != nil {
		return nil, err
	}
	Check(ms)
	return c.keepLane(ms), nil
}
