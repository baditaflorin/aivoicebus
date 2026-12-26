package hook

import (
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/baditaflorin/aivoicebus/internal/client"
	"github.com/baditaflorin/aivoicebus/internal/config"
	"github.com/baditaflorin/aivoicebus/internal/msg"
	"github.com/baditaflorin/aivoicebus/internal/outbox"
	"github.com/baditaflorin/aivoicebus/internal/wants"
)

// The watcher: one process a machine that looks at what waits for each session at work, so that no hook has to
// ask a node. A hook starts it when it is not running, and it ends by itself: when the setting is off, when no
// session has worked for watchIdle, or when the program was replaced (the next hook starts the new one).
//
// It only peeks (client.Peek): the nodes do not take it for the session, start no offer of a task and mark
// nothing read, so in shadow nothing changes for anyone. The one thing it writes to a node is the
// acknowledgement of a message a hook really showed.

const (
	watchEvery = 15 * time.Second // how often a session at work is looked at
	watchSlow  = time.Minute      // one whose last sign is older than watchBusy: a long tool call, or a pause
	watchBusy  = 3 * time.Minute
	watchIdle  = time.Hour      // without a sign for this long a session is not looked at
	watchKeep  = 48 * time.Hour // and after this its files go
	peekBudget = 5 * time.Second
)

// startWatcher starts the watcher as a process of its own; a variable so tests start none.
var startWatcher = func() {
	exe, err := os.Executable()
	if err != nil || strings.HasSuffix(exe, ".test") {
		return
	}
	cmd := exec.Command(exe, "hook", "--event", "watch")
	cmd.Dir = "/" // it outlives the session's directory
	cmd.Env = watcherEnv(os.Environ())
	detach(cmd)
	if cmd.Start() == nil {
		_ = cmd.Process.Release()
	}
}

// watcherEnv is env without what is one session's own: the watcher looks for every session of the machine, so
// it goes by the machine's files. The nodes and the token stay when only the environment has them.
func watcherEnv(env []string) []string {
	var out []string
	for _, kv := range env {
		name, _, _ := strings.Cut(kv, "=")
		if strings.HasPrefix(name, "AIVOICEBUS_") {
			file := map[string]string{"AIVOICEBUS_URL": "env", "AIVOICEBUS_TOKEN": "token"}[name]
			if file == "" {
				continue
			}
			if _, err := os.Stat(filepath.Join(config.Dir(), file)); err == nil {
				continue
			}
		}
		out = append(out, kv)
	}
	return out
}

// ensureWatcher starts the watcher unless it runs. One that cannot run is tried once a minute.
func ensureWatcher() {
	if config.LoadDeliver().Mode == config.DeliverOff || watcherAlive() {
		return
	}
	tried := deliverPath("tried")
	if fi, err := os.Stat(tried); err == nil && time.Since(fi.ModTime()) < time.Minute && time.Since(fi.ModTime()) >= 0 {
		return
	}
	if os.WriteFile(tried, nil, 0o600) == nil {
		_ = os.Chtimes(tried, time.Time{}, time.Now())
		startWatcher()
	}
}

// WatcherRuns starts the watcher when it is not running and reports whether it runs within wait.
func WatcherRuns(wait time.Duration) bool {
	ensureWatcher()
	for end := time.Now().Add(wait); !watcherAlive(); time.Sleep(50 * time.Millisecond) {
		if time.Now().After(end) {
			return false
		}
	}
	return true
}

// runWatcher is `aivoicebus hook --event watch`.
func runWatcher() {
	if os.MkdirAll(config.DeliverDir(), 0o700) != nil {
		return
	}
	unlock, ok := config.Lock(deliverPath("watch.lock"), 0)
	if !ok {
		return // one runs
	}
	defer unlock()
	pid := deliverPath("pid")
	if os.WriteFile(pid, []byte(strconv.Itoa(os.Getpid())+"\n"), 0o600) != nil {
		return
	}
	defer os.Remove(pid)
	built := programTime()
	looked := map[string]time.Time{}
	for config.LoadDeliver().Mode != config.DeliverOff && programTime().Equal(built) {
		if !lookOnce(looked, clock()) {
			break
		}
		time.Sleep(watchEvery)
	}
	files, _ := filepath.Glob(deliverPath("*.now"))
	turns, _ := filepath.Glob(deliverPath("*.turn"))
	for _, f := range append(files, turns...) {
		_ = os.Remove(f)
	}
}

// programTime is when the installed program was last replaced.
func programTime() time.Time {
	exe, err := os.Executable()
	if err != nil {
		return time.Time{}
	}
	fi, err := os.Stat(exe)
	if err != nil {
		return time.Time{}
	}
	return fi.ModTime()
}

// lookOnce looks at every session that is due a look, and reports whether any worked within watchIdle. looked
// is when each was last looked at.
func lookOnce(looked map[string]time.Time, now time.Time) (busy bool) {
	files, _ := filepath.Glob(deliverPath("*.json"))
	set := config.LoadDeliver()
	c, err := client.FromEnv()
	if err == nil {
		c.Timeout, c.Warn = peekBudget, io.Discard
	}
	waiting := map[string][2]bool{} // by tool: whether any session has something now, or for the end of its turn
	for _, f := range files {
		id := strings.TrimSuffix(filepath.Base(f), ".json")
		w, ok := loadWork(id)
		if !ok {
			continue
		}
		sign := w.Since
		if fi, err := os.Stat(f); err == nil {
			sign = fi.ModTime()
		}
		if fi, err := os.Stat(w.Transcript); err == nil && fi.ModTime().After(sign) {
			sign = fi.ModTime()
		}
		quiet := now.Sub(sign)
		if quiet > watchKeep {
			for _, ext := range []string{".json", ".now", ".turn", ".lock"} {
				_ = os.Remove(deliverPath(id + ext))
			}
			continue
		}
		if quiet > watchIdle {
			clearDue(id)
			continue
		}
		busy = true
		if every := watchEvery; c != nil {
			if quiet > watchBusy {
				every = watchSlow
			}
			if now.Sub(looked[id]) >= every-time.Second {
				looked[id] = now
				look(c, id, w, set.For(id), clock())
			}
		}
		t := waiting[w.Tool]
		_, nerr := os.Stat(deliverPath(id + ".now"))
		_, terr := os.Stat(deliverPath(id + ".turn"))
		waiting[w.Tool] = [2]bool{t[0] || nerr == nil, t[1] || terr == nil}
	}
	tellTools(waiting)
	return busy
}

// tellTools keeps TOOL.now and TOOL.turn: a tool that does not name the session in its hooks' environment
// (Codex) starts the program when any of its sessions has something waiting.
func tellTools(waiting map[string][2]bool) {
	for tool, has := range waiting {
		for i, ext := range []string{".now", ".turn"} {
			if has[i] {
				_ = os.WriteFile(deliverPath(tool+ext), nil, 0o600)
			} else {
				_ = os.Remove(deliverPath(tool + ext))
			}
		}
	}
}

// look asks a node what waits for session id and writes the lists its hooks read.
func look(c *client.Client, id string, w work, mode string, asked time.Time) {
	ms, err := c.Peek(w.Me)
	if err != nil {
		clearDue(id) // what is on the lists may have been read meanwhile
		return
	}
	for _, m := range ms {
		if s, ok := w.Shown[m.ID]; ok && s.Real { // shown by a hook, which does not wait for a node
			_ = c.AckVia(m.ID, w.Me, msg.ViaHook, s.Chars)
		}
	}
	ms = msg.DropDesired(ms) // the session-start hook compares them (desired.go)
	for _, m := range ms {
		if msg.WantsOf(m).DoneWhen != "" {
			ms, _ = wants.Split(wants.Local(), ms) // one whose condition is met here is settled at the next session start
			break
		}
	}
	unlock, ok := lockWork(id)
	if !ok {
		return
	}
	defer unlock()
	w, ok = loadWork(id) // as it is now: a hook may have run since
	if !ok || w.BusCall.After(asked) || w.At.After(asked) {
		return
	}
	now := clock()
	sent := outbox.SentBy(w.Me)
	s := w.working(now)
	var nowDue, turnDue []dueItem
	for _, m := range ms {
		if w.has(m.ID, mode) {
			continue
		}
		d := dueItem{Waiting: waitingOf(m, w.Me, func(id string) bool { return sent[id] })}
		when, _ := Decide(d.Waiting, s, now)
		atTurn := May(d.Waiting, when, TurnEnd, s, now)
		if when != MomentNow && !atTurn {
			continue
		}
		d.Text = renderDue(m)
		if when == MomentNow {
			nowDue = append(nowDue, d)
		}
		if atTurn {
			turnDue = append(turnDue, d)
		}
	}
	for ext, items := range map[string][]dueItem{".now": nowDue, ".turn": turnDue} {
		if len(items) == 0 {
			_ = os.Remove(deliverPath(id + ext))
		} else {
			writeJSONFile(id+ext, due{At: asked, Items: items})
		}
	}
}
