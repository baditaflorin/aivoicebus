package server

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/baditaflorin/aivoicebus/internal/msg"
	"github.com/baditaflorin/aivoicebus/internal/store"
)

func TestTheNodeSaysWhichKindOfTokenLastActedAsAMachine(t *testing.T) {
	s, _ := store.Open(t.TempDir(), "n1")
	srv := httptest.NewServer(NewHandler(s, "", WithNode("n1"), WithTokenSet(mustTokens(t, tokA+"\nlaptop-a:"+tokM+"\n")), WithObserverToken(tokO)))
	defer srv.Close()
	seen := func(host string) (int, msg.TokenSeen, string) {
		t.Helper()
		code, body := call(t, srv, tokO, "GET", "/v1/token/seen?host="+host, "") // the observer may ask: it is metadata
		var e msg.TokenSeen
		_ = json.Unmarshal([]byte(body), &e)
		return code, e, body
	}
	if code, e, _ := seen("laptop-a"); code != 200 || e.Node != "n1" || e.Host != "laptop-a" || e.Kind != "" || !e.At.IsZero() {
		t.Fatalf("nothing seen yet: %d %+v", code, e)
	}

	// the shared token sends as laptop-a: the node says so, with the message
	send := func(tok, from, body string) string {
		t.Helper()
		code, out := call(t, srv, tok, "POST", "/v1/send", fmt.Sprintf(`{"from":%q,"to":"imac/claude.1","body":%q}`, from, body))
		var m msg.Message
		if code != 200 || json.Unmarshal([]byte(out), &m) != nil {
			t.Fatalf("send: %d %q", code, out)
		}
		return m.ID
	}
	id1 := send(tokA, "laptop-a/claude.1", "with the shared token")
	if _, e, _ := seen("laptop-a"); e.Kind != "shared" || e.SendID != id1 || e.SendKind != "shared" || !strings.HasPrefix(e.SendName, "shared-") {
		t.Errorf("after a shared send: %+v", e)
	}

	// then its machine token: a plain request is the last one seen, the shared send stays the last send
	before := time.Now().Add(-time.Second)
	if code, _ := call(t, srv, tokM, "GET", "/v1/token", ""); code != 200 {
		t.Fatal(code)
	}
	if _, e, _ := seen("laptop-a"); e.Kind != "machine" || e.Name != "laptop-a" || e.At.Before(before) || e.SendID != id1 || e.SendKind != "shared" {
		t.Errorf("after a machine-token request: %+v", e)
	}
	id2 := send(tokM, "laptop-a/codex.2", "with its own token")
	_, e, body := seen("LAPTOP-A") // a machine name is not case-sensitive
	if e.SendID != id2 || e.SendKind != "machine" || e.SendName != "laptop-a" || e.SendAt.Before(before) {
		t.Errorf("after a machine-token send: %+v", e)
	}
	for _, tok := range []string{tokA, tokM, tokO} {
		if strings.Contains(body, tok) {
			t.Error("the answer never holds a token")
		}
	}

	// an inbox read as the machine counts; a read of the board does not name anyone
	if code, _ := call(t, srv, tokA, "GET", "/v1/inbox?me=laptop-a/claude.1", ""); code != 200 {
		t.Fatal(code)
	}
	if _, e, _ := seen("laptop-a"); e.Kind != "shared" || e.SendKind != "machine" {
		t.Errorf("after a shared inbox read: %+v", e)
	}

	// the observer acts as nobody, and a bad host is refused
	if code, _ := call(t, srv, tokO, "GET", "/v1/inbox?me=imac/claude.1", ""); code == 200 {
		t.Error("the observer reads no inbox")
	}
	if _, e, _ := seen("imac"); e.Kind != "" {
		t.Errorf("the observer is recorded as nobody: %+v", e)
	}
	for _, bad := range []string{"", "a/b", "x%20y", strings.Repeat("h", 64)} {
		if code, _, _ := seen(bad); code != 400 {
			t.Errorf("host %q: %d", bad, code)
		}
	}
	if code, _ := call(t, srv, "wrong-token-wrong-token-wrong", "GET", "/v1/token/seen?host=laptop-a", ""); code != 401 {
		t.Errorf("unauthenticated: %d", code)
	}
}

func TestTheSeenRecordIsBounded(t *testing.T) {
	b := newSeenBoard("")
	clock := time.Date(2026, 10, 18, 9, 0, 0, 0, time.UTC)
	b.now = func() time.Time { clock = clock.Add(time.Second); return clock }
	who := Principal{Name: "shared"}
	for i := range maxSeenHosts + 10 {
		b.note(fmt.Sprintf("h%d", i), who, "", "")
	}
	if len(b.hosts) != maxSeenHosts {
		t.Fatalf("%d hosts kept", len(b.hosts))
	}
	if e := b.get("h0"); e.Kind != "" {
		t.Errorf("the oldest goes first: %+v", e)
	}
	if e := b.get(fmt.Sprintf("h%d", maxSeenHosts+9)); e.Kind != "shared" {
		t.Errorf("the newest stays: %+v", e)
	}
}

// A restart (a rollout) used to forget which token each machine used, so the token report said
// "unknown" until each machine sent again (seen live on 0.11.0 for the M4 Air). The record is
// now kept in the data dir, mode 600, and read back at start.
func TestTheSeenRecordSurvivesARestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "token-seen.json")
	b := newSeenBoard(path)
	clock := time.Date(2026, 12, 16, 9, 0, 0, 0, time.UTC)
	b.now = func() time.Time { return clock }
	b.note("laptop-b", Principal{Name: "laptop-b", Host: "laptop-b"}, "aaaaaaaaaa", "0.11.3")
	fi, err := os.Stat(path)
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("the first change is written at once, mode 600: %v %v", fi, err)
	}
	raw, _ := os.ReadFile(path)
	if strings.Contains(string(raw), "tok") && !strings.Contains(string(raw), "laptop") {
		t.Fatalf("unexpected content: %s", raw)
	}
	// the second change came within seenEvery: it waits in memory, and a node that stopped now would not have it...
	clock = clock.Add(seenEvery - time.Second)
	b.note("laptop-c", Principal{Name: "shared-00"}, "", "")
	if r := newSeenBoard(path); r.get("laptop-c").Kind != "" {
		t.Fatalf("a change within seenEvery of the last write is not written yet: %+v", r.get("laptop-c"))
	}
	// ...unless the stop flushes it, which is what Run does
	b.flush()
	r := newSeenBoard(path)
	if e := r.get("laptop-c"); e.Kind != "shared" {
		t.Fatalf("the flush writes the change that was waiting: %+v", e)
	}
	if e := r.get("laptop-b"); e.Kind != "machine" || e.SendID != "aaaaaaaaaa" || e.SendKind != "machine" || e.Release != "0.11.3" {
		t.Fatalf("after a restart: %+v", e)
	}
	// a change after seenEvery writes what came before it too, with no flush
	clock = clock.Add(seenEvery)
	b.note("laptop-d", Principal{Name: "laptop-d", Host: "laptop-d"}, "", "")
	if e := newSeenBoard(path).get("laptop-d"); e.Kind != "machine" {
		t.Fatalf("a change seenEvery after the last write is written by itself: %+v", e)
	}
	if e := newSeenBoard(filepath.Join(t.TempDir(), "missing.json")).get("laptop-b"); e.Kind != "" {
		t.Fatalf("a missing file is an empty record: %+v", e)
	}
	os.WriteFile(path, []byte("{not json"), 0o600)
	if e := newSeenBoard(path).get("laptop-b"); e.Kind != "" {
		t.Fatalf("a broken file is an empty record, not a failed start: %+v", e)
	}
}

// The record is written by the request that changes it, or by flush: never by a timer of its own.
// A timer wrote into the data dir seenEvery after a change, whenever that was: with the node
// already stopped, a test removing its temporary directory found the file being created in it
// ("TempDir RemoveAll cleanup: unlinkat .../001: directory not empty", the build of 16 Dec).
func TestTheSeenRecordIsNeverWrittenBehindTheCallersBack(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "token-seen.json")
	b := newSeenBoard(path)
	b.every = 40 * time.Millisecond
	who := Principal{Name: "laptop-a", Host: "laptop-a"}
	b.note("laptop-a", who, "", "")
	b.note("laptop-b", who, "", "") // within b.every of the write: waits
	time.Sleep(6 * b.every)         // a timer would have written it by now
	if r := newSeenBoard(path); r.get("laptop-a").Kind != "machine" || r.get("laptop-b").Kind != "" {
		t.Fatalf("nothing writes without a request or a flush: a=%+v b=%+v", r.get("laptop-a"), r.get("laptop-b"))
	}
	if left, _ := filepath.Glob(filepath.Join(dir, ".token-seen-*")); len(left) != 0 {
		t.Fatalf("temporary files left behind: %v", left)
	}
	b.flush()
	if r := newSeenBoard(path); r.get("laptop-b").Kind != "machine" {
		t.Fatalf("flush writes it: %+v", r.get("laptop-b"))
	}
	// a flush with nothing changed writes nothing
	os.Remove(path)
	b.flush()
	if _, err := os.Stat(path); err == nil {
		t.Fatal("flush wrote a record that had not changed")
	}
}

// A write that fails is not retried by every request, and not lost: the next one after seenEvery
// tries again, and so does the flush.
func TestAFailedSeenWriteIsTriedAgainLater(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "gone", "token-seen.json") // the directory does not exist: every write fails
	b := newSeenBoard(path)
	clock := time.Date(2026, 12, 16, 9, 0, 0, 0, time.UTC)
	b.now = func() time.Time { return clock }
	b.note("laptop-a", Principal{Name: "laptop-a", Host: "laptop-a"}, "", "")
	if !b.dirty {
		t.Fatal("a record that could not be written stays dirty")
	}
	attempt := b.written
	clock = clock.Add(time.Second)
	b.note("laptop-b", Principal{Name: "laptop-b", Host: "laptop-b"}, "", "")
	if !b.written.Equal(attempt) {
		t.Fatalf("a second request within seenEvery tried again: %v -> %v", attempt, b.written)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	b.flush()
	if r := newSeenBoard(path); r.get("laptop-a").Kind != "machine" || r.get("laptop-b").Kind != "machine" || b.dirty {
		t.Fatalf("flush writes what the failed attempt left: %+v %+v dirty=%v", r.get("laptop-a"), r.get("laptop-b"), b.dirty)
	}
}
