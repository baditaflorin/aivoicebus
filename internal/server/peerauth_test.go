package server

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/baditaflorin/aivoicebus/internal/client"
	"github.com/baditaflorin/aivoicebus/internal/msg"
	"github.com/baditaflorin/aivoicebus/internal/sharestore"
	"github.com/baditaflorin/aivoicebus/internal/store"
)

const (
	tokR  = "replication-token-rrrrrrrrrrrrrrrrrr"
	tokR2 = "replication-token-ssssssssssssssssss"

	// noShared is a token file with no unrestricted token at all: the nodes' own and one machine's.
	noShared = "+node:" + tokR + "\nlaptop-a:" + tokM + "\n"
)

func credKinds(a *PeerAuth) string {
	var out []string
	for _, c := range a.creds {
		out = append(out, c.kind+"="+c.token[len(c.token)-2:])
	}
	return strings.Join(out, ",")
}

func TestParseTokensTakesAReplicationTokenInPlaceOfAnUnrestrictedOne(t *testing.T) {
	ts, err := ParseTokens("# the nodes' own\n" + noShared)
	if err != nil {
		t.Fatalf("a file with a replication token and no shared token must parse: %v", err)
	}
	if got, ok := ts.Lookup([]byte(tokR)); !ok || got != (Principal{Name: "node", Replication: true}) {
		t.Errorf("the + line: %+v %v", got, ok)
	}
	if got, ok := ts.Lookup([]byte(tokM)); !ok || got != (Principal{Name: "laptop-a", Host: "laptop-a"}) {
		t.Errorf("the machine line is unchanged: %+v %v", got, ok)
	}
	if ts.Primary() != "" || ts.Unrestricted() != 0 {
		t.Errorf("no token of this file is unrestricted: primary %q, %d", ts.Primary(), ts.Unrestricted())
	}
	if got := credKinds(ts.PeerAuth()); got != "replication=rr" {
		t.Errorf("what the node shows its peers: %s", got)
	}

	// With both, the replication token comes first wherever its line is, then the first unrestricted
	// token, which is all a node showed before; two replication tokens (a rotation) keep file order.
	both := mustTokens(t, tokA+"\n~backup:"+tokB+"\n+node: "+tokR+"\n+node:"+tokR2+"\n")
	if got := credKinds(both.PeerAuth()); got != "replication=rr,replication=ss,shared=aa" {
		t.Errorf("order: %s", got)
	}
	if both.Unrestricted() != 2 || both.Primary() != tokA {
		t.Errorf("unrestricted %d, primary %q", both.Unrestricted(), both.Primary())
	}
	// No replication token: exactly what a node did before.
	if got := credKinds(mustTokens(t, tokA+"\nlaptop-a:"+tokM+"\n").PeerAuth()); got != "shared=aa" {
		t.Errorf("fallback: %s", got)
	}

	for name, text := range map[string]string{
		"no name after +":     "+:" + tokR + "\n",
		"short after +":       "+node:short\n",
		"the same token as +": tokR + "\n+node:" + tokR + "\n",
	} {
		if _, err := ParseTokens(text); err == nil {
			t.Errorf("%s: want an error", name)
		}
	}
	// Neither kind: the error says both ways out.
	_, err = ParseTokens("laptop-a:" + tokM + "\n")
	if err == nil || !strings.Contains(err.Error(), "+node:TOKEN") || !strings.Contains(err.Error(), "shared token") {
		t.Errorf("a file the nodes could not replicate with: %v", err)
	}
}

// replNode is a node with shared spaces whose token file is text.
func replNode(t *testing.T, name, text string, opts ...Option) *shareNode {
	t.Helper()
	dir := t.TempDir()
	st, err := store.Open(dir, name)
	if err != nil {
		t.Fatal(err)
	}
	sh, err := sharestore.Open(filepath.Join(dir, "share"), name, sharestore.DefaultLimits(), ThreadActivity(st))
	if err != nil {
		t.Fatal(err)
	}
	opts = append([]Option{WithTokenSet(mustTokens(t, text)), WithObserverToken(tokO), WithNode(name), WithShares(sh, nil)}, opts...)
	n := &shareNode{srv: httptest.NewServer(NewHandler(st, "", opts...)), st: st, sh: sh, dir: dir, name: name}
	t.Cleanup(n.stop)
	return n
}

func TestTheReplicationTokenIsAdmittedOnlyWhereANodeAsksItsPeer(t *testing.T) {
	n := replNode(t, "n1", noShared)
	root, err := n.st.Send(msg.Message{From: "laptop-a/claude.1", To: "desk/codex", Body: "for desk only"})
	if err != nil {
		t.Fatal(err)
	}
	do := func(method, path, body string) (int, string, string) {
		t.Helper()
		req, _ := http.NewRequest(method, n.srv.URL+path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+tokR)
		resp, err := n.srv.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, resp.Header.Get(msg.HeaderRefused), string(b)
	}

	// What one node asks of another, and what kind of token this is: to read, nothing else.
	for _, path := range []string{"/v1/sync?vv=%7B%7D", "/v1/health", "/v1/roster", "/v1/roster?since=2026-01-02T03:04:05Z", "/v1/token", "/v1/share/sync?vv=%7B%7D"} {
		if code, _, body := do("GET", path, ""); code != 200 {
			t.Errorf("GET %s: %d %q, want 200", path, code, body)
		}
	}
	// a chunk this node does not hold: asked for, and answered as to any agent token
	if code, why, _ := do("GET", "/v1/share/chunk?thread="+root.ID+"&sha="+strings.Repeat("ab", 32), ""); code != http.StatusNotFound || why != msg.RefusedGone {
		t.Errorf("a chunk: %d %q, want the node's own 404", code, why)
	}
	if _, _, body := do("GET", "/v1/token", ""); !strings.Contains(body, `"replication":true`) || !strings.Contains(body, `"host":""`) || !strings.Contains(body, `"name":"node"`) {
		t.Errorf("/v1/token says what it is: %s", body)
	}
	if _, _, body := do("GET", "/v1/sync?vv=%7B%7D", ""); !strings.Contains(body, "for desk only") {
		t.Errorf("the feed holds the record: %s", body)
	}

	// Everything else is closed: acting as anyone, reading mail or a thread, files, the rest of the
	// shared spaces, releases, and writing to the routes it may read.
	send := `{"from":"laptop-a/claude.1","to":"all","body":"hello"}`
	ack := `{"id":"` + root.ID + `","by":"desk/codex"}`
	for _, c := range []struct{ method, path, body string }{
		{"POST", "/v1/send", send},
		{"POST", "/v1/ack", ack},
		{"POST", "/v1/retract", `{"id":"` + root.ID + `","by":"laptop-a/claude.1"}`},
		{"GET", "/v1/inbox?me=desk/codex", ""},
		{"GET", "/v1/inbox?me=desk/codex&peek=1", ""},
		{"GET", "/v1/thread?id=" + root.ID, ""},
		{"GET", "/v1/who", ""},
		{"GET", "/v1/leases", ""},
		{"GET", "/v1/receipts?id=" + root.ID, ""},
		{"GET", "/v1/token/seen?host=laptop-a", ""},
		{"GET", "/v1/unsigned", ""},
		{"GET", "/metrics", ""},
		{"POST", "/v1/files", "x"},
		{"GET", "/v1/files/" + strings.Repeat("a", 32), ""},
		{"POST", "/v1/share/upload?thread=" + root.ID, "{}"},
		{"POST", "/v1/share/put", "{}"},
		{"POST", "/v1/share/key", "{}"},
		{"GET", "/v1/share/index?thread=" + root.ID, ""},
		{"GET", "/v1/release/manifest.json", ""},
		{"POST", "/v1/sync?vv=%7B%7D", ""},
		{"POST", "/v1/share/sync?vv=%7B%7D", ""},
		{"POST", "/v1/share/chunk?thread=" + root.ID, ""},
		{"DELETE", "/v1/health", ""},
		{"POST", "/v1/roster", ""},
	} {
		code, why, body := do(c.method, c.path, c.body)
		if code != http.StatusForbidden || why != msg.RefusedReadOnly || !strings.Contains(body, "replication token") {
			t.Errorf("%s %s: %d %q %q, want 403 %s", c.method, c.path, code, why, body, msg.RefusedReadOnly)
		}
	}
	if _, there := n.st.Who()["desk/codex"]; there {
		t.Error("a refused inbox read made a session")
	}
	if got := n.st.Inbox("desk/codex", false); len(got) != 1 || got[0].ID != root.ID {
		t.Errorf("nothing was sent, acknowledged or retracted: %d waiting", len(got))
	}
	// It is a token like the others in two ways: a message that carries it is refused, and the
	// machine token beside it still works with no shared token in the file.
	payload, _ := json.Marshal(map[string]string{"from": "laptop-a/claude.1", "to": "all", "body": "the nodes use " + tokR})
	if code, _ := call(t, n.srv, tokM, "POST", "/v1/send", string(payload)); code != http.StatusUnprocessableEntity {
		t.Errorf("a message that carries the replication token: %d", code)
	}
	if code, body := call(t, n.srv, tokM, "POST", "/v1/send", send); code != 200 {
		t.Errorf("the machine token sends: %d %q", code, body)
	}
	if code, _ := call(t, n.srv, tokM, "GET", "/v1/sync?vv=%7B%7D", ""); code != http.StatusForbidden {
		t.Errorf("a machine token still may not take the feed: %d", code)
	}
	h, err := n.client(tokM).Health()
	if err != nil || h.SharedTokens == nil || *h.SharedTokens != 0 || !h.Has(msg.FeatureReplToken) {
		t.Errorf("health says the shared token is retired here: %v %+v", err, h.SharedTokens)
	}
}

func TestHealthCountsTheUnrestrictedTokens(t *testing.T) {
	n := replNode(t, "n1", tokA+"\n~backup:"+tokB+"\n+node:"+tokR+"\nlaptop-a:"+tokM+"\n")
	h, err := n.client(tokO).Health()
	if err != nil || h.SharedTokens == nil || *h.SharedTokens != 2 {
		t.Errorf("two unrestricted tokens: %v %+v", err, h.SharedTokens)
	}
}

// replicateBoth runs each node's replication from the other, as Run does, until the test ends.
func replicateBoth(t *testing.T, a, b *shareNode, authA, authB *PeerAuth, boardA, boardB *PeerBoard) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{}, 4)
	go func() {
		ReplicateAs(ctx, a.st, []string{b.srv.URL}, authA, 20*time.Millisecond, boardA)
		done <- struct{}{}
	}()
	go func() {
		ReplicateAs(ctx, b.st, []string{a.srv.URL}, authB, 20*time.Millisecond, boardB)
		done <- struct{}{}
	}()
	go func() {
		ReplicateShares(ctx, a.sh, []string{b.srv.URL}, authA, 20*time.Millisecond, &shareBoard{}, io.Discard)
		done <- struct{}{}
	}()
	go func() {
		ReplicateShares(ctx, b.sh, []string{a.srv.URL}, authB, 20*time.Millisecond, &shareBoard{}, io.Discard)
		done <- struct{}{}
	}()
	t.Cleanup(func() {
		cancel()
		for range 4 {
			select {
			case <-done:
			case <-time.After(5 * time.Second):
				t.Error("replication did not stop")
			}
		}
	})
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatalf("%s: not within 10s", what)
}

func linkAuth(b *PeerBoard) string {
	for _, p := range b.Snapshot() {
		if p.OK {
			return p.Auth
		}
		return "down: " + p.Error
	}
	return ""
}

func TestTwoNodesReplicateWithNoUnrestrictedTokenInEitherFile(t *testing.T) {
	boardA, boardB := NewPeerBoard(nil), NewPeerBoard(nil)
	a, b := replNode(t, "na", noShared, WithPeerBoard(boardA)), replNode(t, "nb", noShared, WithPeerBoard(boardB))
	replicateBoth(t, a, b, mustTokens(t, noShared).PeerAuth(), mustTokens(t, noShared).PeerAuth(), boardA, boardB)

	// a client with its machine token writes to one node and reads from the other, both ways
	ca, cb := a.client(tokM), b.client(tokM)
	ca.NoSign, cb.NoSign = true, true
	m1, err := ca.Send(msg.Message{From: "laptop-a/claude.1", To: "laptop-a/codex.2", Body: "written on a"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cb.Send(msg.Message{From: "laptop-a/codex.2", To: "laptop-a/claude.1", Body: "written on b"}); err != nil {
		t.Fatal(err)
	}
	eventually(t, "each node holds what the other took", func() bool {
		return len(b.st.Thread(m1.ID)) == 1 && len(a.st.Inbox("laptop-a/claude.1", false)) == 1
	})
	if err := cb.Ack(m1.ID, "laptop-a/codex.2"); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the read receipt reaches the first node", func() bool { return len(a.st.Inbox("laptop-a/codex.2", false)) == 0 })

	// the roster is gossiped with the same token
	if _, err := cb.Inbox("laptop-a/codex.2", false); err != nil {
		t.Fatal(err)
	}
	eventually(t, "a session seen by one node is in the other's roster", func() bool {
		for _, e := range a.st.RosterSince(time.Time{}) {
			if e.Me == "laptop-a/codex.2" {
				return true
			}
		}
		return false
	})

	// and the shared spaces: the feed, then the chunk a version needs
	sealed := shSealed(2000)
	sha, err := ca.ShareUpload(m1.ID, sealed)
	if err != nil {
		t.Fatal(err)
	}
	v := msg.ShareVersion{ID: shHex(32), Name: shHex(32), KeyID: shHex(16), Chunks: []string{sha}, Meta: "bWV0YQ==", By: "laptop-a/claude.1"}
	if _, err := ca.SharePut(m1.ID, v); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the other node holds the version and its chunk", func() bool {
		got, err := cb.ShareChunk(m1.ID, sha)
		return err == nil && bytes.Equal(got, sealed)
	})

	for name, board := range map[string]*PeerBoard{"a": boardA, "b": boardB} {
		if got := linkAuth(board); got != msg.TokenReplication {
			t.Errorf("node %s reaches its peer with %q, want the replication token", name, got)
		}
	}
	// what `aivoicebus token report --retire` and deploy/node-token.sh read
	h, err := ca.Health()
	if err != nil || len(h.Peers) != 1 || !h.Peers[0].OK || h.Peers[0].Auth != msg.TokenReplication || h.SharedTokens == nil || *h.SharedTokens != 0 {
		t.Fatalf("health: %v %+v", err, h)
	}
}

func TestRunStartsAndTakesFromItsPeerWithOnlyAReplicationToken(t *testing.T) {
	peer := replNode(t, "peer", noShared)
	if _, err := peer.st.Send(msg.Message{From: "laptop-a/claude.1", To: "all", Body: "held by the peer"}); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	tokens := filepath.Join(root, "token")
	if err := os.WriteFile(tokens, []byte(noShared), 0o600); err != nil {
		t.Fatal(err)
	}
	held, err := net.Listen("tcp", "127.0.0.1:0") // Run gets as far as listening, and stops there
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close()
	var out bytes.Buffer
	err = Run(Options{Addr: held.Addr().String(), DataDir: filepath.Join(root, "data"), Node: "fresh", TokenFile: tokens,
		Peers: []string{peer.srv.URL}, SyncEvery: time.Hour, Out: &out})
	if err == nil || strings.Contains(err.Error(), "token") {
		t.Fatalf("want the listen error after a clean start, got: %v", err)
	}
	if !strings.Contains(out.String(), "recovered 1 record(s) from "+peer.srv.URL) {
		t.Errorf("the node took its peer's records with the replication token before listening:\n%s", out.String())
	}

	// A file the nodes could not replicate with stops the node before anything else, and says why.
	if err := os.WriteFile(tokens, []byte("laptop-a:"+tokM+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	err = Run(Options{Addr: held.Addr().String(), DataDir: filepath.Join(root, "data2"), Node: "fresh", TokenFile: tokens})
	if err == nil || !strings.Contains(err.Error(), "replication token") {
		t.Errorf("neither a replication nor an unrestricted token: %v", err)
	}
}

// countRejected wraps a node and counts the requests it refused for their token.
func countRejected(h http.Handler, n *atomic.Int64) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		if rec.Code == http.StatusUnauthorized || rec.Code == http.StatusForbidden {
			n.Add(1)
		}
		for k, v := range rec.Header() {
			w.Header()[k] = v
		}
		w.WriteHeader(rec.Code)
		_, _ = w.Write(rec.Body.Bytes())
	})
}

func TestANodeFallsBackToTheSharedTokenUntilItsPeerTakesTheReplicationToken(t *testing.T) {
	// Three peers a node with "shared + replication" may meet while a mesh is upgraded:
	for name, peerTokens := range map[string]*TokenSet{
		// this release, its token file not yet given the line: the token is unknown (401)
		"a peer that does not hold the token yet": mustTokens(t, tokA+"\n"),
		// a release from before replication tokens, given the line: it reads "+node" as a machine (403 on the feed)
		"a peer too old to know the line": func() *TokenSet {
			ts := mustTokens(t, tokA+"\n")
			ts.Add(tokR, Principal{Name: "+node", Host: "+node"})
			return ts
		}(),
	} {
		t.Run(name, func(t *testing.T) {
			peerStore, _ := store.Open(t.TempDir(), "peer")
			peerStore.Send(msg.Message{From: "a/b", To: "all", Body: "from the peer"})
			var rejected atomic.Int64
			var handler atomic.Pointer[http.Handler]
			serve := func(h http.Handler) { handler.Store(&h) }
			serve(countRejected(NewHandler(peerStore, "", WithTokenSet(peerTokens), WithNode("peer")), &rejected))
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { (*handler.Load()).ServeHTTP(w, r) }))
			defer srv.Close()

			mine, _ := store.Open(t.TempDir(), "mine")
			auth := mustTokens(t, tokA+"\n+node:"+tokR+"\n").PeerAuth()
			var clock atomic.Int64
			start := time.Now()
			auth.now = func() time.Time { return start.Add(time.Duration(clock.Load())) }
			board := NewPeerBoard([]string{srv.URL})

			if n, err := pull(mine, srv.URL, auth, board); err != nil || n != 1 {
				t.Fatalf("the first pull falls back within the same pass: %d %v", n, err)
			}
			if got := linkAuth(board); got != "shared" {
				t.Errorf("the link says which token it uses: %q", got)
			}
			if p := board.Snapshot()[0]; p.Failures != 0 {
				t.Errorf("a refused offer is not a failed pull: %d", p.Failures)
			}
			first := rejected.Load()
			if first == 0 {
				t.Fatal("the peer was offered the replication token first")
			}
			// Until retryBetter has passed, the token the peer took is used and nothing is refused.
			for _, at := range []time.Duration{retryBetter / 3, 2 * retryBetter / 3} {
				clock.Store(int64(at))
				if _, err := pull(mine, srv.URL, auth, board); err != nil {
					t.Fatal(err)
				}
				gossip(mine, srv.URL, auth, time.Time{})
			}
			if got := rejected.Load(); got != first {
				t.Errorf("the peer refused %d more request(s) between offers", got-first)
			}
			// Then it is offered again (the pulls in between do not put that off), refused again,
			// and the pull still succeeds.
			clock.Store(int64(retryBetter + time.Second))
			if _, err := pull(mine, srv.URL, auth, board); err != nil || linkAuth(board) != "shared" || rejected.Load() == first {
				t.Errorf("the better token is offered again after %s: %v, link %q", retryBetter, err, linkAuth(board))
			}
			// The peer learns the token (its file gets the line, it restarts): the next offer is taken.
			serve(NewHandler(peerStore, "", WithTokenSet(mustTokens(t, tokA+"\n+node:"+tokR+"\n")), WithNode("peer")))
			clock.Store(int64(3 * retryBetter))
			if _, err := pull(mine, srv.URL, auth, board); err != nil || linkAuth(board) != msg.TokenReplication {
				t.Errorf("the link moves to the replication token by itself: %v, link %q", err, linkAuth(board))
			}
			// And when the shared token is retired on the peer, nothing changes for this node.
			serve(NewHandler(peerStore, "", WithTokenSet(mustTokens(t, "+node:"+tokR+"\n")), WithNode("peer")))
			clock.Store(int64(6 * retryBetter))
			if _, err := pull(mine, srv.URL, auth, board); err != nil || linkAuth(board) != msg.TokenReplication {
				t.Errorf("after the shared token is gone: %v, link %q", err, linkAuth(board))
			}
		})
	}
}

func TestAReplicationTokenIsRotatedWithoutAGap(t *testing.T) {
	// The peer still holds only the old token; this node already has "new, old".
	peer := replNode(t, "peer", "+node:"+tokR+"\nlaptop-a:"+tokM+"\n")
	peer.st.Send(msg.Message{From: "laptop-a/x", To: "all", Body: "from the peer"})
	mine, _ := store.Open(t.TempDir(), "mine")
	auth := mustTokens(t, "+node:"+tokR2+"\n+node:"+tokR+"\n").PeerAuth()
	board := NewPeerBoard([]string{peer.srv.URL})
	if n, err := pull(mine, peer.srv.URL, auth, board); err != nil || n != 1 || linkAuth(board) != msg.TokenReplication {
		t.Fatalf("the old replication token still works while the new one spreads: %d %v %q", n, err, linkAuth(board))
	}
	if n, _, err := pullShares(sharestoreOf(t), peer.srv.URL, auth, io.Discard); err != nil || n != 0 {
		t.Errorf("the share feed, the same way: %d %v", n, err)
	}
}

func sharestoreOf(t *testing.T) *sharestore.Store {
	t.Helper()
	sh, err := sharestore.Open(filepath.Join(t.TempDir(), "share"), "mine", sharestore.DefaultLimits(), func(string) time.Time { return time.Now() })
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sh.Close() })
	return sh
}

func TestAPeerThatTakesNoTokenOfThisNodeIsAFailedPull(t *testing.T) {
	peer := replNode(t, "peer", "+node:"+tokR2+"\n"+tokB+"\n")
	mine, _ := store.Open(t.TempDir(), "mine")
	board := NewPeerBoard([]string{peer.srv.URL})
	_, err := pull(mine, peer.srv.URL, mustTokens(t, tokA+"\n+node:"+tokR+"\n").PeerAuth(), board)
	if !client.IsRejected(err) {
		t.Fatalf("want the peer's refusal, got %v", err)
	}
	if p := board.Snapshot()[0]; p.OK || p.Failures != 1 || p.Error == "" {
		t.Errorf("the board says the link is down: %+v", p)
	}
	// a node with nothing to show (never built by ParseTokens, which refuses such a file)
	if _, err := pull(mine, peer.srv.URL, NewPeerAuth(""), nil); err == nil || !strings.Contains(err.Error(), "no token to show") {
		t.Errorf("no token at all: %v", err)
	}
}
