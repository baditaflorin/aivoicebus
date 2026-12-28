package hook

import (
	"fmt"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/baditaflorin/aivoicebus/internal/client"
	"github.com/baditaflorin/aivoicebus/internal/config"
	"github.com/baditaflorin/aivoicebus/internal/view"
)

// A node that stops answering this machine is silent: everything goes through the others, so nobody
// notices until there are no others. A session start therefore has each node looked at now and then,
// by a process of its own (`hook --event nodes`) that nobody waits for, and, once one has stayed
// silent, tells the person once. The mesh-watch on a node host (deploy/mesh-watch.sh) sees what the
// nodes see of each other; this sees what this machine sees.

// startNodeWatch starts that process when a look is due. The look has the time any request gives a
// node, far more than a session start could spend: a node that answers slowly is not silent. A
// variable so that a test can look in its own process.
var startNodeWatch = func() {
	if c, err := client.FromEnv(); err == nil && len(c.URLs) >= 2 && config.LoadNodeWatch().Due(clock()) {
		startSelf("hook", "--event", "nodes")
	}
}

// watchNodes looks at every node when a look is due, and records who answered. With one node there
// is nothing to compare it with.
func watchNodes() {
	c, err := client.FromEnv()
	if err != nil || len(c.URLs) < 2 || !config.LoadNodeWatch().Due(clock()) {
		return
	}
	mine := false // sessions often start together: one of them looks
	if config.UpdateNodeWatch(func(w *config.NodeWatch) {
		if now := clock(); w.Due(now) {
			w.Checked, mine = now, true
		}
	}) != nil || !mine {
		return
	}
	var mu sync.Mutex
	var wg sync.WaitGroup
	answered := map[string]bool{}
	for _, u := range c.URLs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			one := &client.Client{URLs: []string{u}, Token: c.Token}
			_, err := one.Health()
			mu.Lock()
			defer mu.Unlock()
			answered[u] = !client.IsUnreachable(err) // a node that refuses is there
		}()
	}
	wg.Wait()
	_ = config.UpdateNodeWatch(func(w *config.NodeWatch) { w.Note(clock(), answered) })
}

// nodeNotice is the line for the person about the nodes that stayed silent, and which they are
// ("" when there is nothing new to say, or during quiet hours).
func nodeNotice(urls []string, now time.Time, quiet bool) (line string, said []string) {
	if quiet {
		return "", nil
	}
	w := config.LoadNodeWatch()
	if said = w.Untold(now, urls); len(said) == 0 {
		return "", nil
	}
	var who []string
	for _, u := range said {
		host := u
		if p, err := url.Parse(u); err == nil && p.Host != "" {
			host = p.Host // never a user name or password written into the address
		}
		who = append(who, fmt.Sprintf("%s (since %s)", view.OneLine(host, 80), w.Silent[u].Since.UTC().Format("2006-01-02 15:04Z")))
	}
	return fmt.Sprintf("[aivoicebus] For the person, not the agent: this machine gets no answer from the bus node %s, while other nodes answer. Messages still go through those. `aivoicebus mesh` shows each node; a node that is gone for good is taken out of AIVOICEBUS_URL (~/.config/aivoicebus/env) or retired from the signed node list. Agent: tell the user this line once; change nothing.", strings.Join(who, " and ")), said
}

// toldNodes records that the person was told about each node, after the line was handed over.
func toldNodes(urls []string) {
	if len(urls) == 0 {
		return
	}
	_ = config.UpdateNodeWatch(func(w *config.NodeWatch) {
		for _, u := range urls {
			if s, ok := w.Silent[u]; ok {
				s.Told = true
				w.Silent[u] = s
			}
		}
	})
}
