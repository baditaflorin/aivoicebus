package hook

import (
	"time"

	"github.com/baditaflorin/aivoicebus/internal/tasks"
)

// What a hook may spend running tools for tool: conditions, inside its own deadline (Deadline,
// PromptDeadline). What does not fit is not known yet: the message is shown, and the next run asks again.
var (
	startProbeBudget  = 700 * time.Millisecond
	promptProbeBudget = 150 * time.Millisecond
)

// settleMet closes each message whose done-when is true on this machine (tasks.CloseMet). The hook has
// already left them out of its output.
func (a *ackSet) settleMet() {
	if a == nil {
		return
	}
	tasks.CloseMet(a.c, a.me, a.met)
}
