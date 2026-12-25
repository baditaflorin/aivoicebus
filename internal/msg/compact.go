package msg

import "encoding/json"

// A node's compaction replaces a record that carries nothing any more by a placeholder: a well-formed acknowledgement
// of nothing, which every release reads, so the numbering of its origin stays whole. No message has this id (those are
// 10 hex characters), so it acknowledges nothing anywhere.
const (
	CompactedID = "-"
	CompactedBy = "-"
)

// Compacted is the placeholder at (origin, seq). It is the same on every node.
func Compacted(origin string, seq uint64) Record {
	return Record{Origin: origin, Seq: seq, Ack: &Ack{ID: CompactedID, By: CompactedBy}}
}

// MarshalJSON leaves the time out of a placeholder, of which there are as many as there are dead records. Every other
// acknowledgement is written as before.
func (a Ack) MarshalJSON() ([]byte, error) {
	if a.ID == CompactedID && a.By == CompactedBy && a.Via == "" && a.Chars == 0 && a.At.IsZero() {
		return []byte(`{"id":"-","by":"-"}`), nil
	}
	type plain Ack
	return json.Marshal(plain(a))
}

// IsCompacted reports whether r is a placeholder.
func (r Record) IsCompacted() bool {
	return r.Msg == nil && r.Ack != nil && r.Ack.ID == CompactedID && r.Ack.By == CompactedBy && r.Ack.Via == ""
}

// LeaseOrigin ends the origin of a node's own lease records. An origin of its own lets them have a journal of their own
// (they are most of the traffic and are dead within hours) while nodes that predate it replicate them like any other.
const LeaseOrigin = ".leases"

// PageWirePrefix begins the body of a message between a hook and the answers page (person.Wire).
const PageWirePrefix = "[person answer v1 "
