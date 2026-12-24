package client

import (
	"maps"
	"sync"
	"time"

	"github.com/baditaflorin/aivoicebus/internal/msg"
)

// labelsNow is the clock of DeclareFrom's cache (a variable so that a test can move it).
var labelsNow = time.Now

// DeclareFrom makes c declare the labels f gives, worked out again at most every ttl, in place of the Labels it was
// given once. A worker or a forwarder runs for days and declares with every poll, and the fleet view shows the facts
// of the session on a machine that declared last: labels kept from the start would show the machine as it was when
// the process began (a tool installed since still reads as the old version until the process restarts). Labels is set
// to the first answer, for code that reads it directly. Safe for reads from several goroutines.
func (c *Client) DeclareFrom(f func() msg.Labels, ttl time.Duration) {
	var (
		mu   sync.Mutex
		have bool
		at   time.Time
		cur  msg.Labels
	)
	c.LabelsFn = func() msg.Labels {
		mu.Lock()
		defer mu.Unlock()
		if now := labelsNow(); !have || now.Before(at) || now.Sub(at) >= ttl {
			cur, at, have = f(), now, true
		}
		return maps.Clone(cur) // a caller may change what it gets: not the next read's
	}
	c.Labels = c.LabelsFn()
}

// declared is the labels a read declares: what LabelsFn says now, else Labels.
func (c *Client) declared() msg.Labels {
	if c.LabelsFn != nil {
		return c.LabelsFn()
	}
	return c.Labels
}
