package wants

import (
	"slices"
	"time"

	"github.com/baditaflorin/aivoicebus/internal/msg"
)

// Want is one thing the desired-state records on the bus say this machine should have (msg.DesiredOf),
// and how this machine compares.
type Want struct {
	Msg  msg.Message // who set it, when and until when
	Cond msg.Cond
	Met  bool
	// Unchecked: this machine cannot tell, which is not "missing". Why says why not.
	Unchecked bool
	Why       string
	Found     string // the version a tool said, when it is not enough
}

// notListed is why a tool that nobody listed here is not asked.
const notListed = "not on this machine's list of tools (~/.config/aivoicebus/tools)"

// Desired compares this machine with the records in ms (what a node still hands a reader here: withdrawn,
// replaced, expired and settled ones are not in it). Of several about one thing the latest counts, whoever
// sent it. The list is in the order of what the records are about. It reads; it changes nothing.
func Desired(e Env, ms []msg.Message, now time.Time) []Want {
	latest := map[string]Want{}
	for _, m := range ms {
		c, ok := msg.DesiredOf(m)
		if !ok || m.Expired(now) {
			continue
		}
		k := msg.DesiredSubject(c)
		if old, ok := latest[k]; ok && (old.Msg.At.After(m.At) || (old.Msg.At.Equal(m.At) && old.Msg.ID > m.ID)) {
			continue
		}
		latest[k] = Want{Msg: m, Cond: c}
	}
	keys := make([]string, 0, len(latest))
	for k := range latest {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	out := make([]Want, 0, len(keys))
	for _, k := range keys {
		w := latest[k]
		if w.Cond.Kind == msg.CondTool { // asked once: a second run could answer otherwise, or run out of time
			name, want := w.Cond.ToolArg()
			var t Tool
			if e.Tool != nil {
				t = e.Tool(name)
			}
			switch {
			case !t.Listed:
				w.Unchecked, w.Why = true, notListed
			case t.Unchecked != "":
				w.Unchecked, w.Why = true, t.Unchecked
			default:
				w.Found, w.Met = t.Version, atLeast(t.Version, want)
			}
		} else {
			w.Met = e.Met(w.Cond)
		}
		out = append(out, w)
	}
	return out
}
