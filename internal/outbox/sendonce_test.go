package outbox

import (
	"testing"

	"github.com/baditaflorin/aivoicebus/internal/client"
	"github.com/baditaflorin/aivoicebus/internal/msg"
)

// A message whose id is covered by the person's fingerprint mark must go out under that id or not at
// all: Send would draw another one, and the mark would then vouch for a message that is not this one.
func TestPlanSendOnceKeepsTheIdItWasSignedUnder(t *testing.T) {
	c, s := meshWith(t, "me/claude.0001", map[string]string{"air/codex.0002": ""})
	p, err := Prepare(c, Request{To: "air/codex.0002", Body: "restart", Authored: true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	id := p.Msg.ID
	if _, err := s.Send(msg.Message{ID: id, From: "desk/claude.c", To: "air/codex.0002", Body: "somebody else's words", TTL: 300}); err != nil {
		t.Fatal(err)
	}
	if _, err := p.SendOnce(c); !client.IDTaken(err) {
		t.Fatalf("a taken id must be refused, not redrawn: %v", err)
	}
	if p.Msg.ID != id {
		t.Errorf("the plan's id changed to %s", p.Msg.ID)
	}
	if got := s.Thread(id); len(got) != 1 || got[0].Body != "somebody else's words" {
		t.Errorf("the node's message was disturbed: %+v", got)
	}
	// and with the id free it goes as itself
	p2, _ := Prepare(c, Request{To: "air/codex.0002", Body: "restart again", Authored: true}, nil)
	out, err := p2.SendOnce(c)
	if err != nil || out.ID != p2.Msg.ID {
		t.Fatalf("%+v %v", out, err)
	}
}
