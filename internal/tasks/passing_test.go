package tasks

import (
	"testing"

	"github.com/baditaflorin/aivoicebus/internal/msg"
)

func TestOnlyAPlainNoteToEveryoneThatNamesNothingOfMinePasses(t *testing.T) {
	names := []string{"lap", "lap-m4", "shop"}
	note := msg.Message{From: "mac/claude.1111", To: "all", Body: "moved the third service to the new host"}
	with := func(change func(*msg.Message)) msg.Message {
		m := note
		change(&m)
		return m
	}
	for why, m := range map[string]msg.Message{
		"a plain note":             note,
		"an fyi":                   with(func(m *msg.Message) { m.Prio = msg.PrioFYI }),
		"a longer word holds it":   with(func(m *msg.Message) { m.Body = "the workshop laptops are done" }),
		"to every tool everywhere": with(func(m *msg.Message) { m.To = "*/*" }),
	} {
		if !PassingNote(m, names) {
			t.Errorf("%s does not pass: %+v", why, m)
		}
	}
	for why, m := range map[string]msg.Message{
		"direct":                 with(func(m *msg.Message) { m.To = "lap/codex.bbbb" }),
		"to the machine":         with(func(m *msg.Message) { m.To = "lap" }),
		"a selector":             with(func(m *msg.Message) { m.To = "@repo=shop" }),
		"a tool":                 with(func(m *msg.Message) { m.To = "*/codex" }),
		"urgent":                 with(func(m *msg.Message) { m.Prio = msg.PrioUrgent }),
		"a task":                 with(func(m *msg.Message) { m.Kind = msg.KindTask }),
		"a question":             with(func(m *msg.Message) { m.Kind = msg.KindQuestion }),
		"an end":                 with(func(m *msg.Message) { m.Kind = msg.KindEnd }),
		"a reply":                with(func(m *msg.Message) { m.Re = "00000000a1" }),
		"a correction":           with(func(m *msg.Message) { m.Amends = &msg.Amends{} }),
		"the person's":           with(func(m *msg.Message) { m.Body = msg.AskPrefix + "which one?" }),
		"the node's":             with(func(m *msg.Message) { m.From = msg.SystemHost + "/node" }),
		"names my repository":    with(func(m *msg.Message) { m.Body = "Shop: main is red" }),
		"names my machine":       with(func(m *msg.Message) { m.Body = "reboot of lap-m4 tonight" }),
		"names my short machine": with(func(m *msg.Message) { m.Body = "(lap) disk nearly full" }),
	} {
		if PassingNote(m, names) {
			t.Errorf("%s passes: %+v", why, m)
		}
	}
}
