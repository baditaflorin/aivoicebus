// Package client talks to the aivoicebus nodes over HTTP: node failover, quorum
// writes, and one typed method per API call. It is the only package (besides
// the server) that knows the URL layout.
package client

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"reflect"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/baditaflorin/aivoicebus/internal/config"
	"github.com/baditaflorin/aivoicebus/internal/msg"
	"github.com/baditaflorin/aivoicebus/internal/person"
	"github.com/baditaflorin/aivoicebus/internal/view"
)

// release is the release of this program, sent with every request (msg.HeaderClient) so the nodes
// can say which release each machine runs. The command line sets it at start (SetRelease); "" sends
// nothing. Atomic: requests in flight read it while a test, or a second Run, sets it.
var release atomic.Pointer[string]

// SetRelease sets the release every request says it runs ("" for none).
func SetRelease(v string) { release.Store(&v) }

// Release is the release requests say they run.
func Release() string {
	if p := release.Load(); p != nil {
		return *p
	}
	return ""
}

// ErrNoURL is returned by FromEnv when no node URL is configured.
var ErrNoURL = errors.New("AIVOICEBUS_URL not set (comma-separate several nodes): run `aivoicebus join` to connect this machine, or ask the user for the node URLs")

const (
	defaultTimeout = 8 * time.Second
	gatherTimeout  = 3 * time.Second // per node, when every node is asked at once
)

// StatusError is a node's definitive refusal of a request: a 4xx answer.
type StatusError struct {
	Code   int
	Status string // "429 Too Many Requests"
	Text   string // what the node said
	// Reason is why, as one msg.Refused* word: the node's msg.HeaderRefused, or what its status
	// and text add up to for a node from before that header ("" when unknown).
	Reason     string
	RetryAfter time.Duration // the node's Retry-After, when it gave one
}

// Error is one safe line that says what happened and what to do next, in this client's words for
// a reason it knows: a node is a peer, so its words never reach a terminal or an error object raw.
func (e *StatusError) Error() string {
	return e.explained(e.Refused())
}

// IsNotFound reports whether err is a node saying the endpoint does not exist,
// which is how a node from before the endpoint was added answers.
func IsNotFound(err error) bool {
	var se *StatusError
	return errors.As(err, &se) && se.Code == http.StatusNotFound
}

// unreachableError is "no node answered": the mesh is away, as opposed to a node saying no. It
// does not unwrap to the last failure: callers that look for a node's refusal must not find one here.
type unreachableError struct{ last error }

func (e *unreachableError) Error() string {
	return fmt.Sprintf("no node reachable: %v. Check the network, then run `aivoicebus doctor` (it says which node fails and why)", e.last)
}

func unreachable(last error) error { return &unreachableError{last} }

// IsUnreachable reports whether err is the failure of every node to answer (the exit code
// that tells a script to retry later rather than fix its request).
func IsUnreachable(err error) bool {
	var ue *unreachableError
	return errors.As(err, &ue)
}

// IsRejected reports whether err is a node refusing the token it was given (401), or
// refusing what the token may do (403). Either way this machine receives nothing until
// the token or the identity is fixed, which is not the same as the mesh being down.
func IsRejected(err error) bool {
	var se *StatusError
	return errors.As(err, &se) && (se.Code == http.StatusUnauthorized || se.Code == http.StatusForbidden)
}

// Client calls a set of equivalent nodes.
type Client struct {
	URLs    []string      // nodes to try, in order
	Token   string        // bearer token: a machine's own, the shared one, the observer's, or (node to node) the replication token
	Timeout time.Duration // per request; 0 means 8s
	// Deadline, when set, bounds the whole call across every node and request, on top of Timeout.
	Deadline time.Time
	Warn     io.Writer // where partial-write warnings go; nil means stderr
	// NoSign sends messages unsigned (a node replaying or relaying what others wrote, tests).
	NoSign bool
	// Key, when set, signs what this client sends instead of the key files of the machine it runs on: for a program
	// that is a machine of its own on the mesh (the answers relay). NoSign does not turn it off.
	Key ed25519.PrivateKey

	// Labels are declared with every inbox read, so selector messages
	// ("@repo=x") reach this session and the roster shows what it works on.
	Labels msg.Labels
	// LabelsFn, when set, gives the labels to declare in place of Labels, asked again with each read: for a process that
	// runs longer than some of what it declares (DeclareFrom sets it, with a cache).
	LabelsFn func() msg.Labels
	// Title is the session's title to declare, when the caller knows it (the session-start hook);
	// empty means: whatever config.Title finds for the identity.
	Title string
	// Prompted says that the person has just written in this session, with each Inbox read: the nodes
	// offer a task to the session the person is at first (msg.OfferTier). The prompt hook sets it.
	Prompted bool
	// Lane asks the nodes for the test lane on every inbox and thread read (msg.ParamLane), and keeps
	// the test messages that come back. Only commands that mean to read tests set it (inbox --test,
	// the worker of a session that opted in, selftest); every other read leaves test messages out even
	// when a node that predates the lane serves them (see keepLane).
	Lane bool
	// Raw keeps every message a node serves, test messages included, whatever Lane says: for checking
	// what a node does (selftest asks whether it hides the lane from a read that did not ask for it),
	// never for showing anything to anyone.
	Raw bool
	// Silent keeps this client's reads from making the sound of what they find. `aivoicebus listen` reads the
	// person's mail with Peek and taps for it itself (NoteHeard counts what it taps for, TapArrivals taps), so
	// the tap a Peek would make must not take the message first and leave the listener with nothing to count.
	Silent bool

	// Latest is the newest release number a node announced on any response so
	// far ("" if none did). It is a hint: verify the signed manifest before acting.
	Latest string

	// Server is what the node that answered last said about itself in its headers.
	// It is written by every call, so share a Client between goroutines only if
	// you do not read it.
	Server ServerInfo

	// HedgeDelay is how long a read waits on a node before also asking the next
	// one (the first answer wins, the other is cancelled); a node that fails is
	// replaced at once. 0 means 250ms. Writes are never hedged.
	HedgeDelay time.Duration
	// WriteQuorum is how many nodes a write must reach, sent in parallel; 0 means 2.
	WriteQuorum int

	hdr sync.Mutex // guards Latest and Server, which concurrent attempts both write
}

// ServerInfo is what a node says about itself on every answer.
type ServerInfo struct {
	Version string    // the release it runs ("" from a node that does not say)
	Date    time.Time // its clock, to the second
}

// Raw, passed as the out argument, receives a response body verbatim instead
// of decoding it as JSON. Limit bounds how much is read.
type Raw struct {
	Data  []byte
	Limit int64
}

// FromEnv builds a client from AIVOICEBUS_URL (or the env file) and the token.
func FromEnv() (*Client, error) {
	urls := config.URLs()
	if len(urls) == 0 {
		return nil, ErrNoURL
	}
	c := &Client{URLs: urls, Token: config.Token("")}
	if n, err := strconv.Atoi(os.Getenv("AIVOICEBUS_WRITE_QUORUM")); err == nil && n > 0 {
		c.WriteQuorum = n
	}
	if n, err := strconv.Atoi(os.Getenv("AIVOICEBUS_HEDGE_MS")); err == nil && n > 0 {
		c.HedgeDelay = time.Duration(n) * time.Millisecond
	}
	return c, nil
}

// WithLane is a client like c that reads the test lane (see Lane): its own settings and nothing it
// learned from the nodes, so c itself keeps reading without it.
func (c *Client) WithLane() *Client {
	return &Client{URLs: c.URLs, Token: c.Token, Timeout: c.Timeout, Deadline: c.Deadline, Warn: c.Warn, NoSign: c.NoSign, Key: c.Key, Labels: c.Labels, LabelsFn: c.LabelsFn,
		Title: c.Title, HedgeDelay: c.HedgeDelay, WriteQuorum: c.WriteQuorum, Lane: true}
}

// WithRaw is a client like c that keeps what the nodes serve as it is (see Raw) and asks for the test
// lane only if lane says so.
func (c *Client) WithRaw(lane bool) *Client {
	r := c.WithLane()
	r.Lane, r.Raw = lane, true
	return r
}

func (c *Client) hedgeDelay() time.Duration {
	if c.HedgeDelay > 0 {
		return c.HedgeDelay
	}
	return 250 * time.Millisecond
}

func (c *Client) writeQuorum() int {
	if c.WriteQuorum > 0 {
		return c.WriteQuorum
	}
	return 2
}

func (c *Client) timeout() time.Duration {
	if c.Timeout > 0 {
		return c.Timeout
	}
	return defaultTimeout
}

// once makes one attempt against one node. final reports that the outcome is
// definitive (success, or a 4xx such as a bad token) and must not fail over.
func (c *Client) once(base, method, path string, in, out any) (final bool, err error) {
	return c.onceCtx(context.Background(), base, method, path, in, out)
}

// attempt is a private copy for one concurrent attempt: attempts never share state, and only
// the winner's headers are adopted into c (in the caller's goroutine, before it returns), so a
// cancelled loser can never write c.Latest or c.Server after the call is over.
func (c *Client) attempt() *Client {
	return &Client{Token: c.Token, Timeout: c.Timeout, Deadline: c.Deadline}
}

func (c *Client) adopt(a *Client) {
	c.hdr.Lock()
	defer c.hdr.Unlock()
	if a.Latest != "" {
		c.Latest = a.Latest
	}
	if a.Server.Version != "" || !a.Server.Date.IsZero() {
		c.Server = a.Server
	}
}

// onceCtx is once that gives up when ctx is cancelled.
func (c *Client) onceCtx(ctx context.Context, base, method, path string, in, out any) (final bool, err error) {
	if !c.Deadline.IsZero() {
		var cancel context.CancelFunc
		ctx, cancel = context.WithDeadline(ctx, c.Deadline)
		defer cancel()
	}
	var body io.Reader
	if in != nil {
		b, _ := json.Marshal(in)
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, base+path, body)
	if err != nil {
		return false, fmt.Errorf("bad node url %q: %v", base, err)
	}
	req.Header.Set("Authorization", "Bearer "+c.Token)
	req.Header.Set("Content-Type", "application/json")
	if r := Release(); r != "" {
		req.Header.Set(msg.HeaderClient, r)
	}
	resp, err := (&http.Client{Timeout: c.timeout()}).Do(req)
	if err != nil {
		return false, err
	}
	defer resp.Body.Close()
	c.hdr.Lock()
	if v := resp.Header.Get(msg.HeaderLatest); v != "" {
		c.Latest = v
	}
	c.Server = ServerInfo{Version: resp.Header.Get(msg.HeaderVersion)}
	if d, err := http.ParseTime(resp.Header.Get("Date")); err == nil {
		c.Server.Date = d
	}
	c.hdr.Unlock()
	if resp.StatusCode >= 500 {
		return false, fmt.Errorf("%s: %s", base, resp.Status)
	}
	if resp.StatusCode != 200 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		text := strings.TrimSpace(string(b))
		retry, _ := strconv.Atoi(resp.Header.Get("Retry-After"))
		return true, &StatusError{Code: resp.StatusCode, Status: resp.Status, Text: text,
			Reason: reasonOf(resp.StatusCode, resp.Header.Get(msg.HeaderRefused), text), RetryAfter: time.Duration(retry) * time.Second}
	}
	if out == nil {
		return true, nil
	}
	if raw, ok := out.(*Raw); ok {
		b, err := io.ReadAll(io.LimitReader(resp.Body, raw.Limit+1))
		if err != nil {
			return false, err // a body cut short is a network problem: try another node
		}
		if int64(len(b)) > raw.Limit {
			return true, fmt.Errorf("response is larger than %d bytes: ask the user to check the node (`aivoicebus nodes`)", raw.Limit)
		}
		raw.Data = b
		return true, nil
	}
	// A peer that answers with an endless array would otherwise be read into memory whole,
	// and a node does exactly that at start, before it listens: so a response has a size.
	lr := &io.LimitedReader{R: resp.Body, N: maxResponse + 1}
	derr := json.NewDecoder(lr).Decode(out)
	if lr.N <= 0 {
		return false, fmt.Errorf("%s: response is larger than %d bytes", base, maxResponse) // nextstep: one node's failure; unreachable() says what to do
	}
	return true, derr
}

// maxResponse is the most JSON a node's answer may hold. A legitimate sync page is far below it
// (a page is capped at about a megabyte, and a node that predates paging at 500 records).
const maxResponse = 16 << 20

// do asks the nodes until one answers. Network errors and 5xx fail over; 4xx (bad
// token, bad request) are final. A read that names several nodes is hedged: if
// the first has not answered within HedgeDelay the next is asked too, and the
// first answer wins, so one hung node costs a session start a quarter of a second
// and not its whole timeout. Anything else is tried one node at a time.
func (c *Client) do(urls []string, method, path string, in, out any) error {
	if len(urls) > 1 && method == http.MethodGet {
		return c.hedged(urls, method, path, in, out)
	}
	var last error
	for _, u := range urls {
		final, err := c.once(u, method, path, in, out)
		if final {
			return err
		}
		last = err
	}
	return unreachable(last)
}

// newOut returns an empty destination of the same kind as out, so concurrent
// attempts each decode into their own and only the winner is copied to out.
func newOut(out any) any {
	switch o := out.(type) {
	case nil:
		return nil
	case *Raw:
		return &Raw{Limit: o.Limit}
	}
	return reflect.New(reflect.TypeOf(out).Elem()).Interface()
}

// assignOut copies the winning attempt's result to out.
func assignOut(out, val any) {
	switch o := out.(type) {
	case nil:
	case *Raw:
		o.Data = val.(*Raw).Data
	default:
		reflect.ValueOf(out).Elem().Set(reflect.ValueOf(val).Elem())
	}
}

func (c *Client) hedged(urls []string, method, path string, in, out any) error {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	type result struct {
		final bool
		err   error
		val   any
		from  *Client
	}
	results := make(chan result, len(urls))
	launch := func(u string) {
		val, from := newOut(out), c.attempt()
		go func() {
			final, err := from.onceCtx(ctx, u, method, path, in, val)
			results <- result{final, err, val, from}
		}()
	}
	next, inflight := 1, 1
	launch(urls[0])
	var last error
	for inflight > 0 {
		select {
		case r := <-results:
			inflight--
			if r.final {
				c.adopt(r.from)
				if r.err == nil {
					assignOut(out, r.val)
				}
				return r.err
			}
			last = r.err
			if next < len(urls) { // that node failed: do not wait to try the next
				launch(urls[next])
				next++
				inflight++
			}
		case <-time.After(c.hedgeDelay()):
			if next < len(urls) { // slow: ask the next as well and take whoever answers first
				launch(urls[next])
				next++
				inflight++
			}
		}
	}
	return unreachable(last)
}

// quorum POSTs to the nodes in parallel and succeeds once WriteQuorum of them
// (2 unless set) accepted it, or all reachable ones did if fewer are up, so a single
// node dying right after a write cannot strand it. A node that fails is replaced by
// the next one at once, and one that is merely slow by another after HedgeDelay.
// Servers dedupe by client-chosen id.
func (c *Client) quorum(path string, in, out any) error {
	return c.quorumWith(path, in, out, c.writeQuorum(), nil)
}

// quorumWith is quorum for a write that needs want nodes. soft, if given, is asked about each
// refusal a node makes (a 4xx): true says that node merely cannot take this write, and the next one
// is asked, as for a node that is down; false makes it final, as every refusal is for quorum.
func (c *Client) quorumWith(path string, in, out any, want int, soft func(error) bool) error {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	type result struct {
		err  error
		val  any
		from *Client
	}
	results := make(chan result, len(c.URLs))
	next, inflight, ok := 0, 0, 0
	start := func() {
		u, val, from := c.URLs[next], newOut(out), c.attempt()
		next++
		inflight++
		go func() {
			_, err := from.onceCtx(ctx, u, http.MethodPost, path, in, val)
			results <- result{err, val, from}
		}()
	}
	for next < len(c.URLs) && inflight < want {
		start()
	}
	var last, refusal error
	var win any
	var winFrom *Client
	// A node that is slow rather than failed must not hold a write for its whole timeout: after
	// the hedge delay one more node is asked (writes are idempotent: servers dedupe by id), and
	// then another each delay, until the quorum is reached.
	hedge := time.NewTimer(c.hedgeDelay())
	defer hedge.Stop()
	for inflight > 0 {
		var r result
		select {
		case r = <-results:
		case <-hedge.C:
			if refusal == nil && next < len(c.URLs) {
				start()
			}
			hedge.Reset(c.hedgeDelay())
			continue
		}
		inflight--
		if r.err != nil {
			var refused *StatusError
			if errors.As(r.err, &refused) && (soft == nil || !soft(r.err)) {
				// A node refused the request itself (rate limit, bad request): the others
				// would too, or would let it through only to defeat the limit, so no more
				// nodes are asked. Attempts already under way are waited for, though: one
				// of them may have stored the message, and cancelling it would report a
				// refusal for a message that is on the board.
				if refusal == nil {
					refusal = r.err
				}
				continue
			}
			last = r.err
			if refusal == nil && ok+inflight < want && next < len(c.URLs) {
				start()
			}
			continue
		}
		ok++
		if win == nil {
			win, winFrom = r.val, r.from
		}
		if ok >= want {
			c.adopt(winFrom)
			assignOut(out, win)
			return nil
		}
	}
	if ok > 0 {
		c.adopt(winFrom)
		assignOut(out, win)
		w := c.Warn
		if w == nil {
			w = os.Stderr
		}
		fmt.Fprintf(w, "warning: only %d node(s) took the write\n", ok)
		return nil
	}
	switch {
	case refusal != nil:
		return refusal
	case last == nil:
		return ErrNoURL
	}
	return unreachable(last)
}

// Send posts a message (written to two nodes) and returns it as stored. When another message holds
// its id it goes out under a fresh one: see SendRedrawing.
func (c *Client) Send(m msg.Message) (msg.Message, error) {
	out, _, err := c.SendRedrawing(m)
	return out, err
}

// SendOnce posts m under its own id and never redraws it: for a message whose id says what it is (the
// one that tells the person nobody took a task, msg.EscalationID), where another message already
// holding the id means it was said. IDTaken tells that answer apart.
func (c *Client) SendOnce(m msg.Message) (msg.Message, error) {
	out, err := c.send(m)
	if err == nil && idTaken(m, out, nil) { // an older node answers a held id with the message it holds
		return out, &StatusError{Code: http.StatusConflict, Status: "409 Conflict", Text: "another message holds this id", Reason: msg.RefusedIDTaken}
	}
	if err == nil {
		c.soundSent(m)
	}
	return out, err
}

// IDTaken reports whether err is a node saying another message holds the id that was sent.
func IDTaken(err error) bool {
	var se *StatusError
	return errors.As(err, &se) && se.Refused() == msg.RefusedIDTaken
}

// SendRedrawing is Send that also returns the message as it went out: m, or m under a fresh id of
// the same shape (msg.NewIDLike). Ids are random, so two senders can draw one. A node of this release
// refuses the second (msg.RefusedIDTaken); a node of an older release answers a held id with the message it holds
// and a 200, which is the same collision (see idTaken). Either way nothing of this message is stored on that
// node, so it is signed again (the signature covers the id) and sent once more; a second collision is an error.
func (c *Client) SendRedrawing(m msg.Message) (out, sent msg.Message, err error) {
	out, err = c.send(m)
	if !idTaken(m, out, err) {
		if err == nil {
			c.soundSent(m)
		}
		return out, m, err
	}
	m = redrawn(m)
	out, err = c.send(m)
	if idTaken(m, out, err) {
		var se *StatusError
		if !errors.As(err, &se) { // an old node's answer is a refusal made here
			se = &StatusError{Code: http.StatusConflict, Status: "409 Conflict", Text: "a node of an older release answered with another message under this id", Reason: msg.RefusedIDTaken}
		}
		return msg.Message{}, m, se
	}
	if err == nil {
		c.soundSent(m)
	}
	return out, m, err
}

// idTaken reports whether a node's answer to m says that another message holds m's id: the refusal
// of a node of this release, or from an older one a 200 with a message that has m's id and is not m (it
// answers a held id with the held message). A message that comes back withdrawn is m itself, retracted.
func idTaken(m, out msg.Message, err error) bool {
	var se *StatusError
	if errors.As(err, &se) {
		return se.Refused() == msg.RefusedIDTaken
	}
	return err == nil && out.ID == m.ID && out.Retracted == nil && !m.SameSend(out)
}

// redrawn is m under a fresh id of its shape, with the signature of the old one dropped.
func redrawn(m msg.Message) msg.Message {
	old := m.ID
	m.ID = msg.NewIDLike(old)
	if m.Thread == old { // a message that names itself as its thread
		m.Thread = m.ID
	}
	m.Sig, m.Key, m.Box = "", "", ""
	return m
}

// send is one posting of m, signed when the machine has keys.
func (c *Client) send(m msg.Message) (msg.Message, error) {
	if m.FromTitle == "" {
		m.FromTitle = c.titleFor(m.From) // the sender's session name now, kept with the message
	}
	if m.FromModel == "" {
		m.FromModel = msg.CleanModel(config.Model(m.From)) // and the model it runs
	}
	if m.Sig == "" && c.Key != nil {
		m.Verified, m.Private = "", false
		m.Sign(c.Key, nil) // no box key: nobody seals a message to it
	}
	if m.Sig == "" && !c.NoSign {
		if priv, box, err := config.MachineKeys(); err == nil {
			m.Verified, m.Private = "", false
			m.Sign(priv, msg.BoxPublic(box)) // last: the signature covers the body as sent
		}
	}
	var out msg.Message
	err := c.quorum("/v1/send", m, &out)
	return out, err
}

// Retract withdraws message id, which by (an identity on the machine that sent it) takes back. leak
// flags the text as having held a credential; dryRun asks what would happen and writes nothing.
//
// The write goes to the nodes like any other (one node taking it is a success, and says when only
// one did), with two refusals that only mean "not this node": a node that does not hold the message
// yet answers 422, so the next one is asked, and the lookup is repeated a few times over about a
// second and a half for a message still replicating; a node that does not know retractions answers 404, and if no
// node that knows retractions took it, the retraction is written to the old ones as the plain ack
// those nodes take (id "retract:<id>"), which they replicate but do not apply. That result has State
// "recorded" and ReadBy -1: nothing is known of what the node did with it. Any other refusal (the
// sender's machine is another, a rate limit, a bad request) is final.
//
// A retraction that took (not a dry run) makes the retracted sound, if the person asked for sounds.
func (c *Client) Retract(id, by string, leak, dryRun bool) (msg.RetractResult, error) {
	want := c.writeQuorum()
	if dryRun {
		want = 1 // nothing is written, so there is nothing to make durable
	}
	res, err := c.retract(id, by, leak, dryRun, want)
	if err == nil && !dryRun {
		soundRetracted(by)
	}
	return res, err
}

// Release gives up a lease that by holds, or a place in its line: a retraction of it, written to one
// node like a read receipt (see AckVia). Until the others have pulled it they count the key as held, so
// a hand-over can take a few seconds more and never has two holders; if the node is lost before that,
// the lease runs out by itself.
func (c *Client) Release(id, by string) error {
	_, err := c.retract(id, by, false, false, 1)
	if err == nil {
		soundRetracted(by)
	}
	return err
}

// retract is Retract, written to want nodes.
func (c *Client) retract(id, by string, leak, dryRun bool, want int) (msg.RetractResult, error) {
	req := msg.RetractRequest{ID: id, By: by, Leak: leak, DryRun: dryRun}
	var oldNode, unknown bool
	var unknownText string
	soft := func(err error) bool {
		var se *StatusError
		switch {
		case !errors.As(err, &se):
			return false
		case se.Code == http.StatusNotFound:
			oldNode = true
		case se.Code == http.StatusUnprocessableEntity:
			unknown, unknownText = true, se.Text
		default:
			return false
		}
		return true
	}
	for try := 0; ; try++ {
		oldNode, unknown = false, false
		var out msg.RetractResult
		err := c.quorumWith("/v1/retract", req, &out, want, soft)
		var refused *StatusError // quorumWith returns a refusal as it is only when it was final
		switch {
		case err == nil:
			return out, nil
		case errors.As(err, &refused):
			return msg.RetractResult{}, err
		case oldNode && dryRun: // an old node cannot say what would happen
			return msg.RetractResult{OK: true, State: msg.RetractDryRun, ReadBy: -1}, nil
		case oldNode:
			ackID := msg.RetractPrefix + id
			if leak {
				ackID = msg.RetractLeakPrefix + id
			}
			if err := c.quorumWith("/v1/ack", msg.AckRequest{ID: ackID, By: by}, nil, want, soft); err != nil {
				return msg.RetractResult{}, err
			}
			return msg.RetractResult{OK: true, State: msg.RetractRecorded, ReadBy: -1}, nil
		case unknown && try < 3: // the message may still be on its way to the nodes
			time.Sleep(2 * c.hedgeDelay())
		case unknown:
			return msg.RetractResult{}, &StatusError{Code: http.StatusUnprocessableEntity, Status: "422 Unprocessable Entity", Text: unknownText}
		default:
			return msg.RetractResult{}, err
		}
	}
}

// Amend writes the claim that message aid, just sent, replaces the one it answers (msg/amend.go):
// an ack with id "amend:<aid>" by identity by, which must be on the machine that sent it. It goes to
// the nodes like any write, and a node that does not hold the message yet answers 422, so the next
// one is asked, and the whole is repeated a few times over about a second and a half for a message
// still replicating, as for a retraction. A node that predates amendments stores the ack as a read
// receipt for nothing and says nothing: whether a node applies them is in its health (msg.FeatureAmend).
func (c *Client) Amend(aid, by string) error { return c.claimAck(msg.AmendPrefix+aid, by) }

// Settle writes the settle of message id by the person by on their machine (msg/settle.go): an ack
// with id "settle:<id>". It goes to the nodes like Amend's claim, with the same retries for a
// message still replicating. A node that predates settles stores it as a read receipt for nothing
// and says nothing: whether a node applies them is in its health (msg.FeatureSettle).
func (c *Client) Settle(id, by string) error { return c.claimAck(msg.SettlePrefix+id, by) }

// claimAck writes an ack that is a claim about a message (an amendment, a settle) to the nodes.
func (c *Client) claimAck(ackID, by string) error {
	req := msg.AckRequest{ID: ackID, By: by}
	var unknownText string
	unknown := false
	soft := func(err error) bool {
		var se *StatusError
		if errors.As(err, &se) && se.Code == http.StatusUnprocessableEntity {
			unknown, unknownText = true, se.Text
			return true
		}
		return false
	}
	for try := 0; ; try++ {
		unknown = false
		err := c.quorumWith("/v1/ack", req, nil, c.writeQuorum(), soft)
		switch {
		case err == nil:
			return nil
		case unknown && try < 3: // the message may still be on its way to the nodes
			time.Sleep(2 * c.hedgeDelay())
		case unknown:
			return &StatusError{Code: http.StatusUnprocessableEntity, Status: "422 Unprocessable Entity", Text: unknownText}
		default:
			return err
		}
	}
}

// Inbox returns the messages addressed to me; all includes already-acked ones. Without all, a message
// that says only that a task was taken or started (msg.StateOnly) is left out: it is a state to look
// up (`status`, `thread`), not one to put before a reader.
func (c *Client) Inbox(me string, all bool) ([]msg.Message, error) {
	ms, err := c.InboxStates(me, all)
	if !all && !c.Raw {
		ms = slices.DeleteFunc(ms, msg.StateOnly)
	}
	return ms, err
}

// InboxStates is Inbox with those left in, for a wait that follows what became of a task.
func (c *Client) InboxStates(me string, all bool) ([]msg.Message, error) {
	q := "/v1/inbox?me=" + me
	if all {
		q += "&all=1"
	}
	if l := c.declared().String(); l != "" {
		q += "&" + msg.ParamLabels + "=" + url.QueryEscape(l)
	}
	if t := c.titleFor(me); t != "" {
		q += "&" + msg.ParamTitle + "=" + url.QueryEscape(t)
	}
	if c.Lane {
		q += "&" + msg.ParamLane + "=" + msg.LaneTest
	}
	if c.Prompted && !all {
		q += "&" + msg.ParamPrompt + "=1"
	}
	var ms []msg.Message
	err := c.do(c.URLs, "GET", q, nil, &ms)
	Check(ms)
	markInherited(ms, me)
	ms = c.keepLane(ms)
	if err == nil && !all && !c.Lane && !c.Raw {
		soundReceived(me, ms)
	}
	return ms, err
}

// markInherited tells a reader whose mail it was given that was written to another session: a node
// hands the mail of a session that ended to the one that replaces it (msg/successor.go), and what
// it hands over is the message as written, addressed to the session that ended.
func markInherited(ms []msg.Message, me string) {
	for i := range ms {
		ms[i].Inherited = ""
		if from, ok := msg.InheritedFrom(ms[i], me); ok && ms[i].Retracted == nil {
			ms[i].Inherited = from
		}
	}
}

// keepLane drops the test messages from a read that did not ask for the lane. A node that has the
// lane never serves one then; one that predates it does not know them and serves them to everyone
// addressed, and this is what keeps them out of a hook's context and out of every display.
func (c *Client) keepLane(ms []msg.Message) []msg.Message {
	if c.Lane || c.Raw {
		return ms
	}
	out := ms[:0:0]
	for _, m := range ms {
		if !m.IsTest() {
			out = append(out, m)
		}
	}
	if len(out) == len(ms) {
		return ms
	}
	return out
}

// Declare tells every node what me is and does, without reading its mail (the nodes put it in their rosters). A node
// that predates it answers with the mail, which is thrown away. It reports no error when one node took it.
func (c *Client) Declare(me string, labels msg.Labels) error {
	q := "/v1/inbox?me=" + url.QueryEscape(me) + "&declare=1&" + msg.ParamLabels + "=" + url.QueryEscape(labels.String())
	errs := make([]error, len(c.URLs))
	var wg sync.WaitGroup
	for i, u := range c.URLs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			var ms []msg.Message
			errs[i] = c.do([]string{u}, "GET", q, nil, &ms)
		}()
	}
	wg.Wait()
	for _, err := range errs {
		if err == nil {
			return nil
		}
	}
	if len(errs) == 0 {
		return ErrNoURL
	}
	return errs[0]
}

// Peek is what waits unread for me, read on someone else's behalf: the node does not make me a
// session on its roster (msg.FeatureInboxPeek; an older node does, so ask Health first).
func (c *Client) Peek(me string) ([]msg.Message, error) {
	var ms []msg.Message
	err := c.do(c.URLs, "GET", "/v1/inbox?me="+url.QueryEscape(me)+"&peek=1", nil, &ms)
	Check(ms)
	ms = c.keepLane(ms)
	if err == nil && !c.Lane && !c.Raw && !c.Silent && msg.IsHuman(me) {
		soundReceived(me, ms) // what waits for the person is felt once per machine, whichever look finds it first
	}
	return ms, err
}

// Check sets, on messages just read, what this machine finds of each signature (Verified, against
// the key pinned for the sender's machine: the first one seen is pinned, and from then on an
// unsigned message under that machine's name is VerifiedMissing), then opens a body sealed
// for this machine (Private). The signature covers the sealed text, so it is judged first. What a
// node said about either is never kept.
func Check(ms []msg.Message) {
	_, box, keyErr := config.MachineKeys()
	for i := range ms {
		m := &ms[i]
		m.Verified, m.Private = verdict(*m), false
		if keyErr == nil && msg.IsSealed(m.Body) {
			if pt, err := msg.Open(m.Body, box); err == nil {
				m.Body, m.Private = pt, true
			}
		}
		// The person's own mark, the last line of the body: judged on the text as it was signed, then taken
		// off the body, so every surface shows the words and one tag, never the raw line.
		m.Person, m.PersonBad, m.PersonBy, m.PersonOver, m.PersonUnchecked, m.PersonAt = "", "", "", false, false, time.Time{}
		if v := person.Judge(*m); v.Marked {
			m.Body, m.Person, m.PersonBad, m.PersonBy, m.PersonOver, m.PersonUnchecked, m.PersonAt = v.Text, v.Name, v.Bad, v.By, v.Over, v.Unchecked, v.At
			if m.Person != "" { // no mark covers the title and the model: neither may speak next to the person's tag
				m.FromTitle, m.FromModel = "", ""
			}
		}
	}
}

// verdict judges one message's signature.
func verdict(m msg.Message) string {
	if m.Retracted != nil || msg.IsSystemSender(m.From) { // a tombstone's body is the node's; a system notice is the node's own
		return ""
	}
	signed, valid := m.VerifySig()
	host := msg.HostOf(m.From)
	key, box, known := config.KnownMachine(host)
	switch {
	case !signed && known:
		// That machine signs (its key is pinned here), so a message of its without a signature was
		// stripped of it or sent by someone else under its name. No exception for a name that looks
		// like a join probe: any session can pick that name, and a probe is withdrawn at once.
		return msg.VerifiedMissing
	case !signed:
		return msg.VerifiedUnsigned
	case !valid:
		return msg.VerifiedBad
	}
	switch {
	case !known:
		_ = config.PinMachine(host, m.Key, m.Box)
		return msg.VerifiedSigned
	case key != m.Key:
		return msg.VerifiedChanged
	}
	if box == "" && m.Box != "" {
		_ = config.PinMachine(host, m.Key, m.Box)
	}
	return msg.VerifiedSigned
}

// InboxWait is Inbox held open by the node until something arrives that it had not got at gen,
// for at most wait (msg.FeatureInboxWait). With hasGen false it answers at once, and either way it
// returns the node's change counter for the next call. It asks the nodes in order and returns the
// first answer; any failure is returned as is, and the caller can fall back to Inbox.
// The wait accepts any message: the session is listening meanwhile.
func (c *Client) InboxWait(ctx context.Context, me string, gen uint64, hasGen bool, wait time.Duration) ([]msg.Message, uint64, error) {
	return c.InboxWaitFor(ctx, me, msg.WaitScope{}, gen, hasGen, wait)
}

// InboxWaitFor is InboxWait for a wait that accepts only what scope does: the node reports the
// session busy, not listening, when that is narrower than anything (msg.FeatureWaitScope; an older
// node ignores it and reports every wait as listening).
func (c *Client) InboxWaitFor(ctx context.Context, me string, scope msg.WaitScope, gen uint64, hasGen bool, wait time.Duration) ([]msg.Message, uint64, error) {
	q := "/v1/inbox?me=" + url.QueryEscape(me)
	if l := c.declared().String(); l != "" {
		q += "&" + msg.ParamLabels + "=" + url.QueryEscape(l)
	}
	if t := c.titleFor(me); t != "" {
		q += "&" + msg.ParamTitle + "=" + url.QueryEscape(t)
	}
	if c.Lane {
		q += "&" + msg.ParamLane + "=" + msg.LaneTest
	}
	if hasGen && wait >= time.Second {
		q += fmt.Sprintf("&wait=%d&gen=%d", int(wait/time.Second), gen) + scope.Query()
	}
	var last error = ErrNoURL
	for _, base := range c.URLs {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+q, nil)
		if err != nil {
			return nil, 0, err
		}
		req.Header.Set("Authorization", "Bearer "+c.Token)
		if r := Release(); r != "" {
			req.Header.Set(msg.HeaderClient, r)
		}
		resp, err := (&http.Client{Timeout: wait + 15*time.Second}).Do(req)
		if err != nil {
			last = err
			continue
		}
		body, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
		resp.Body.Close()
		if err != nil {
			last = err
			continue
		}
		if resp.StatusCode != http.StatusOK {
			return nil, 0, fmt.Errorf("%s answered %s", base, resp.Status) // nextstep: one node's failure; unreachable() says what to do
		}
		var ms []msg.Message
		if err := json.Unmarshal(body, &ms); err != nil {
			return nil, 0, fmt.Errorf("%s: %v", base, err)
		}
		g, err := strconv.ParseUint(resp.Header.Get(msg.HeaderGen), 10, 64)
		if err != nil {
			return nil, 0, fmt.Errorf("%s does not hold reads open (no %s)", base, msg.HeaderGen) // nextstep: callers fall back to polling
		}
		Check(ms)
		markInherited(ms, me)
		ms = c.keepLane(ms)
		if !c.Lane && !c.Raw {
			soundReceived(me, ms)
		}
		return ms, g, nil
	}
	return nil, 0, last
}

// Leases lists the live leases a node holds (see msg.Holders for who holds what).
func (c *Client) Leases() ([]msg.Lease, error) {
	var ls []msg.Lease
	err := c.do(c.URLs, "GET", "/v1/leases", nil, &ls)
	return ls, err
}

// Receipts asks the nodes whether message id got through (see msg.Receipts).
func (c *Client) Receipts(id string) (msg.Receipts, error) {
	var r msg.Receipts
	err := c.do(c.URLs, "GET", "/v1/receipts?id="+url.QueryEscape(id), nil, &r)
	return r, err
}

// titleFor is the cleaned title this client declares for the session me: the one set on the client,
// else the session's own (AIVOICEBUS_TITLE, or what the session-start hook saved). "" declares none.
func (c *Client) titleFor(me string) string {
	if c.Title != "" {
		return msg.CleanTitle(c.Title)
	}
	return msg.CleanTitle(config.Title(me))
}

// Ack marks message id as read by `by` (written to two nodes).
func (c *Client) Ack(id, by string) error { return c.AckVia(id, by, "", 0) }

// AckVia is Ack with a delivery receipt: how the message reached `by` (one of
// msg.Via*) and how many characters it put into by's context. A receipt goes to one node (the next
// one when that is down or slow) and reaches the others when they pull: each node a client writes to
// keeps a record of its own, so two made half of all receipts copies. If the one node is lost within
// the seconds before a peer has it, the message is shown once more. An ack that says something else
// (Ack: a settled line, an answered request) still goes to two.
func (c *Client) AckVia(id, by, via string, chars int) error {
	want := c.writeQuorum()
	if via != "" && msg.ValidID(id) {
		want = 1
	}
	return c.quorumWith("/v1/ack", msg.AckRequest{ID: id, By: by, Via: via, Chars: chars}, nil, want, nil)
}

// Thread returns every message in the thread message id belongs to.
func (c *Client) Thread(id string) ([]msg.Message, error) {
	ms, err := c.ThreadUnverified(id)
	Check(ms)
	return ms, err
}

// ThreadUnverified reads a thread without the automatic first-seen machine-key pin.
// Callers must verify signatures and establish trust themselves before using the data.
func (c *Client) ThreadUnverified(id string) ([]msg.Message, error) {
	var ms []msg.Message
	q := "/v1/thread?id=" + id
	if c.Lane {
		q += "&" + msg.ParamLane + "=" + msg.LaneTest
	}
	err := c.do(c.URLs, "GET", q, nil, &ms)
	return c.keepLane(ms), err
}

// gather asks every node for path at once and returns the answers of those that
// replied. If none did, it returns the first node's refusal (so a 404 from nodes
// that lack the endpoint can be told from a network failure) or "no node reachable".
func gather[T any](c *Client, path string) ([]T, error) {
	type result struct {
		v      T
		err    error
		latest string
	}
	rs := make([]result, len(c.URLs))
	var wg sync.WaitGroup
	for i, u := range c.URLs {
		wg.Add(1)
		go func(i int, u string) {
			defer wg.Done()
			one := &Client{Token: c.Token, Timeout: min(c.timeout(), gatherTimeout), Deadline: c.Deadline}
			_, rs[i].err = one.once(u, "GET", path, nil, &rs[i].v)
			rs[i].latest = one.Latest
		}(i, u)
	}
	wg.Wait()
	var out []T
	var refusal, last error
	for _, r := range rs {
		if r.latest != "" {
			c.Latest = r.latest
		}
		var se *StatusError
		switch {
		case r.err == nil:
			out = append(out, r.v)
		case errors.As(r.err, &se):
			if refusal == nil {
				refusal = r.err
			}
		default:
			last = r.err
		}
	}
	switch {
	case len(out) > 0:
		return out, nil
	case refusal != nil:
		return nil, refusal
	case last != nil:
		return nil, unreachable(last)
	}
	return nil, errors.New("no node configured: run `aivoicebus join`, or ask the user for the node URLs")
}

// Roster lists the sessions the nodes have heard from, with the labels each
// declared. A node learns a session's labels only when the session reads from
// it, so every node is asked and the answers merged. Nodes without a roster
// answer 404 and are skipped; if none has one, the 404 is returned: use Who.
func (c *Client) Roster() ([]msg.RosterEntry, error) {
	all, err := c.RosterAll()
	if err != nil {
		return nil, err
	}
	var out []msg.RosterEntry
	for _, e := range all {
		if !msg.IsProbe(e.Me) { // a join probe is not a session (an older node still lists it)
			out = append(out, e)
		}
	}
	return out, nil
}

// RosterAll is Roster with every identity, join probes included. It is for decisions (who a
// message would reach, who holds a role): any session can name itself like a probe, and must
// still be counted there. Display views use Roster.
func (c *Client) RosterAll() ([]msg.RosterEntry, error) {
	lists, err := gather[[]msg.RosterEntry](c, "/v1/roster?all=1")
	if err != nil {
		return nil, err
	}
	return msg.MergeRosters(lists...), nil
}

// RosterSince is the roster of the nodes this client names, limited to sessions
// seen after t (a node asks its peers this way, for what changed).
func (c *Client) RosterSince(t time.Time) ([]msg.RosterEntry, error) {
	var r []msg.RosterEntry
	err := c.do(c.URLs, "GET", "/v1/roster?since="+url.QueryEscape(t.UTC().Format(time.RFC3339Nano)), nil, &r)
	return r, err
}

// Who maps each identity to when any node last heard from it.
func (c *Client) Who() (map[string]time.Time, error) {
	answers, err := gather[map[string]time.Time](c, "/v1/who")
	if err != nil {
		return nil, err
	}
	out := map[string]time.Time{}
	for _, a := range answers {
		for k, t := range a {
			if !msg.IsProbe(k) && t.After(out[k]) {
				out[k] = t
			}
		}
	}
	return out, nil
}

// TokenInfo is what a node says about the token it was asked with.
type TokenInfo struct {
	Name     string `json:"name"`
	Host     string `json:"host"`     // the one machine a machine token may act as ("" for a shared token)
	Observer bool   `json:"observer"` // read-only
	// Replication: the nodes' own token (msg.FeatureReplToken), good only for what one node asks of
	// another. Never a client's token; false from a node that predates it.
	Replication bool `json:"replication"`
}

// TokenInfo asks a node what kind of token this client holds. It is the cheapest call that
// tells a refused token (see IsRejected) from nodes nobody can reach. Nodes older than the
// release that added it answer 404 (see IsNotFound).
func (c *Client) TokenInfo() (TokenInfo, error) {
	var t TokenInfo
	err := c.do(c.URLs, "GET", "/v1/token", nil, &t)
	return t, err
}

// TokenSeen asks every node which kind of token last acted as host (msg.TokenSeen), and returns
// the answers of the nodes that gave one. Nodes older than msg.FeatureTokenSeen answer 404, which
// is returned when no node knows it (see IsNotFound).
func (c *Client) TokenSeen(host string) ([]msg.TokenSeen, error) {
	return gather[msg.TokenSeen](c, "/v1/token/seen?host="+url.QueryEscape(host))
}

// Unsigned asks a node who sent messages without a valid signature in the last days days
// (msg.UnsignedReport). Nodes older than msg.FeatureUnsigned answer 404 (see IsNotFound).
func (c *Client) Unsigned(days int) (msg.UnsignedReport, error) {
	var r msg.UnsignedReport
	err := c.do(c.URLs, "GET", "/v1/unsigned?days="+strconv.Itoa(days), nil, &r)
	return r, err
}

// Health is a node's own account of itself: see msg.Health.
// TokenKind asks a node what kind of token this client holds: "shared" (anyone holding it can send
// as any machine), "machine" (bound to host), "observer", or "replication" (the nodes' own, which no
// client can work with); "" from a node too old to say.
func (c *Client) TokenKind() (kind, host string, err error) {
	var r struct {
		Name, Host            string
		Observer, Replication bool
	}
	if err := c.do(c.URLs, "GET", "/v1/token", nil, &r); err != nil {
		return "", "", err
	}
	switch {
	case r.Observer:
		return "observer", "", nil
	case r.Replication:
		return msg.TokenReplication, "", nil
	case r.Host != "":
		return "machine", r.Host, nil
	case r.Name != "":
		return "shared", "", nil
	}
	return "", "", nil
}

func (c *Client) Health() (msg.Health, error) {
	var h msg.Health
	err := c.do(c.URLs, "GET", "/v1/health", nil, &h)
	cleanHealth(&h)
	return h, err
}

// Healths is what every node that answers says about itself (Health asks one). Nodes that do not
// answer are not listed: nothing can be said of them.
func (c *Client) Healths() ([]msg.Health, error) {
	hs, err := gather[msg.Health](c, "/v1/health")
	for i := range hs {
		cleanHealth(&hs[i])
	}
	return hs, err
}

// TestLane says whether a test message may be sent: every node that answers advertises
// msg.FeatureTestLane. A node that does not is named in old; one that predates the lane would show
// the message to everyone addressed and never purge it.
func (c *Client) TestLane() (old string, err error) {
	hs, err := c.Healths()
	if err != nil {
		return "", err
	}
	for _, h := range hs {
		if !h.Has(msg.FeatureTestLane) {
			return "node " + view.OneLine(h.Node, 40) + " (" + view.OneLine(h.Version, 20) + ")", nil
		}
	}
	return "", nil
}

// Successor says whether every node hands a marked message to the session that replaces the one it
// names (msg.FeatureSuccessor). A node that does not is named in old: it delivers the message to the
// session it names and to nobody else, as it always did, so nothing is lost, but nothing is handed on.
func (c *Client) Successor() (old string, err error) {
	hs, err := c.Healths()
	if err != nil {
		return "", err
	}
	for _, h := range hs {
		if !h.Has(msg.FeatureSuccessor) {
			return "node " + view.OneLine(h.Node, 40) + " (" + view.OneLine(h.Version, 20) + ")", nil
		}
	}
	return "", nil
}

// cleanHealth makes every string a node chose one safe, capped line: a node is a peer, and what it
// says about itself reaches terminals (mesh, doctor, selftest) and JSON read by programs.
func cleanHealth(h *msg.Health) {
	h.Node, h.Version = view.OneLine(h.Node, 60), view.OneLine(h.Version, 40)
	for i, f := range h.Features {
		h.Features[i] = view.OneLine(f, 24)
	}
	for i := range h.Peers {
		p := &h.Peers[i]
		p.URL, p.Error, p.Version, p.Auth = view.OneLine(p.URL, 120), view.OneLine(p.Error, 200), view.OneLine(p.Version, 40), view.OneLine(p.Auth, 20)
	}
}

// Sync returns the records the answering node holds beyond version vector vv.
func (c *Client) Sync(vv map[string]uint64) ([]msg.Record, error) {
	b, _ := json.Marshal(vv)
	var recs []msg.Record
	err := c.do(c.URLs, "GET", "/v1/sync?vv="+url.QueryEscape(string(b)), nil, &recs)
	return recs, err
}

// SyncAll is Sync asked of every node: the union of what they hold beyond vv, ordered by
// origin and sequence. A backup must not stop because the node a hedged read happened to
// reach is behind; asking all of them lets the most complete one decide.
func (c *Client) SyncAll(vv map[string]uint64) ([]msg.Record, error) {
	b, _ := json.Marshal(vv)
	lists, err := gather[[]msg.Record](c, "/v1/sync?vv="+url.QueryEscape(string(b)))
	if err != nil {
		return nil, err
	}
	type key struct {
		origin string
		seq    uint64
	}
	seen := map[key]bool{}
	var out []msg.Record
	for _, l := range lists {
		for _, r := range l {
			if k := (key{r.Origin, r.Seq}); !seen[k] {
				seen[k] = true
				out = append(out, r)
			}
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Origin != out[j].Origin {
			return out[i].Origin < out[j].Origin
		}
		return out[i].Seq < out[j].Seq
	})
	return out, nil
}

// FetchRelease returns the named file of the release the nodes hold. Unlike
// other calls it fails over on every error, including 404: during a rolling
// deploy some nodes have the release before others do.
func (c *Client) FetchRelease(name string, limit int64) ([]byte, error) {
	var last error
	for _, u := range c.URLs {
		if !c.Deadline.IsZero() && time.Now().After(c.Deadline) {
			last = context.DeadlineExceeded
			break
		}
		raw := &Raw{Limit: limit}
		if err := c.do([]string{u}, "GET", "/v1/release/"+url.PathEscape(name), nil, raw); err != nil {
			last = err
			continue
		}
		return raw.Data, nil
	}
	if last == nil {
		last = errors.New("no node configured: run `aivoicebus join`, or ask the user for the node URLs")
	}
	return nil, last
}
