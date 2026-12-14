package server

import (
	"errors"
	"sync"
	"time"

	"github.com/baditaflorin/aivoicebus/internal/client"
)

// PeerAuth is the tokens a node shows its peers, best first (TokenSet.PeerAuth: its replication
// tokens, then the first unrestricted token), and which of them each peer last took.
//
// A peer that refuses one is shown the next: 401 from a peer whose token file does not hold it yet,
// 403 from a release that predates replication tokens and reads the line as a machine token. So a
// mesh moves to replication tokens one node at a time with no gap in replication, and a replication
// token is rotated the same way (new and old in the file, then the new one alone). While a peer
// takes only a lesser token, the better one is offered again every retryBetter, so the move
// finishes by itself once that peer knows it; PeerHealth.Auth says which kind a link uses.
type PeerAuth struct {
	creds []peerCred

	mu    sync.Mutex
	peers map[string]*peerChoice
	now   func() time.Time // tests
}

type peerCred struct{ token, kind string }

type peerChoice struct {
	at    int       // the token this peer last took
	retry time.Time // when at > 0: not before this is a better one offered again
}

// retryBetter is how often a peer that took only a lesser token is offered the better one again.
// Each offer it refuses is one request it counts as unauthorized, so not every pull.
const retryBetter = 30 * time.Second

// NewPeerAuth is a node with one token for its peers: the shared token every node has always had.
func NewPeerAuth(token string) *PeerAuth {
	a := &PeerAuth{}
	if token != "" {
		a.creds = []peerCred{{token: token, kind: "shared"}}
	}
	return a
}

// do runs fn with the token peer last took, then, as long as the peer refuses the token it is
// shown (client.IsRejected), with each of the others. It returns the kind of the token fn last ran
// with, and fn's error: nil as soon as one token worked, the refusal when the peer took none.
// Anything else fn fails with (the peer is down, a bad answer) says nothing about the token and
// ends the try.
func (a *PeerAuth) do(peer string, fn func(token string) error) (kind string, err error) {
	if a == nil || len(a.creds) == 0 {
		return "", errors.New("this node has no token to show its peers: add a replication token (`+node:TOKEN`) or the shared token to its token file, then restart it")
	}
	now := time.Now
	a.mu.Lock()
	if a.now != nil {
		now = a.now
	}
	start := 0 // the best token, unless this peer took another one lately
	if c := a.peers[peer]; c != nil && now().Before(c.retry) {
		start = c.at
	}
	a.mu.Unlock()
	for n := range a.creds {
		i := (start + n) % len(a.creds)
		kind = a.creds[i].kind
		if err = fn(a.creds[i].token); client.IsRejected(err) {
			continue
		}
		if err == nil {
			a.mu.Lock()
			if a.peers == nil {
				a.peers = map[string]*peerChoice{}
			}
			// The time of the next offer moves only when one was just made (or the choice changed):
			// a pull every few seconds with the token the peer takes must not put it off for ever.
			if c := a.peers[peer]; c == nil || c.at != i || !now().Before(c.retry) {
				a.peers[peer] = &peerChoice{at: i, retry: now().Add(retryBetter)}
			}
			a.mu.Unlock()
		}
		return kind, err
	}
	return kind, err
}
