package cli

import (
	"fmt"
	"slices"
	"strings"

	"github.com/baditaflorin/aivoicebus/internal/config"
	"github.com/baditaflorin/aivoicebus/internal/msg"
	"github.com/baditaflorin/aivoicebus/internal/outbox"
	"github.com/baditaflorin/aivoicebus/internal/wants"
)

// `task --install TOOL VERSION` writes the text of an install or update and its done-when together, so a
// machine that already has it closes the task by itself, and a later one about the same tool replaces it.
// Only when the install is all the task asks: see alone.
type install struct {
	text  string
	cond  msg.Cond
	flags []string // --done-when and, when none was given, --key
}

func newInstall(tool, version string, rest []string, s Streams) (*install, error) {
	given := func(name string) bool {
		return slices.ContainsFunc(rest, func(a string) bool {
			k, _, _ := strings.Cut(strings.TrimLeft(a, "-"), "=")
			return strings.HasPrefix(a, "-") && k == name
		})
	}
	if given("done-when") {
		return nil, outbox.Usagef("--install writes its own --done-when: give one of the two")
	}
	c, err := msg.InstallCond(tool, version)
	if err != nil {
		return nil, outbox.Usagef("%v", err)
	}
	in := &install{text: msg.InstallText(tool, version), cond: c, flags: []string{"--done-when", c.String()}}
	if !given("key") {
		if key := "install:" + strings.ToLower(tool); msg.ValidWantKey(key) {
			in.flags = append(in.flags, "--key", key)
		}
	}
	return in, nil
}

// alone settles what goes with the text, given whether the task says anything besides the install. It
// does not: the done-when and key. It does: neither, since those words are work a version check cannot
// see. A machine that has the version would close the task with them unread, and a later install's key
// would replace it.
func (in *install) alone(others bool, s Streams) {
	if !others {
		noteUnlisted(in.cond, s)
		return
	}
	in.flags = nil
	fmt.Fprintf(s.Err, "  note: your words go with this task, so it has no done-when: a machine that already has it would close the task with them unread. `task MACHINE --install TOOL VERSION` with nothing else closes itself\n")
}

// noteUnlisted tells the sender of a tool condition that only a machine whose person listed the tool
// checks it.
func noteUnlisted(c msg.Cond, s Streams) {
	if c.Kind != msg.CondTool {
		return
	}
	if name, _ := c.ToolArg(); !msg.CheckableTool(name) {
		fmt.Fprintf(s.Err, "  note: %s is not a built-in check: a machine checks it only if %s is a line of its ~/.config/aivoicebus/tools\n", name, name)
	}
}

// hintInstall says, for a task that reads as an install or update and has no condition, which one it
// could carry. A hint only: the task is sent as written.
func hintInstall(words, rest []string, s Streams) {
	text := strings.Join(words, " ")
	// a text that starts with a tag was put together by another command (handoff)
	if strings.HasPrefix(text, "[") || slices.ContainsFunc(rest, func(a string) bool {
		return strings.HasPrefix(strings.TrimLeft(a, "-"), "done-when") || strings.HasPrefix(a, "[")
	}) {
		return
	}
	if add := msg.InstallHint(text, wants.AddedTools(config.Dir())); add != "" {
		fmt.Fprintf(s.Err, "  hint: this reads as an install or update. Sent with %q and no other words, a machine that already has it closes the task itself, offering it to no session; this one is sent as written\n", add)
	}
}
