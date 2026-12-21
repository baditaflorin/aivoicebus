package sound

import (
	"errors"
	"fmt"
	"strings"

	"github.com/baditaflorin/aivoicebus/internal/config"
)

// Why says why Play(e, o) would make no tap now, in a few words a person can act on, and "" when it would. It
// is for a command that was asked for a tap on purpose (`aivoicebus after`) and owes the person a line about it:
// Play itself says nothing, because a hook must not stop or talk over a missing trackpad.
//
// It asks the questions Play asks, in its order, and changes nothing (the gap between two taps of one event is
// read, not taken). The two are kept in step by a test that runs both over the same situations
// (TestWhyAgreesWithPlay): a new reason for Play to stay still that is not here fails it.
func Why(e Event, o Options) string {
	if !Enabled() {
		return "sounds are off (aivoicebus sound on)"
	}
	if !o.Urgent && config.LoadQuiet().Active(now()) {
		return "quiet hours are on (aivoicebus quiet)"
	}
	s := Load()
	if !s.IgnoreFocus {
		if modes, _ := ActiveFocus(); len(modes) > 0 {
			return "a macOS Focus is on (" + strings.Join(modes, ", ") + ")"
		}
	}
	gapMu.Lock()
	last, ok := played[e]
	gapMu.Unlock()
	if ok && now().Sub(last) < minGap {
		return fmt.Sprintf("another %s tap was made less than a second ago", e)
	}
	p, err := Resolve(s.Name(e), e)
	if errors.Is(err, errSilent) {
		return fmt.Sprintf("the %s event is set to off (aivoicebus sound set %s default)", e, e)
	}
	if err != nil {
		return err.Error()
	}
	if _, err := commands(s, p); err != nil {
		return "no output can tap: " + err.Error()
	}
	return ""
}
