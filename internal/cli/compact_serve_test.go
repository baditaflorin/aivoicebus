package cli

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/baditaflorin/aivoicebus/internal/msg"
	"github.com/baditaflorin/aivoicebus/internal/store"
)

func TestServeRefusesACompactionAgeThatWouldMisreportUnread(t *testing.T) {
	if store.MinCompactAge < msg.UnreadAfter+msg.UnreadWindow {
		t.Fatalf("compaction at %s drops receipts an unread notice still reads", store.MinCompactAge)
	}
	for _, age := range []string{"1h", "71h59m", "-1h"} {
		data := filepath.Join(t.TempDir(), "data")
		err := serve([]string{"--data", data, "--token-file", filepath.Join(data, "missing-token"), "--compact-after", age}, Streams{Out: io.Discard, Err: io.Discard})
		if err == nil || !strings.Contains(err.Error(), "--compact-after") {
			t.Fatalf("%s: %v", age, err)
		}
		if _, err := os.Stat(data); !os.IsNotExist(err) {
			t.Fatalf("%s: the data dir was made before the refusal", age)
		}
	}
}
