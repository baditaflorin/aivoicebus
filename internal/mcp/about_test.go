package mcp

import (
	"strings"
	"testing"

	"github.com/baditaflorin/aivoicebus/internal/msg"
)

// aivoicebus_send with about owner:SUBJECT answers a group question from the owner record instead of sending it;
// about the subject alone, the question goes and the owner is named beside it.
func TestSendAboutThroughMCP(t *testing.T) {
	s, st := start(t)
	pve := msg.Labels{"role": "pve", "tool": "claude"}
	other := msg.Labels{"tool": "claude"}
	st.InboxFor("imac/claude.pve1", false, pve)
	st.InboxFor("imac/claude.b5c9", false, other)
	recordOwner(t, "imac/claude.fce3", "0mcp:vm701", "machine=imac needs=role:pve")

	args := map[string]any{"to": "*/claude", "kind": "question", "body": "who tunes vm701?", "about": "owner:0mcp:vm701"}
	text, isErr := s.call("aivoicebus_send", args)
	if !isErr || !strings.Contains(text, "not sent") || !strings.Contains(text, "to owner:0mcp:vm701") || !strings.Contains(text, "without about") {
		t.Fatalf("about: %v %q", isErr, text)
	}
	if got := st.InboxFor("imac/claude.b5c9", false, other); len(got) != 0 {
		t.Fatalf("it was sent: %+v", got)
	}
	args["about"] = "0mcp:vm701"
	if text, isErr = s.call("aivoicebus_send", args); isErr || !strings.Contains(text, "sent ") || !strings.Contains(text, "owner:0mcp:vm701 -> imac") {
		t.Errorf("about the subject alone: %v %q", isErr, text)
	}
	args["body"] = "who tunes it, anyone?"
	delete(args, "about")
	if text, isErr = s.call("aivoicebus_send", args); isErr || !strings.Contains(text, "sent ") {
		t.Errorf("without about: %v %q", isErr, text)
	}
}
