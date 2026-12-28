package mcp

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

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
	sort.Strings(ids)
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

func TestInboxHistoryAckKeepsLegacyArrivalSelection(t *testing.T) {
	s, st := start(t)
	var ids []string
	for i := 0; i < maxListed+2; i++ {
		// Deliberately reverse id order relative to arrival order.
		id := fmt.Sprintf("%010x", maxListed+2-i)
		m, err := st.Send(msg.Message{ID: id, From: "x/claude.1", To: "me/mcp.test", Body: fmt.Sprintf("history fixture %02d", i)})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, m.ID)
	}
	text, bad := s.call("aivoicebus_inbox", map[string]any{"all": true, "ack": true})
	if bad || !strings.Contains(text, ids[0]) || strings.Contains(text, ids[maxListed]) || strings.Contains(text, "continue with after=") {
		t.Fatalf("legacy acknowledging selection or continuation changed: %v %q", bad, text)
	}
	unread := st.Inbox("me/mcp.test", false)
	if len(unread) != 2 || unread[0].ID != ids[maxListed] || unread[1].ID != ids[maxListed+1] {
		t.Fatalf("acknowledging the first arrival-order page left %d unread", len(unread))
	}
}

func TestInboxHistoryMCPCursorAcrossReplicas(t *testing.T) {
	s, _ := start(t)
	var canonical []msg.Message
	base := time.Unix(1_700_000_000, 0).UTC()
	for i := 1; i <= maxListed+2; i++ {
		id := fmt.Sprintf("%010x", i)
		canonical = append(canonical, msg.Message{ID: id, From: "x/claude.1", To: "me/mcp.test", Body: "fixture " + id, At: base.Add(time.Duration(i) * time.Second)})
	}
	arrivalA := append([]msg.Message{canonical[maxListed]}, canonical[:maxListed]...)
	arrivalA = append(arrivalA, canonical[maxListed+1])
	var arrivalB []msg.Message
	for i := len(canonical) - 1; i >= 0; i-- {
		m := canonical[i]
		m.At = base.Add(time.Duration(len(canonical)-i) * time.Second)
		arrivalB = append(arrivalB, m)
	}
	serve := func(rows []msg.Message) string {
		t.Helper()
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodGet || r.URL.Path != "/v1/inbox" {
				t.Errorf("unexpected historical read request: %s %s", r.Method, r.URL.Path)
				http.Error(w, "unexpected", http.StatusBadRequest)
				return
			}
			_ = json.NewEncoder(w).Encode(rows)
		}))
		t.Cleanup(srv.Close)
		return srv.URL
	}
	t.Setenv("AIVOICEBUS_URL", serve(arrivalA))
	first, bad := s.call("aivoicebus_inbox", map[string]any{"all": true})
	cursor := canonical[maxListed-1].ID
	if bad || !strings.Contains(first, "continue with after="+cursor) || strings.Contains(first, canonical[maxListed].ID) {
		t.Fatalf("wrong history page or cursor: %v %q", bad, first)
	}
	t.Setenv("AIVOICEBUS_URL", serve(arrivalB))
	next, bad := s.call("aivoicebus_inbox", map[string]any{"all": true, "after": cursor})
	if bad || !strings.Contains(next, canonical[maxListed].ID) || !strings.Contains(next, canonical[maxListed+1].ID) || strings.Contains(next, "continue with after=") {
		t.Fatalf("mixed-node continuation failed: %v %q", bad, next)
	}
	for _, m := range canonical[:maxListed] {
		if strings.Contains(next, m.ID) {
			t.Fatalf("mixed-node continuation repeated a record from the first page: %q", next)
		}
	}
}
