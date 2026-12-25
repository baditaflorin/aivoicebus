package mcp

import (
	"strings"
	"testing"

	"github.com/baditaflorin/aivoicebus/internal/msg"
)

// aivoicebus_send with about answers a group question from the owner record instead of sending it.
func TestSendAboutThroughMCP(t *testing.T) {
	s, st := start(t)
	pve := msg.Labels{"role": "pve", "tool": "claude"}
	other := msg.Labels{"tool": "claude"}
	st.InboxFor("imac/claude.pve1", false, pve)
	st.InboxFor("imac/claude.b5c9", false, other)
	recordOwner(t, "imac/claude.fce3", "0mcp:vm701", "machine=imac needs=role:pve")

	args := map[string]any{"to": "*/claude", "kind": "question", "body": "who tunes vm701?", "about": "0mcp:vm701"}
	text, isErr := s.call("aivoicebus_send", args)
	if !isErr || !strings.Contains(text, "not sent") || !strings.Contains(text, "to owner:0mcp:vm701") || !strings.Contains(text, "without about") {
		t.Fatalf("about: %v %q", isErr, text)
	}
	if got := st.InboxFor("imac/claude.b5c9", false, other); len(got) != 0 {
		t.Fatalf("it was sent: %+v", got)
	}
	delete(args, "about")
	if text, isErr = s.call("aivoicebus_send", args); isErr || !strings.Contains(text, "sent ") {
		t.Errorf("without about: %v %q", isErr, text)
	}
}
