// Package transcript reads what the bus cost an agent from the agent's own record of the session:
// the transcripts Claude Code keeps. What a command printed says little about that. Its output may
// have gone through `grep`, and with prompt caching the dear part is not the text at all but the
// request it took (the whole context is read again) and waking a session whose cache has run out
// (the whole context is written again).
//
// Only counts leave this package: no text, no command, no path.
package transcript

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// ColdAfter is how long the longest prompt cache lives: a request after a longer pause writes the
// session's whole context again.
const ColdAfter = time.Hour

// Session is what the bus cost one session in the period asked for.
type Session struct {
	ID       string `json:"-"`
	Requests int    `json:"requests"` // to the model, whatever for
	// Bus is the requests that ran aivoicebus (a command or an MCP tool); BusOnly those that did
	// nothing else, so that would not have been made without it. OnlyRead and OnlyWritten are the
	// context tokens those read from the cache and wrote to it.
	Bus         int `json:"bus_requests"`
	BusOnly     int `json:"bus_only_requests"`
	OnlyRead    int `json:"bus_only_cache_read_tokens"`
	OnlyWritten int `json:"bus_only_cache_written_tokens"`
	// CommandChars is what the commands that ran aivoicebus gave back to the model. A command that
	// ran something else too is counted whole, so it is a ceiling; OnlyChars is the part that is
	// the bus's for certain. HookChars is what the bus's hooks added.
	CommandChars int `json:"command_chars"`
	OnlyChars    int `json:"bus_only_command_chars"`
	HookChars    int `json:"hook_chars"`
	// Cold is the requests that came more than ColdAfter after the one before, and ColdWritten the
	// tokens they wrote to the cache. BusWakes is how often a wait on the bus started the session
	// again, BusCold how many of those came that late.
	Cold           int `json:"cold_wakes"`
	ColdWritten    int `json:"cold_wakes_cache_written_tokens"`
	BusWakes       int `json:"bus_wakes"`
	BusCold        int `json:"bus_cold_wakes"`
	BusColdWritten int `json:"bus_cold_wakes_cache_written_tokens"`
}

// Chars is everything the bus put into the session's context.
func (s Session) Chars() int { return s.CommandChars + s.HookChars }

// Add adds o's counts to s.
func (s *Session) Add(o Session) {
	s.Requests += o.Requests
	s.Bus += o.Bus
	s.BusOnly += o.BusOnly
	s.OnlyRead += o.OnlyRead
	s.OnlyWritten += o.OnlyWritten
	s.CommandChars += o.CommandChars
	s.OnlyChars += o.OnlyChars
	s.HookChars += o.HookChars
	s.Cold += o.Cold
	s.ColdWritten += o.ColdWritten
	s.BusWakes += o.BusWakes
	s.BusCold += o.BusCold
	s.BusColdWritten += o.BusColdWritten
}

// Dir is where Claude Code keeps its transcripts, one folder a project.
func Dir() string {
	d := os.Getenv("CLAUDE_CONFIG_DIR")
	if d == "" {
		h, err := os.UserHomeDir()
		if err != nil {
			return ""
		}
		d = filepath.Join(h, ".claude")
	}
	return filepath.Join(d, "projects")
}

// Read is every session under dir that asked the model anything since since. A transcript that
// cannot be read is left out: its session then counts as not measured. Subagents keep transcripts
// of their own, which are not read.
func Read(dir string, since time.Time) []Session {
	files, _ := filepath.Glob(filepath.Join(dir, "*", "*.jsonl"))
	work := make(chan string)
	var mu sync.Mutex
	var wg sync.WaitGroup
	by := map[string]*Session{}
	for range max(1, min(4, runtime.NumCPU()/2)) { // a person's machine, and they are using it
		wg.Add(1)
		go func() {
			defer wg.Done()
			for p := range work {
				s, err := readFile(p, since)
				if err != nil || s.Requests == 0 {
					continue
				}
				mu.Lock()
				if have := by[s.ID]; have != nil {
					have.Add(s)
				} else {
					by[s.ID] = &s
				}
				mu.Unlock()
			}
		}()
	}
	for _, p := range files {
		if fi, err := os.Stat(p); err == nil && fi.Mode().IsRegular() && !fi.ModTime().Before(since) {
			work <- p
		}
	}
	close(work)
	wg.Wait()
	out := make([]Session, 0, len(by))
	for _, s := range by {
		out = append(out, *s)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func readFile(p string, since time.Time) (Session, error) {
	f, err := os.Open(p)
	if err != nil {
		return Session{}, err
	}
	defer f.Close()
	s, err := read(f, since)
	s.ID = strings.TrimSuffix(filepath.Base(p), ".jsonl")
	return s, err
}

// lineMax is the longest record looked at. A longer one is a pasted file or picture.
const lineMax = 32 << 20

// eachLine calls do with every line of r. The slice is only good during the call.
func eachLine(r io.Reader, do func([]byte)) error {
	br := bufio.NewReaderSize(r, 256<<10)
	var long []byte
	skip := false
	for {
		b, err := br.ReadSlice('\n')
		if errors.Is(err, bufio.ErrBufferFull) {
			if skip = skip || len(long)+len(b) > lineMax; !skip {
				long = append(long, b...)
			}
			continue
		}
		switch {
		case skip:
		case len(long) > 0:
			do(append(long, b...))
		case len(b) > 0:
			do(b)
		}
		long, skip = long[:0], false
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
	}
}

// record is the fields of a transcript line that are looked at.
type record struct {
	Type      string    `json:"type"`
	Timestamp time.Time `json:"timestamp"`
	Sidechain bool      `json:"isSidechain"`
	Message   struct {
		ID      string          `json:"id"`
		Content json.RawMessage `json:"content"`
		Usage   *struct {
			Read    int `json:"cache_read_input_tokens"`
			Written int `json:"cache_creation_input_tokens"`
		} `json:"usage"`
	} `json:"message"`
	Attachment struct {
		Type    string          `json:"type"`
		Content json.RawMessage `json:"content"`
		Stdout  string          `json:"stdout"`
	} `json:"attachment"`
}

type block struct {
	Type      string          `json:"type"`
	ID        string          `json:"id"`
	ToolUseID string          `json:"tool_use_id"`
	Name      string          `json:"name"`
	Text      string          `json:"text"`
	Content   json.RawMessage `json:"content"`
	Input     json.RawMessage `json:"input"`
}

// request is one request to the model. Its record comes in several lines, one for each piece of
// the answer, that repeat the usage; those of two requests can be mixed.
type request struct {
	counted       bool // it falls in the period
	read, written int
	bus, other    bool
}

type reader struct {
	since   time.Time
	out     Session
	all     map[string]*request
	last    time.Time       // when the request before was made
	pending map[string]bool // calls that ran the bus and have not come back; true: nothing else in them
	waiting map[string]bool // waits on the bus left running in the background
	user    []byte          // the last line of type user
}

var (
	hasUsage  = []byte(`"usage"`)
	hasUser   = []byte(`"type":"user"`)
	hasBus    = []byte(program)
	hasResult = []byte(`"tool_result"`)
	hookMark  = "[aivoicebus]"
	toolMark  = "mcp__aivoicebus"
	doneMark  = []byte("<task-notification>")
)

func read(r io.Reader, since time.Time) (Session, error) {
	rd := reader{since: since, all: map[string]*request{}, pending: map[string]bool{}, waiting: map[string]bool{}}
	err := eachLine(r, rd.line)
	rd.finish()
	return rd.out, err
}

func (rd *reader) line(l []byte) {
	switch {
	case bytes.Contains(l, hasUsage) && rd.assistant(l):
	case bytes.Contains(l, hasUser):
		rd.result(l)
		rd.user = append(rd.user[:0], l...)
	case bytes.Contains(l, hasBus):
		rd.hook(l)
	}
}

// assistant counts a line of an answer; false when l is not one (the word was in somebody's text).
func (rd *reader) assistant(l []byte) bool {
	var r record
	if json.Unmarshal(l, &r) != nil || r.Type != "assistant" || r.Message.Usage == nil {
		return false
	}
	if r.Sidechain {
		return true
	}
	now := rd.all[r.Message.ID]
	if now == nil {
		now = rd.start(r)
		rd.all[r.Message.ID] = now
	}
	var blocks []block
	if json.Unmarshal(r.Message.Content, &blocks) != nil {
		return true
	}
	for _, b := range blocks {
		if b.Type != "tool_use" {
			continue
		}
		var in struct {
			Command    any  `json:"command"`
			Background bool `json:"run_in_background"`
		}
		_ = json.Unmarshal(b.Input, &in)
		command, _ := in.Command.(string)
		u := usesOf(command)
		if strings.HasPrefix(b.Name, toolMark) {
			u = use{bus: true}
		}
		now.bus = now.bus || u.bus
		now.other = now.other || u.other
		if u.bus && now.counted {
			rd.pending[b.ID] = !u.other
		}
		if u.waits && in.Background {
			rd.waiting[b.ID] = true
		}
	}
	return true
}

// start is the request that r is the first line of.
func (rd *reader) start(r record) *request {
	u := r.Message.Usage
	now := &request{counted: !r.Timestamp.Before(rd.since), read: u.Read, written: u.Written}
	cold := !rd.last.IsZero() && r.Timestamp.Sub(rd.last) > ColdAfter
	rd.last = r.Timestamp
	woken := rd.wokenByBus()
	rd.user = rd.user[:0]
	if !now.counted {
		return now
	}
	rd.out.Requests++
	if cold {
		rd.out.Cold++
		rd.out.ColdWritten += u.Written
	}
	if woken {
		rd.out.BusWakes++
		if cold {
			rd.out.BusCold++
			rd.out.BusColdWritten += u.Written
		}
	}
	return now
}

// finish adds up the requests that ran the bus.
func (rd *reader) finish() {
	for _, n := range rd.all {
		if !n.counted || !n.bus {
			continue
		}
		rd.out.Bus++
		if !n.other {
			rd.out.BusOnly++
			rd.out.OnlyRead += n.read
			rd.out.OnlyWritten += n.written
		}
	}
}

// wokenByBus: what came before this request was word that a wait on the bus had returned.
func (rd *reader) wokenByBus() bool {
	if !bytes.Contains(rd.user, doneMark) {
		return false
	}
	for id := range rd.waiting {
		if bytes.Contains(rd.user, []byte(id)) {
			delete(rd.waiting, id)
			return true
		}
	}
	return false
}

// result counts what the calls that ran the bus gave back.
func (rd *reader) result(l []byte) {
	if len(rd.pending) == 0 || !bytes.Contains(l, hasResult) {
		return
	}
	var r record
	var blocks []block
	if json.Unmarshal(l, &r) != nil || r.Sidechain || json.Unmarshal(r.Message.Content, &blocks) != nil {
		return
	}
	for _, b := range blocks {
		only, ok := rd.pending[b.ToolUseID]
		if b.Type != "tool_result" || !ok {
			continue
		}
		delete(rd.pending, b.ToolUseID)
		n := chars(b.Content)
		rd.out.CommandChars += n
		if only {
			rd.out.OnlyChars += n
		}
	}
}

// hook counts what a hook of the bus put into the context.
func (rd *reader) hook(l []byte) {
	var r record
	if json.Unmarshal(l, &r) != nil || r.Type != "attachment" || r.Sidechain || r.Timestamp.Before(rd.since) ||
		!strings.HasPrefix(r.Attachment.Type, "hook") {
		return
	}
	text := texts(r.Attachment.Content)
	if text == "" {
		text = r.Attachment.Stdout
	}
	if strings.Contains(text, hookMark) {
		rd.out.HookChars += utf8.RuneCountInString(text)
	}
}

func chars(raw json.RawMessage) int { return utf8.RuneCountInString(texts(raw)) }

// texts is the text of a content field: a string, a list of strings, or a list of blocks.
func texts(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var list []json.RawMessage
	if json.Unmarshal(raw, &list) != nil {
		return ""
	}
	var out strings.Builder
	for _, one := range list {
		var b block
		if json.Unmarshal(one, &s) == nil {
			out.WriteString(s)
		} else if json.Unmarshal(one, &b) == nil {
			out.WriteString(b.Text)
		}
	}
	return out.String()
}
