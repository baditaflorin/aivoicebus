package server

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"fmt"
	"strings"

	"github.com/baditaflorin/aivoicebus/internal/msg"
	"github.com/baditaflorin/aivoicebus/internal/secrets"
)

// Principal is who a bearer token belongs to.
type Principal struct {
	Name     string // what the token is called in metrics ("shared" for an unnamed one)
	Host     string // if set, the token may only act as this machine: send, ack and read mail as host/...
	Observer bool   // read-only: the replication feed, roster, threads, health
	// Replication marks a node's own token: it may ask only what one node asks of another (the
	// two replication feeds, a sealed chunk, health, the roster) and can act as nobody.
	Replication bool
}

// Kind is the principal's kind in one word, as /v1/token/seen and the peer board say it.
func (p Principal) Kind() string {
	switch {
	case p.Observer:
		return "observer"
	case p.Replication:
		return msg.TokenReplication
	case p.Host != "":
		return "machine"
	}
	return "shared"
}

// unrestricted reports whether the token may act as any machine: the shared token, or a named one (~name).
func (p Principal) unrestricted() bool { return !p.Observer && !p.Replication && p.Host == "" }

// Fingerprint is a short, non-reversible tag for a token, safe to show in logs
// and metrics so operators can tell which token a request used.
func Fingerprint(token string) string {
	h := sha256.Sum256([]byte(token))
	return hex.EncodeToString(h[:3])
}

type tokenEntry struct {
	token []byte
	who   Principal
}

// TokenSet is every token a node accepts. More than one lets a token be rotated
// without a flag day (accept old and new, move the machines, drop the old one),
// and lets each machine have its own token that can be revoked alone.
type TokenSet struct {
	entries []tokenEntry
}

// MinTokenLen is the shortest token a node will accept.
const MinTokenLen = 24

// NewTokenSet starts a set with the shared token every node has always had.
func NewTokenSet(shared string) *TokenSet {
	ts := &TokenSet{}
	ts.Add(shared, Principal{Name: "shared"})
	return ts
}

// Add accepts token for p.
func (ts *TokenSet) Add(token string, p Principal) {
	if token == "" {
		return
	}
	ts.entries = append(ts.entries, tokenEntry{token: []byte(token), who: p})
}

// Lookup finds the principal that owns got. It compares against every entry
// every time, so how long it takes says nothing about which one was close.
func (ts *TokenSet) Lookup(got []byte) (Principal, bool) {
	var found Principal
	ok := 0
	for _, e := range ts.entries {
		if subtle.ConstantTimeCompare(got, e.token) == 1 {
			found = e.who
			ok = 1
		}
	}
	return found, ok == 1
}

// Primary is the first unrestricted agent token, "" when the set holds none: what a node presents
// to its peers when it has no replication token, or when a peer does not take that one yet.
func (ts *TokenSet) Primary() string {
	for _, e := range ts.entries {
		if e.who.unrestricted() {
			return string(e.token)
		}
	}
	return ""
}

// Unrestricted counts the tokens that may act as any machine (0: the shared token is retired here).
func (ts *TokenSet) Unrestricted() int {
	n := 0
	for _, e := range ts.entries {
		if e.who.unrestricted() {
			n++
		}
	}
	return n
}

// PeerAuth is what this node presents to its peers, best first: every replication token in file
// order, then the first unrestricted token. Empty when the set holds neither, and such a node could
// not replicate.
func (ts *TokenSet) PeerAuth() *PeerAuth {
	a := &PeerAuth{}
	for _, e := range ts.entries {
		if e.who.Replication {
			a.creds = append(a.creds, peerCred{token: string(e.token), kind: msg.TokenReplication})
		}
	}
	if p := ts.Primary(); p != "" {
		a.creds = append(a.creds, peerCred{token: p, kind: "shared"})
	}
	return a
}

// Has reports whether token is one of the set's tokens.
func (ts *TokenSet) Has(token string) bool {
	for _, e := range ts.entries {
		if string(e.token) == token {
			return true
		}
	}
	return false
}

// Canaries holds every token of the set, so a message that carries one can be refused: a token
// in a message would be stored on every node and shown in the dashboard, where it cannot be taken back.
func (ts *TokenSet) Canaries() *secrets.Canaries {
	c := secrets.NewCanaries(secrets.KindMeshToken)
	for _, e := range ts.entries {
		c.Add(string(e.token))
	}
	return c
}

// Names lists the distinct token names, for metrics.
func (ts *TokenSet) Names() []string {
	seen := map[string]bool{}
	var out []string
	for _, e := range ts.entries {
		if !seen[e.who.Name] {
			seen[e.who.Name] = true
			out = append(out, e.who.Name)
		}
	}
	return out
}

// ParseTokens reads a node's token file, one token per line:
//
//	longrandomtoken                 the shared token (any number of them, to rotate)
//	laptop-a:longrandomtoken        that machine's own token: it may only act as laptop-a/...
//	~backup:longrandomtoken         a named token with no machine restriction, to tell it apart in metrics
//	+node:longrandomtoken           the replication token: what the nodes present to each other, and
//	                                good for nothing else (the name is free; any number, to rotate)
//
// Blank lines and lines starting with # are ignored. A single bare token, which is
// what every node had before, parses as the shared token. The file must hold a replication
// token or an unrestricted one, or the node would have nothing to show its peers; with a
// replication token it needs no unrestricted token at all.
//
// A release from before replication tokens reads a "+node:" line as the machine token of a machine
// named "+node", which no identity can be: it starts, and refuses that token the feed (403). So the
// line is added only once every node runs a release that knows it (docs/operations.md).
func ParseTokens(text string) (*TokenSet, error) {
	ts := &TokenSet{}
	for i, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		p := Principal{Name: "shared"}
		bare := true
		tok := line
		if name, rest, ok := strings.Cut(line, ":"); ok {
			bare = false
			name = strings.TrimSpace(name)
			tok = strings.TrimSpace(rest)
			switch {
			case name == "":
				return nil, fmt.Errorf("token file line %d: empty name before ':': fix that line, then try again", i+1)
			case name == "+":
				return nil, fmt.Errorf("token file line %d: no name after '+': name the replication token (as in +node:TOKEN), then try again", i+1)
			case strings.HasPrefix(name, "~"):
				p = Principal{Name: strings.TrimPrefix(name, "~")}
			case strings.HasPrefix(name, "+"):
				p = Principal{Name: strings.TrimPrefix(name, "+"), Replication: true}
			default:
				p = Principal{Name: name, Host: strings.ToLower(name)}
			}
		}
		if len(tok) < MinTokenLen {
			return nil, fmt.Errorf("token file line %d: a token is shorter than %d characters: fix that line (`openssl rand -hex 24` makes a token), then try again", i+1, MinTokenLen)
		}
		for _, e := range ts.entries {
			if string(e.token) == tok {
				return nil, fmt.Errorf("token file line %d: the same token appears twice: remove one, then try again", i+1)
			}
		}
		if bare { // told apart in metrics by fingerprint, so the old and the new token of a rotation are two series
			p.Name = "shared-" + Fingerprint(tok)
		}
		ts.Add(tok, p)
	}
	if len(ts.entries) == 0 {
		return nil, fmt.Errorf("token file holds no token: add one (`openssl rand -hex 24` makes it), then try again")
	}
	if len(ts.PeerAuth().creds) == 0 {
		return nil, fmt.Errorf("token file holds nothing the nodes can show each other: add a replication token (a line `+node:TOKEN`, the same on every node; `openssl rand -hex 24` makes the token) or the shared token, then try again")
	}
	return ts, nil
}
