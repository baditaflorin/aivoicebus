package cli

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/baditaflorin/aivoicebus/internal/msg"
	"github.com/baditaflorin/aivoicebus/internal/view"
)

func TestInboxHistoryPagesKeepOrderWithoutAcknowledging(t *testing.T) {
	s := meshStore(t)
	var ids []string
	for i := 0; i < 5; i++ {
		m, err := s.Send(msg.Message{From: "imac/claude.1", To: "air/codex", Body: fmt.Sprintf("history fixture %d", i)})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, m.ID)
	}
	if err := s.Ack(ids[0], "air/codex"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Retract(ids[1], "imac/claude.1", false); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AIVOICEBUS_ME", "air/codex")
	read := func(args ...string) ([]msg.Message, string) {
		t.Helper()
		code, out, errOut := run(t, "", append([]string{"inbox", "--all", "--json"}, args...)...)
		var ms []msg.Message
		if err := json.Unmarshal([]byte(out), &ms); err != nil || code != 0 {
			t.Fatalf("history read: code=%d json=%v err=%q", code, err, errOut)
		}
		return ms, errOut
	}
	full, _ := read()
	if len(full) < 5 {
		t.Fatalf("expected fixture history, got %d", len(full))
	}
	ordered := slices.Clone(full)
	slices.SortFunc(ordered, func(a, b msg.Message) int { return strings.Compare(a.ID, b.ID) })
	before := s.VV()
	var joined []msg.Message
	for offset := 0; offset < len(full); {
		args := []string{"--limit", "2"}
		if offset > 0 {
			args = append(args, "--after", joined[len(joined)-1].ID)
		}
		page, note := read(args...)
		if len(page) == 0 || len(page) > 2 || !strings.Contains(note, "Earlier messages may have changed") {
			t.Fatalf("page size=%d note=%q", len(page), note)
		}
		joined = append(joined, page...)
		offset += len(page)
		if more := offset < len(full); more != strings.Contains(note, "--after "+joined[len(joined)-1].ID) {
			t.Fatalf("continuation for offset %d: %q", offset, note)
		}
	}
	if !reflect.DeepEqual(joined, ordered) {
		t.Fatal("concatenated pages differ from exact id-ordered historical JSON")
	}
	if unchanged, _ := read(); !reflect.DeepEqual(unchanged, full) {
		t.Fatal("unpaged history changed arrival order")
	}
	if page, note := read("--after", ordered[len(ordered)-1].ID); len(page) != 0 || strings.Contains(note, "continue with") {
		t.Fatalf("last cursor must return an empty page: %d %q", len(page), note)
	}
	if code, out, _ := run(t, "", "inbox", "--all", "--limit", fmt.Sprint(len(full))); code != 0 || !strings.HasPrefix(out, view.UntrustedBanner) || !strings.Contains(out, "[retracted]") {
		t.Fatalf("historical page must keep trust framing and tombstone: %d %q", code, out)
	}
	for _, bad := range [][]string{{"--limit", "2"}, {"--all", "--limit", "0"}, {"--all", "--limit", "-1"}, {"--all", "--after", ""}, {"--all", "--after", ids[0][:4]}, {"--all", "--limit", "2", "--ack"}, {"--all", "--limit", "2", "--watch", "1s"}} {
		if code, _, errOut := run(t, "", append([]string{"inbox"}, bad...)...); code != exitUsage {
			t.Fatalf("invalid history flags %v: %d %q", bad, code, errOut)
		}
	}
	if code, _, errOut := run(t, "", "inbox", "--all", "--after", "0000000000"); code != exitNotFound || !strings.Contains(errOut, "not in this inbox history") {
		t.Fatalf("unknown cursor: %d %q", code, errOut)
	}
	if !reflect.DeepEqual(before, s.VV()) {
		t.Fatal("read-only pagination wrote log records")
	}
}

func TestInboxHistoryCLICursorAcrossReplicas(t *testing.T) {
	meshStore(t)
	t.Setenv("AIVOICEBUS_ME", "air/codex")
	base := time.Unix(1_700_000_000, 0).UTC()
	message := func(id string, at time.Time) msg.Message {
		return msg.Message{ID: id, From: "imac/claude.1", To: "air/codex", Body: "fixture " + id, At: at}
	}
	a := message("0123456789", base)
	b := message("123456789a", base.Add(time.Second))
	c := message("23456789ab", base.Add(2*time.Second))
	d := message("3456789abc", base.Add(3*time.Second))
	otherC := c
	otherC.At = base.Add(-time.Hour)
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
	arrivalA := []msg.Message{c, a, d, b}
	arrivalB := []msg.Message{d, otherC, b, a}
	urlA, urlB := serve(arrivalA), serve(arrivalB)
	read := func(url string, args ...string) []msg.Message {
		t.Helper()
		t.Setenv("AIVOICEBUS_URL", url)
		code, out, errOut := run(t, "", append([]string{"inbox", "--all", "--json"}, args...)...)
		var rows []msg.Message
		if err := json.Unmarshal([]byte(out), &rows); code != 0 || err != nil {
			t.Fatalf("read: code=%d json=%v err=%q", code, err, errOut)
		}
		return rows
	}
	first := read(urlA, "--limit", "2")
	if len(first) != 2 || first[0].ID != a.ID || first[1].ID != b.ID {
		t.Fatalf("first page did not use id order: %+v", first)
	}
	next := read(urlB, "--after", b.ID, "--limit", "2")
	if len(next) != 2 || next[0].ID != c.ID || next[1].ID != d.ID || !next[0].At.Equal(otherC.At) {
		t.Fatalf("cross-node continuation lost records: %+v", next)
	}
	unpaged := read(urlA)
	for i, m := range arrivalA {
		if unpaged[i].ID != m.ID {
			t.Fatal("legacy unpaged history changed arrival order")
		}
	}
}
