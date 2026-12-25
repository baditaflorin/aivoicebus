package store

import (
	"bufio"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/baditaflorin/aivoicebus/internal/msg"
)

// The lease journal and compaction (WithCompaction).
//
// Leases are most of what a mesh writes and are dead within hours. A node writes its own lease records under an origin of
// their own (msg.LeaseOrigin) and keeps every such origin in leases.jsonl, not log.jsonl. A release that predates this
// takes them as any other origin, so nothing in the protocol changes.
//
// Compaction replaces records older than its age that carry nothing any more by placeholders (msg.Compacted): an expired
// lease and everything said about it, a second copy of a message (a client writes to two nodes), a second receipt by the
// same reader, the receipts of a message that has expired, and what a hook and the answers page told each other. It never
// drops the words of an ordinary message, nor a withdrawal, a change or a settlement of one that is kept. Which copy stays
// does not depend on the node: the lowest origin, then number, so two nodes never drop each other's only copy.

const (
	leasesFile   = "leases.jsonl"
	compactEvery = 6 * time.Hour
	// beforeFile keeps the log as it was before the first compaction, for backupKept.
	beforeFile = "log.jsonl.before-compaction"
	backupKept = 30 * 24 * time.Hour
	// MinCompactAge is the least age a node is served with. It tells a sender that a message went unread from the
	// receipts, for msg.UnreadAfter+msg.UnreadWindow after the send, and compaction drops the receipts of an expired
	// message: under that, a node said so of messages that had been read. msg.LapseWindow, the longest any notice
	// looks back, leaves room.
	MinCompactAge = msg.LapseWindow
	// maxGap bounds what one line of the journal may stand for, so a damaged one cannot fill the memory.
	maxGap = 10_000_000
)

// WithCompaction compacts records older than age when the store opens and every few hours after, and writes this node's
// lease records to a journal of their own. 0 (the default) does neither. Neither is done while lease retention indexes
// the raw log.
func WithCompaction(age time.Duration) Option { return func(s *Store) { s.compactAge = age } }

// journalLine is a line of leases.jsonl: a record, or a run of Gap placeholders from Seq on.
type journalLine struct {
	msg.Record
	Gap uint64 `json:"gap,omitempty"`
}

func journaled(origin string) bool { return strings.HasSuffix(origin, msg.LeaseOrigin) }

// leaseRecordLocked reports whether r is about a lease: the lease, or anything said about one.
func (s *Store) leaseRecordLocked(r msg.Record) bool {
	if r.Msg != nil {
		return r.Msg.Kind == msg.KindLease
	}
	i, held := s.idx[aboutID(r.Ack.ID)]
	return held && s.msgs[i].Kind == msg.KindLease
}

// aboutID is the message an acknowledgement is about, whatever it claims of it.
func aboutID(id string) string {
	if mid, _, ok := msg.RetractedID(id); ok {
		return mid
	}
	if mid, ok := msg.AmendedID(id); ok {
		return mid
	}
	if mid, ok := msg.SettledID(id); ok {
		return mid
	}
	return id
}

// readJournal calls fn with the records of the journal, its gaps as their placeholders, and counts the lines it
// could not read.
func readJournal(dir string, fn func(msg.Record)) (bad int, err error) {
	err = readLines(filepath.Join(dir, leasesFile), func(b []byte, over bool) {
		var l journalLine
		if over { // too long to parse: only its place in the numbering is kept
			if r, ok := headRecord(b); ok {
				fn(r)
			}
			return
		}
		if json.Unmarshal(b, &l) != nil || l.Gap > maxGap {
			bad++
			return
		}
		if l.Gap == 0 {
			fn(l.Record)
			return
		}
		for i := range l.Gap {
			fn(msg.Compacted(l.Origin, l.Seq+i))
		}
	})
	return bad, err
}

// journalReplay is the journal's records as they are replayed among the log's. One origin may be spread over both
// files: the log holds what a release that predates the journal pulled from the peers, or what arrived while compaction
// was off, and the journal what came before and after. So each origin is applied in the order of its numbers, whichever
// file a record is in.
type journalReplay struct {
	recs map[string]map[uint64]msg.Record // not applied yet, by origin and number
	bad  int                              // lines that could not be read
}

func readJournalRecords(dir string) (journalReplay, error) {
	j := journalReplay{recs: map[string]map[uint64]msg.Record{}}
	var err error
	j.bad, err = readJournal(dir, func(r msg.Record) {
		if j.recs[r.Origin] == nil {
			j.recs[r.Origin] = map[uint64]msg.Record{}
		}
		j.recs[r.Origin][r.Seq] = r
	})
	return j, err
}

// apply applies the journal's records of origin that are next in its numbering.
func (j journalReplay) apply(s *Store, origin string) {
	for {
		next := s.logCount(origin) + 1
		r, ok := j.recs[origin][next]
		if !ok {
			return
		}
		delete(j.recs[origin], next)
		if r, ok = s.vetLocked(r); !ok {
			return
		}
		s.applyLocked(r)
	}
}

// finish applies what is left once the log is read, and cuts a torn last line. A journal with a hole in it is left as
// it is: compaction writes it from what is held, and would drop what comes after the hole.
func (j journalReplay) finish(s *Store) error {
	holes := 0
	for _, o := range slices.Sorted(maps.Keys(j.recs)) {
		j.apply(s, o)
		for seq := range j.recs[o] {
			if seq > s.logCount(o) {
				holes++
			}
		}
	}
	if holes > 0 || j.bad > 1 { // one unreadable line may be the torn tail of a crash
		s.logf("the lease journal is damaged (%d lines unreadable, %d records past a hole): nothing is compacted", j.bad, holes)
		s.compactAge = 0
	}
	return repairTail(filepath.Join(s.dir, leasesFile))
}

// foldJournal puts the journal back into the log, each origin in the order of its numbers: lease retention indexes the
// log alone. The log's lines are copied as they are, the journal's records come in ahead of the first line of their
// origin that follows them, and a number both files hold is written once.
func foldJournal(dir string) error {
	journal, logPath := filepath.Join(dir, leasesFile), filepath.Join(dir, "log.jsonl")
	if _, err := os.Lstat(journal); err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	if err := repairTail(logPath); err != nil {
		return err
	}
	j, err := readJournalRecords(dir)
	if err != nil {
		return err
	}
	done := map[string]uint64{} // by journal origin: the number written last, without a hole before it
	var werr error
	err = replaceFile(logPath, func(w *bufio.Writer) error {
		upTo := func(o string, end uint64) {
			for werr == nil && done[o]+1 < end {
				r, ok := j.recs[o][done[o]+1]
				if !ok {
					return
				}
				delete(j.recs[o], r.Seq)
				done[o] = r.Seq
				werr = writeLine(w, r)
			}
		}
		if err := readLines(logPath, func(line []byte, over bool) {
			r, ok := headRecord(line)
			if ok && journaled(r.Origin) {
				upTo(r.Origin, r.Seq)
				if r.Seq <= done[r.Origin] {
					return
				}
				if r.Seq == done[r.Origin]+1 {
					done[r.Origin] = r.Seq
					delete(j.recs[r.Origin], r.Seq)
				}
			}
			if over {
				if ok {
					werr = errors.Join(werr, writeLine(w, quarantine(r.Origin, r.Seq)))
				}
				return
			}
			if werr == nil {
				_, werr = w.Write(line)
			}
		}); err != nil {
			return err
		}
		for _, o := range slices.Sorted(maps.Keys(j.recs)) {
			upTo(o, math.MaxUint64)
			for _, seq := range slices.Sorted(maps.Keys(j.recs[o])) { // past a hole: kept, as replay keeps the log's
				if werr == nil && seq > done[o] {
					werr = writeLine(w, j.recs[o][seq])
				}
			}
		}
		return werr
	})
	if err != nil {
		return err
	}
	return os.Rename(journal, journal+".folded")
}

func writeLine(w *bufio.Writer, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	if _, err := w.Write(b); err != nil {
		return err
	}
	return w.WriteByte('\n')
}

// replaceFile writes path anew through a temporary file that is synced and renamed over it, so a crash leaves the old
// file or the new one and never half of either.
func replaceFile(path string, fill func(*bufio.Writer) error) error {
	tmp := path + ".new"
	out, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	w := bufio.NewWriter(out)
	err = fill(w)
	if err == nil {
		err = w.Flush()
	}
	if err == nil {
		err = out.Sync()
	}
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp, path)
	}
	if err != nil {
		_ = os.Remove(tmp)
	}
	return err
}

// rewriteJournalLocked writes the journal anew from the records held, each run of placeholders as one line.
func (s *Store) rewriteJournalLocked() error {
	return replaceFile(filepath.Join(s.dir, leasesFile), func(w *bufio.Writer) error {
		for _, o := range slices.Sorted(maps.Keys(s.log)) {
			if !journaled(o) {
				continue
			}
			recs := s.log[o]
			for i := 0; i < len(recs); {
				if !recs[i].IsCompacted() {
					if err := writeLine(w, recs[i]); err != nil {
						return err
					}
					i++
					continue
				}
				j := i + 1
				for j < len(recs) && recs[j].IsCompacted() {
					j++
				}
				if err := writeLine(w, journalLine{Record: msg.Record{Origin: o, Seq: recs[i].Seq}, Gap: uint64(j - i)}); err != nil {
					return err
				}
				i = j
			}
		}
		return nil
	})
}

// deadLease reports whether m is a lease that was over before cut.
func deadLease(m msg.Message, cut time.Time) bool {
	return m.Kind == msg.KindLease && m.Exp != nil && m.Exp.Before(cut)
}

// pageWord reports whether m is what a hook and the answers page told each other before cut.
func pageWord(m msg.Message, cut time.Time) bool {
	return strings.HasPrefix(m.Body, msg.PageWirePrefix) && m.At.Before(cut)
}

// compactableLocked lists the records older than cut that carry nothing any more (see the top of this file).
func (s *Store) compactableLocked(cut time.Time) []testRef {
	origins := slices.Sorted(maps.Keys(s.log))
	first := map[string]*msg.Message{} // by id: the copy that stays
	marked := map[string]bool{}        // withdrawn or changed: who read it is still needed
	for _, o := range origins {
		for _, r := range s.log[o] {
			switch {
			case r.Msg != nil:
				if first[r.Msg.ID] == nil {
					first[r.Msg.ID] = r.Msg
				}
			case r.Ack != nil:
				if id, _, ok := msg.RetractedID(r.Ack.ID); ok {
					marked[id] = true
				} else if id, ok := msg.AmendedID(r.Ack.ID); ok {
					marked[id] = true
				}
			}
		}
	}
	type receipt struct{ id, by, via string }
	seen := map[receipt]bool{}
	var out []testRef
	for _, o := range origins {
		for _, r := range s.log[o] {
			drop := false
			switch {
			case r.Msg != nil:
				m := r.Msg
				if m.At.Before(cut) {
					f := first[m.ID]
					drop = deadLease(*m, cut) || pageWord(*m, cut) || f != m && f.SameSend(*m)
				}
			case r.Ack != nil && !r.IsCompacted() && !r.Ack.At.IsZero() && r.Ack.At.Before(cut):
				a := r.Ack
				about := aboutID(a.ID)
				m := first[about]
				k := receipt{a.ID, a.By, a.Via}
				drop = seen[k] || m != nil && (deadLease(*m, cut) || pageWord(*m, cut) || about == a.ID && !marked[about] && m.Expired(cut))
				seen[k] = true
			}
			if drop {
				out = append(out, testRef{o, r.Seq})
			}
		}
	}
	return out
}

// compactLocked replaces what compactableLocked finds by placeholders, in memory, in what peers are served and on disk.
// The first time it changes the log it keeps a copy of it as it was, for a month. The copy is then emptied, not removed:
// that it is there is what says the first time has been.
func (s *Store) compactLocked(now time.Time) {
	s.lastCompact = now
	before := filepath.Join(s.dir, beforeFile)
	if fi, err := os.Lstat(before); err == nil && fi.Mode().IsRegular() && fi.Size() > 0 && now.Sub(fi.ModTime()) > backupKept {
		_ = os.Truncate(before, 0)
	}
	drop := s.compactableLocked(now.Add(-s.compactAge))
	if len(drop) == 0 {
		return
	}
	if err := keepCopy(filepath.Join(s.dir, "log.jsonl"), before); err != nil {
		s.logf("compaction put off: the log as it is could not be kept: %v", err)
		return
	}
	for _, ref := range drop {
		s.log[ref.origin][ref.seq-1] = msg.Compacted(ref.origin, ref.seq)
		s.purgedRefs[ref] = true
	}
	err := s.rewriteJournalLocked()
	if err == nil {
		err = s.rewriteLogLocked()
	}
	if err != nil {
		s.logf("could not compact the log on disk (will try again): %v", err)
		return
	}
	s.logf("compacted %d records", len(drop))
}

// keepCopy copies path to to, unless there is such a file already.
func keepCopy(path, to string) error {
	if _, err := os.Lstat(to); !os.IsNotExist(err) {
		return err
	}
	f, err := os.Open(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	defer f.Close()
	return replaceFile(to, func(w *bufio.Writer) error {
		_, err := io.Copy(w, f)
		return err
	})
}
