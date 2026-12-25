package store

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/baditaflorin/aivoicebus/internal/msg"
)

const week = 7 * 24 * time.Hour

func openCompacting(t *testing.T, dir string, now time.Time) *Store {
	t.Helper()
	s, err := Open(dir, "n1", WithCompaction(week), WithClock(func() time.Time { return now }))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func sendAs(t *testing.T, s *Store, m msg.Message) msg.Message {
	t.Helper()
	if m.ID == "" {
		m.ID = msg.NewID()
	}
	out, err := s.Send(m)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func lease(t *testing.T, s *Store, key string, ttl time.Duration) msg.Message {
	t.Helper()
	return sendAs(t, s, msg.Message{From: "air/claude.a", To: "air/claude.a", Kind: msg.KindLease, TTL: int64(ttl / time.Second), Body: msg.LeaseBody(key, "note")})
}

func fileText(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return string(b)
}

func TestLeasesHaveAJournalOfTheirOwn(t *testing.T) {
	dir, now := t.TempDir(), time.Now().UTC()
	s := openCompacting(t, dir, now)
	l := lease(t, s, "file:a", time.Hour)
	words := sendAs(t, s, msg.Message{From: "air/claude.a", To: "mini/claude.b", Body: "words"})
	if _, err := s.Retract(l.ID, "air/claude.a", false); err != nil {
		t.Fatal(err)
	}
	journal, log := fileText(t, filepath.Join(dir, "leases.jsonl")), fileText(t, filepath.Join(dir, "log.jsonl"))
	if strings.Count(journal, "\n") != 2 || !strings.Contains(journal, l.ID) || strings.Contains(log, l.ID) || !strings.Contains(log, words.ID) {
		t.Fatalf("journal %q\nlog %q", journal, log)
	}
	vv := s.VV()
	if vv["n1"] != 1 || vv["n1"+msg.LeaseOrigin] != 2 {
		t.Fatal(vv)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	again := openCompacting(t, dir, now)
	if got := again.VV(); got["n1"] != 1 || got["n1"+msg.LeaseOrigin] != 2 {
		t.Fatal(got)
	}
	// Without compaction, and as a release that predates the journal writes it, the same holds.
	plain, err := Open(dir, "n1")
	if err != nil {
		t.Fatal(err)
	}
	if got := plain.VV(); got["n1"+msg.LeaseOrigin] != 2 {
		t.Fatal("compaction off:", got)
	}
}

// Records a node compacts: peers copies, dead leases, receipts and the page's messages; never words.
func TestCompactionDropsWhatIsDeadAndKeepsTheWords(t *testing.T) {
	dir, now := t.TempDir(), time.Now().UTC().Truncate(time.Second)
	s := openCompacting(t, dir, now)
	words := sendAs(t, s, msg.Message{From: "air/claude.a", To: "mini/claude.b", Body: "keep these words"})
	gone := sendAs(t, s, msg.Message{From: "air/claude.a", To: "mini/claude.b", Body: "a short-lived note", TTL: 3600})
	withdrawn := sendAs(t, s, msg.Message{From: "air/claude.a", To: "mini/claude.b", Body: "withdrawn", TTL: 3600})
	if _, err := s.Retract(withdrawn.ID, "air/claude.a", false); err != nil {
		t.Fatal(err)
	}
	page := sendAs(t, s, msg.Message{From: "air/question.1", To: "hub/answers", Body: msg.PageWirePrefix + "held e30]"})
	short := lease(t, s, "file:short", time.Hour)
	long := lease(t, s, "file:long", 20*24*time.Hour)
	// The second copy a client writes to another node, and a receipt by the same reader on two nodes.
	second := *s.Since(nil, 100)[0].Msg
	copyOf := msg.Record{Origin: "n2", Seq: 1, Msg: &second}
	if _, err := s.Merge([]msg.Record{copyOf}); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{words.ID, gone.ID, withdrawn.ID, page.ID, short.ID} {
		if err := s.Ack(id, "mini/claude.b"); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.Merge([]msg.Record{{Origin: "n2", Seq: 2, Ack: &msg.Ack{ID: words.ID, By: "mini/claude.b", At: now}}}); err != nil {
		t.Fatal(err)
	}
	before := s.VV()
	size := len(fileText(t, filepath.Join(dir, "log.jsonl")))
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	later := openCompacting(t, dir, now.Add(8*24*time.Hour))
	if got := later.VV(); !mapsEqual(got, before) {
		t.Fatal("the numbering changed:", got, before)
	}
	log := fileText(t, filepath.Join(dir, "log.jsonl"))
	if !strings.Contains(log, "keep these words") || strings.Contains(log, msg.PageWirePrefix) || len(log) >= size {
		t.Fatalf("%d -> %d: %s", size, len(log), log)
	}
	if !strings.Contains(log, `"ack":{"id":"-","by":"-"}}`) {
		t.Fatal("a placeholder is not the short one:", log)
	}
	if strings.Count(log, "keep these words") != 1 {
		t.Fatal("the second copy stayed:", log)
	}
	if !strings.Contains(log, "retract:"+withdrawn.ID) || !strings.Contains(log, "a short-lived note") {
		t.Fatal("an ordinary message or a withdrawal went:", log)
	}
	journal := fileText(t, filepath.Join(dir, "leases.jsonl"))
	if strings.Contains(journal, short.ID) || !strings.Contains(journal, long.ID) || !strings.Contains(journal, `"gap":`) {
		t.Fatal("dead leases go, live ones stay:", journal)
	}
	if fileText(t, filepath.Join(dir, "log.jsonl.before-compaction")) == "" {
		t.Fatal("no copy of the log as it was")
	}
	// What reads say now, and after a second start.
	for range 2 {
		if ms := later.Inbox("mini/claude.b", false); len(ms) != 0 {
			t.Fatal("something read came back:", ms)
		}
		if th := later.Thread(words.ID); len(th) != 1 || th[0].Body != "keep these words" {
			t.Fatal(th)
		}
		if ls := later.Leases(); len(ls) != 1 || ls[0].ID != long.ID {
			t.Fatal(ls)
		}
		if r, ok := later.Receipts(words.ID); !ok || len(r.Reads) != 1 {
			t.Fatal("the receipt of a message that can still be read:", r, ok)
		}
		if err := later.Close(); err != nil {
			t.Fatal(err)
		}
		later = openCompacting(t, dir, now.Add(8*24*time.Hour))
	}
}

// What a peer of the previous release takes from a compacted node: placeholders are ordinary records.
func TestAPeerTakesCompactedRecords(t *testing.T) {
	dir, now := t.TempDir(), time.Now().UTC().Truncate(time.Second)
	a := openCompacting(t, dir, now)
	lease(t, a, "file:a", time.Hour)
	words := sendAs(t, a, msg.Message{From: "air/claude.a", To: "mini/claude.b", Body: "words"})
	sendAs(t, a, msg.Message{From: "air/question.1", To: "hub/answers", Body: msg.PageWirePrefix + "held e30]"})
	if err := a.Close(); err != nil {
		t.Fatal(err)
	}
	a = openCompacting(t, dir, now.Add(8*24*time.Hour))
	b, err := Open(t.TempDir(), "n2", WithClock(func() time.Time { return now.Add(8 * 24 * time.Hour) }))
	if err != nil {
		t.Fatal(err)
	}
	for {
		n, err := b.Merge(a.Since(b.VV(), 2))
		if err != nil {
			t.Fatal(err)
		}
		if n == 0 {
			break
		}
	}
	if got := b.VV(); !mapsEqual(got, a.VV()) {
		t.Fatal(got, a.VV())
	}
	if ms := b.Inbox("mini/claude.b", false); len(ms) != 1 || ms[0].ID != words.ID {
		t.Fatal(ms)
	}
	if len(b.Leases()) != 0 {
		t.Fatal(b.Leases())
	}
}

// Two nodes that each hold both copies of a message drop the same one, so what a third takes from both still has it.
func TestTwoNodesKeepTheSameCopy(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	m := msg.Message{ID: msg.NewID(), From: "air/claude.a", To: "mini/claude.b", Body: "once", At: now}
	m.Thread = m.ID
	one := msg.Record{Origin: "n1", Seq: 1, Msg: &m}
	two := msg.Record{Origin: "n2", Seq: 1, Msg: &m}
	var nodes []*Store
	for _, order := range [][]msg.Record{{one, two}, {two, one}} {
		dir := t.TempDir()
		s := openCompacting(t, dir, now)
		if _, err := s.Merge(order); err != nil {
			t.Fatal(err)
		}
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
		nodes = append(nodes, openCompacting(t, dir, now.Add(8*24*time.Hour)))
	}
	for _, s := range nodes {
		recs := s.Since(nil, 10)
		if len(recs) != 2 || recs[0].Msg == nil || recs[0].Origin != "n1" || !recs[1].IsCompacted() {
			t.Fatalf("%+v", recs)
		}
	}
}

func TestLeaseRetentionPutsTheJournalBack(t *testing.T) {
	dir, now := t.TempDir(), time.Now().UTC()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	s := openCompacting(t, dir, now)
	lease(t, s, "file:a", time.Hour)
	sendAs(t, s, msg.Message{From: "air/claude.a", To: "mini/claude.b", Body: "words"})
	vv := s.VV()
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	r, err := Open(dir, "n1", WithCompaction(week), WithLeaseRetention(LeaseRetentionOptions{Mode: LeaseRetentionObserve}))
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if got := r.VV(); !mapsEqual(got, vv) {
		t.Fatal(got, vv)
	}
	if _, err := os.Stat(filepath.Join(dir, "leases.jsonl")); !os.IsNotExist(err) {
		t.Fatal("the journal is still there:", err)
	}
	lease(t, r, "file:b", time.Hour)
	if got := r.VV(); got["n1"] != vv["n1"]+1 {
		t.Fatal("retention writes leases where it indexes them:", got)
	}
}

func TestADamagedJournalIsLeftAlone(t *testing.T) {
	dir, now := t.TempDir(), time.Now().UTC()
	s := openCompacting(t, dir, now)
	lease(t, s, "file:a", time.Hour)
	lease(t, s, "file:b", time.Hour)
	lease(t, s, "file:c", time.Hour)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "leases.jsonl")
	lines := strings.SplitAfter(fileText(t, path), "\n")
	damaged := []byte(lines[0] + "nonsense\n" + lines[2])
	if err := os.WriteFile(path, damaged, 0o600); err != nil {
		t.Fatal(err)
	}
	openCompacting(t, dir, now.Add(30*24*time.Hour))
	if got := fileText(t, path); !bytes.Equal([]byte(got), damaged) {
		t.Fatal("a journal with a hole was rewritten:", got)
	}
}

// A release without the journal pulls a lease origin into its log; this one then writes on after it. Nothing may be
// skipped at the next start, or its number would be used twice.
func TestAnOriginSpreadOverBothFilesIsReplayedInOrder(t *testing.T) {
	dir, now := t.TempDir(), time.Now().UTC()
	s := openCompacting(t, dir, now)
	lease(t, s, "file:a", time.Hour)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	// What the earlier release appends to the log: the next two records of the same origin.
	var pulled []byte
	for seq := uint64(2); seq <= 3; seq++ {
		exp := now.Add(time.Hour)
		m := msg.Message{ID: msg.NewID(), From: "air/claude.a", To: "air/claude.a", Kind: msg.KindLease, TTL: 3600, Body: msg.LeaseBody("file:pulled", ""), At: now, Exp: &exp}
		m.Thread = m.ID
		b, err := json.Marshal(msg.Record{Origin: "n1" + msg.LeaseOrigin, Seq: seq, Msg: &m})
		if err != nil {
			t.Fatal(err)
		}
		pulled = append(append(pulled, b...), '\n')
	}
	if err := os.WriteFile(filepath.Join(dir, "log.jsonl"), pulled, 0o600); err != nil {
		t.Fatal(err)
	}
	s = openCompacting(t, dir, now)
	lease(t, s, "file:after", time.Hour)
	for range 2 {
		if got := s.VV()["n1"+msg.LeaseOrigin]; got != 4 {
			t.Fatal("records were skipped:", got)
		}
		if len(s.Leases()) != 4 {
			t.Fatal(s.Leases())
		}
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
		s = openCompacting(t, dir, now)
	}
}

// The same spread, put back for lease retention: it reads the log alone, front to back.
func TestTheFoldWritesEachOriginInOrderAndOnce(t *testing.T) {
	dir := t.TempDir()
	line := func(origin string, seq uint64) string {
		return `{"origin":"` + origin + `","seq":` + strconv.FormatUint(seq, 10) + `,"ack":{"id":"-","by":"-"}}` + "\n"
	}
	const l = "n1" + msg.LeaseOrigin
	journal := line(l, 1) + line(l, 2) + line(l, 5) + line("n2"+msg.LeaseOrigin, 1)
	log := line("n1", 1) + line(l, 2) + line(l, 3) + line(l, 4) + line("n1", 2)
	for name, text := range map[string]string{"leases.jsonl": journal, "log.jsonl": log} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := foldJournal(dir); err != nil {
		t.Fatal(err)
	}
	want := line("n1", 1) + line(l, 1) + line(l, 2) + line(l, 3) + line(l, 4) + line("n1", 2) + line(l, 5) + line("n2"+msg.LeaseOrigin, 1)
	if got := fileText(t, filepath.Join(dir, "log.jsonl")); got != want {
		t.Fatalf("got\n%s\nwant\n%s", got, want)
	}
}

// The copy of the log as it was is made once, and emptied a month later: a later compaction makes no new one.
func TestTheCopyOfTheLogIsMadeOnce(t *testing.T) {
	dir, now := t.TempDir(), time.Now().UTC()
	s := openCompacting(t, dir, now)
	page := msg.Message{From: "air/question.1", To: "hub/answers", Body: msg.PageWirePrefix + "held e30]"}
	sendAs(t, s, page)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	before := filepath.Join(dir, "log.jsonl.before-compaction")
	at := now.Add(8 * 24 * time.Hour)
	s = openCompacting(t, dir, at)
	if fileText(t, before) == "" {
		t.Fatal("no copy")
	}
	sendAs(t, s, page)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s = openCompacting(t, dir, at.Add(40*24*time.Hour))
	if _, err := os.Stat(before); err != nil || fileText(t, before) != "" {
		t.Fatal("after a month the copy is empty and there:", err, fileText(t, before))
	}
}

func mapsEqual(a, b map[string]uint64) bool {
	ka, kb := make([]string, 0, len(a)), make([]string, 0, len(b))
	for k := range a {
		ka = append(ka, k)
	}
	for k := range b {
		kb = append(kb, k)
	}
	slices.Sort(ka)
	slices.Sort(kb)
	if !slices.Equal(ka, kb) {
		return false
	}
	for _, k := range ka {
		if a[k] != b[k] {
			return false
		}
	}
	return true
}
