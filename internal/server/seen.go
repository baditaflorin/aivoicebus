package server

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/baditaflorin/aivoicebus/internal/msg"
)

// The node remembers, for each machine, which kind of token last authenticated as it: every
// request made with a machine token, and every send or inbox read as an identity on that machine
// with any token. It is how the machine that handed a machine its own token (`aivoicebus token
// hand`) proves that the machine now uses it, without taking the machine's word for it: the
// answer to the hand-over must have been sent with the machine token. It is kept per node, in memory
// and in token-seen.json in the data dir (mode 600), so a restart (a rollout) does not forget it, and
// says nothing about a token beyond its kind and its name in the token file.
//
// The file is written like presence.json and ratelimits.json in the store: by the request that
// changed the record, when the last write is seenEvery old, and by flush when the node stops.
// A change that comes sooner waits in memory for the next one or for the stop. There is no timer:
// a background writer would outlive the node it belongs to (a test that removes the data dir the
// moment it ends found the file being written into it, "directory not empty"), and a crash loses
// the same few seconds it loses for the roster.

// maxSeenHosts bounds the record: a shared token can send as any made-up machine name.
const maxSeenHosts = 1024

var reSeenHost = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,62}$`)

type seenBoard struct {
	mu      sync.Mutex
	hosts   map[string]*msg.TokenSeen
	now     func() time.Time
	path    string    // token-seen.json, "" to keep nothing on disk
	written time.Time // when a write was last tried
	dirty   bool      // the record changed since it was last written
	every   time.Duration
}

// seenEvery bounds how often the record is written on a change: at most once in this long. What
// changed in between is written by the next change after it, or by flush.
const seenEvery = 5 * time.Second

// newSeenBoard starts from what path holds (nothing when it is "", missing or unreadable: the
// record is a convenience, and a node starts without it rather than refuse to start).
func newSeenBoard(path string) *seenBoard {
	b := &seenBoard{hosts: map[string]*msg.TokenSeen{}, now: time.Now, path: path, every: seenEvery}
	if path == "" {
		return b
	}
	if raw, err := os.ReadFile(path); err == nil {
		var hosts map[string]*msg.TokenSeen
		if json.Unmarshal(raw, &hosts) == nil {
			for h, e := range hosts {
				if e != nil && reSeenHost.MatchString(h) && len(b.hosts) < maxSeenHosts {
					e.Host = h
					b.hosts[h] = e
				}
			}
		}
	}
	return b
}

// saveLocked marks the record changed and writes it unless it was written in the last b.every. The
// caller holds mu.
func (b *seenBoard) saveLocked() {
	if b.path == "" {
		return
	}
	b.dirty = true
	if b.now().Sub(b.written) >= b.every {
		b.writeLocked()
	}
}

// flush writes the record if it changed since it was last written: the node calls it when it
// stops, so a change made in the last seconds is not forgotten by the restart.
func (b *seenBoard) flush() {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.path != "" && b.dirty {
		b.writeLocked()
	}
}

// writeLocked writes the record atomically, mode 600. A failure is ignored: it only means a
// restart forgets, and the record stays dirty for the next try, which is not before b.every has
// passed (the throttle counts attempts, as for presence.json). The caller holds mu.
func (b *seenBoard) writeLocked() {
	b.written = b.now()
	raw, err := json.Marshal(b.hosts)
	if err != nil {
		return
	}
	tmp, err := os.CreateTemp(filepath.Dir(b.path), ".token-seen-*")
	if err != nil {
		return
	}
	_, werr := tmp.Write(raw)
	cerr := tmp.Close()
	if werr != nil || cerr != nil || os.Chmod(tmp.Name(), 0o600) != nil || os.Rename(tmp.Name(), b.path) != nil {
		os.Remove(tmp.Name())
		return
	}
	b.dirty = false
}

// kindOf is the kind of token p authenticated with: machine or shared (the observer cannot act as anyone).
func kindOf(p Principal) string {
	if p.Host != "" {
		return "machine"
	}
	return "shared"
}

// note records that who authenticated as host; sendID is the message it sent, "" for any other
// request; release is the client release the request said it runs (msg.HeaderClient), "" if none.
func (b *seenBoard) note(host string, who Principal, sendID, release string) {
	host = strings.ToLower(host)
	if who.Observer || who.Replication || !reSeenHost.MatchString(host) { // neither can act as a machine
		return
	}
	now := b.now().UTC()
	b.mu.Lock()
	defer b.mu.Unlock()
	e := b.hosts[host]
	if e == nil {
		if len(b.hosts) >= maxSeenHosts {
			b.dropOldest()
		}
		e = &msg.TokenSeen{Host: host}
		b.hosts[host] = e
	}
	e.Kind, e.Name, e.At = kindOf(who), who.Name, now
	if sendID != "" {
		e.SendID, e.SendKind, e.SendName, e.SendAt = sendID, kindOf(who), who.Name, now
	}
	if msg.ValidRelease(release) {
		e.Release, e.ReleaseAt = release, now
	}
	b.saveLocked()
}

// dropOldest forgets the machine heard from longest ago. The caller holds mu.
func (b *seenBoard) dropOldest() {
	var oldest string
	var at time.Time
	for h, e := range b.hosts {
		if oldest == "" || e.At.Before(at) {
			oldest, at = h, e.At
		}
	}
	delete(b.hosts, oldest)
}

func (b *seenBoard) get(host string) msg.TokenSeen {
	b.mu.Lock()
	defer b.mu.Unlock()
	if e := b.hosts[host]; e != nil {
		return *e
	}
	return msg.TokenSeen{Host: host}
}

// handler answers GET /v1/token/seen?host=H with what this node last saw of H.
func (b *seenBoard) handler(node string) principalHandler {
	return func(w http.ResponseWriter, r *http.Request, _ Principal) {
		host := strings.ToLower(r.URL.Query().Get("host"))
		if !reSeenHost.MatchString(host) {
			http.Error(w, "bad request: host is a machine name (lowercase letters, digits, . _ -)", http.StatusBadRequest)
			return
		}
		e := b.get(host)
		e.Node = node
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(e)
	}
}
