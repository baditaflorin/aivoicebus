package cli

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"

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
	if !reflect.DeepEqual(joined, full) {
		t.Fatal("concatenated history pages differ from the unpaged JSON")
	}
	if page, note := read("--after", full[len(full)-1].ID); len(page) != 0 || strings.Contains(note, "continue with") {
		t.Fatalf("last cursor must return an empty page: %d %q", len(page), note)
	}
	if code, out, _ := run(t, "", "inbox", "--all", "--limit", "2"); code != 0 || !strings.HasPrefix(out, view.UntrustedBanner) || !strings.Contains(out, "[retracted]") {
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
