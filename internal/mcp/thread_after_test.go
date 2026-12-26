package mcp

import (
	"fmt"
	"strings"
	"testing"

	"github.com/baditaflorin/aivoicebus/internal/msg"
	"github.com/baditaflorin/aivoicebus/internal/view"
)

func TestThreadAfterPaginatesWithoutSkipping(t *testing.T) {
	s, st := start(t)
	root, err := st.Send(msg.Message{From: "x/claude.1", To: "me/mcp.test", Body: "Fixture subject\nolder details"})
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for i := 1; i <= maxListed+2; i++ {
		m, err := st.Send(msg.Message{From: "x/claude.1", To: "me/mcp.test", Body: fmt.Sprintf("reply fixture %02d", i), Re: root.ID})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, m.ID)
	}
	page, bad := s.call("aivoicebus_thread", map[string]any{"id": root.ID, "after": root.ID})
	if bad || !strings.HasPrefix(page, view.UntrustedBanner) || !strings.Contains(page, "Fixture subject") || strings.Contains(page, "older details") || !strings.Contains(page, "reply fixture 01") || strings.Contains(page, fmt.Sprintf("reply fixture %02d", maxListed+1)) || !strings.Contains(page, "continue with after="+ids[maxListed-1]) {
		t.Fatalf("first page: %v %q", bad, page)
	}
	page, bad = s.call("aivoicebus_thread", map[string]any{"id": root.ID, "after": ids[maxListed-1]})
	if bad || !strings.Contains(page, fmt.Sprintf("reply fixture %02d", maxListed+1)) || !strings.Contains(page, fmt.Sprintf("reply fixture %02d", maxListed+2)) || strings.Contains(page, "reply fixture 01") || strings.Contains(page, "continue with after=") {
		t.Fatalf("second page: %v %q", bad, page)
	}
	if text, bad := s.call("aivoicebus_thread", map[string]any{"id": root.ID, "after": "0000000000"}); !bad || !strings.Contains(text, "not in this thread") {
		t.Fatalf("unknown cursor: %v %q", bad, text)
	}
	if text, bad := s.call("aivoicebus_thread", map[string]any{"id": "0000000000", "after": root.ID}); !bad || !strings.Contains(text, "no thread") {
		t.Fatalf("unknown thread with cursor: %v %q", bad, text)
	}
	for _, value := range []any{"", " ", nil} {
		if text, bad := s.call("aivoicebus_thread", map[string]any{"id": root.ID, "after": value}); !bad || !strings.Contains(text, "after needs a full message id") {
			t.Fatalf("invalid cursor: %v %q", bad, text)
		}
	}
}
