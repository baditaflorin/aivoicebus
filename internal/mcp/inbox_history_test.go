package mcp

import (
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/baditaflorin/aivoicebus/internal/msg"
	"github.com/baditaflorin/aivoicebus/internal/view"
)

func TestInboxHistoryPaginationReachesPreviouslyHiddenMessagesWithoutAck(t *testing.T) {
	s, st := start(t)
	var ids []string
	for i := 0; i < maxListed+2; i++ {
		m, err := st.Send(msg.Message{From: "x/claude.1", To: "me/mcp.test", Body: fmt.Sprintf("history fixture %02d", i)})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, m.ID)
	}
	if err := st.Ack(ids[0], "me/mcp.test"); err != nil {
		t.Fatal(err)
	}
	before := st.VV()
	first, bad := s.call("aivoicebus_inbox", map[string]any{"all": true})
	if bad || !strings.Contains(first, view.UntrustedBanner) || !strings.Contains(first, ids[0]) || strings.Contains(first, ids[maxListed]) || !strings.Contains(first, "continue with after="+ids[maxListed-1]) {
		t.Fatalf("first history page: %v %q", bad, first)
	}
	second, bad := s.call("aivoicebus_inbox", map[string]any{"all": true, "after": ids[maxListed-1]})
	if bad || !strings.Contains(second, view.UntrustedBanner) || strings.Contains(second, ids[0]) || !strings.Contains(second, ids[maxListed]) || !strings.Contains(second, ids[maxListed+1]) || strings.Contains(second, "continue with after=") || !strings.Contains(second, "Earlier messages may have changed") {
		t.Fatalf("second history page: %v %q", bad, second)
	}
	if text, bad := s.call("aivoicebus_inbox", map[string]any{"all": true, "after": ids[len(ids)-1]}); bad || !strings.Contains(text, "no messages after this id") {
		t.Fatalf("end of history: %v %q", bad, text)
	}
	for _, args := range []map[string]any{{"after": ids[0]}, {"all": true, "after": ids[0], "ack": true}, {"all": true, "after": "0000000000"}, {"all": true, "after": ""}, {"all": true, "after": " "}, {"all": true, "after": nil}, {"all": true, "after": ids[0][:5]}} {
		if _, bad := s.call("aivoicebus_inbox", args); !bad {
			t.Fatalf("invalid history cursor accepted: %v", args)
		}
	}
	if !reflect.DeepEqual(before, st.VV()) {
		t.Fatal("read-only history pages wrote acknowledgements")
	}
}
