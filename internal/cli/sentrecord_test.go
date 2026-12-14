package cli

import (
	"strings"
	"testing"

	"github.com/baditaflorin/aivoicebus/internal/client"
)

// The client feels a claim or an answer to what this machine sent, and it cannot read the outbox's record itself
// (the outbox imports the client): the program hands it in. A message sent through the program is in that record.
func TestTheClientIsHandedWhatThisMachineSent(t *testing.T) {
	mesh(t)
	t.Setenv("AIVOICEBUS_ME", "imac/claude.a1")
	if client.SentRecord == nil {
		t.Fatal("the program gives the client no way to read what this machine sent: a claim of its task would never be felt")
	}
	if got := client.SentRecord("imac"); len(got) != 0 {
		t.Fatalf("nothing sent yet: %v", got)
	}
	code, out, e := run(t, "", "send", "--to", "air/codex", "hello", "there")
	fields := strings.Fields(out)
	if code != 0 || len(fields) < 2 || fields[0] != "sent" {
		t.Fatalf("send: %d %q %q", code, out, e)
	}
	got := client.SentRecord("imac")
	if got[fields[1]] != "imac/claude.a1" || len(got) != 1 {
		t.Fatalf("the record says who sent each id: %v (sent %s)", got, fields[1])
	}
	if other := client.SentRecord("air"); len(other) != 0 {
		t.Fatalf("it is this machine's record, not another's: %v", other)
	}
}
