package sound

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/baditaflorin/aivoicebus/internal/config"
)

// ---- how the last flash went ----

func TestTheLastFlashIsReadFromWhatTheHelperWroteAndNothingElse(t *testing.T) {
	lightSetup(t)
	if _, ok := LightLastFlash(); ok {
		t.Fatal("no flash yet, nothing to read")
	}
	write := func(text string) {
		t.Helper()
		if err := os.MkdirAll(config.Dir(), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(config.Dir(), lightResultFile), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("at=1797331343 result=shown-auto-off level=0.000 auto=1 saturated=1\n")
	o, ok := LightLastFlash()
	if !ok || o.Result != LightShownAuto || o.Level != 0 || o.Auto != 1 || o.Saturated != 1 || o.At.Unix() != 1797331343 || o.Problem() {
		t.Fatalf("%+v %v", o, ok)
	}
	for text, want := range map[string]string{
		"at=1 result=shown level=0.245 auto=1 saturated=0":   "showed",
		"at=1 result=shown-auto-off level=0.000 auto=1":      "with auto-brightness on and ignored the level, so auto-brightness was switched off for the flash and on again",
		"at=1 result=ignored level=0.000 auto=1 saturated=1": "did not show: macOS held the keyboard at 0.000 and took no level with auto-brightness on and with it switched off for the flash",
		"at=1 result=ignored level=0.500 auto=0":             "did not show: macOS held the keyboard at 0.500 and took no level with auto-brightness off",
		"at=1 result=ignored level=0.500":                    "did not show: macOS held the keyboard at 0.500 and took no level",
		"at=1 result=unchecked level=0.100 auto=-1":          "none of its levels changed what the keyboard shows",
	} {
		write(text + "\n")
		o, ok := LightLastFlash()
		if !ok || !strings.Contains(o.Describe(), want) {
			t.Errorf("%q: %q %v, want %q", text, o.Describe(), ok, want)
		}
		if o.Problem() != (o.Result == LightIgnored) {
			t.Errorf("%q: Problem() %v", text, o.Problem())
		}
	}
	// what is not the helper's line is not trusted: no outcome, and never an error for a flash
	for _, text := range []string{
		"", "\n", "garbage", "at=x result=shown", "at=1", "result=shown", "at=-5 result=shown", "at=1 result=exploded",
		"at=1 result=shown level=7", "at=1 result=shown level=high", "at=1 result=shown\nat=2 result=shown", "at=1 result shown",
	} {
		write(text)
		if o, ok := LightLastFlash(); ok {
			t.Errorf("%q was taken as %+v", text, o)
		}
	}
	// a link is not followed: the file is read as a small file or not at all
	if err := os.Remove(filepath.Join(config.Dir(), lightResultFile)); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(t.TempDir(), "elsewhere")
	if err := os.WriteFile(target, []byte("at=1 result=shown level=0 auto=1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(config.Dir(), lightResultFile)); err != nil {
		t.Skip("no symlinks here")
	}
	if o, ok := LightLastFlash(); ok {
		t.Errorf("a symlinked result was read: %+v", o)
	}
}

func TestAFlashIsStartedWithTheResultFileNextToTheLock(t *testing.T) {
	f, _ := lightSetup(t)
	lightOn(t)
	Play(Urgent, Options{})
	got := flashes(f)
	if len(got) != 1 || got[0] != lightArgs("flash") || !strings.Contains(got[0], " --result "+filepath.Join(config.Dir(), lightResultFile)+" ") {
		t.Fatalf("%v", got)
	}
}

func TestLightHeldSaysWhatToExpectOnlyWhenMacOSIsHoldingTheKeyboardOff(t *testing.T) {
	const saturated = "keyboard id=1 builtin=1 level=0.000 auto=1 dimmed=0 suppressed=1 saturated=1 autoctl=1 lid=open"
	for name, c := range map[string]struct {
		line string
		want string // "" for no note
	}{
		"the room too bright for the backlight, auto-brightness on": {saturated, "because the room is bright"},
		"the same on a macOS with no call to switch it":             {strings.Replace(saturated, "autoctl=1", "autoctl=0", 1), "has no call to switch auto-brightness off"},
		"dark at 0 but macOS not holding it":                        {strings.Replace(saturated, "saturated=1", "saturated=0", 1), ""},
		"lit by auto-brightness":                                    {"keyboard id=1 builtin=1 level=0.245 auto=1 dimmed=0 suppressed=0 saturated=0 autoctl=1 lid=open", ""},
		"saturated but auto-brightness off":                         {strings.Replace(saturated, "auto=1", "auto=0", 1), ""},
		"a macOS that does not say saturated, at 0":                 {strings.Replace(saturated, "saturated=1", "saturated=-1", 1), "may ignore"},
		"a macOS that does not say saturated, lit":                  {"keyboard id=1 level=0.4 auto=1 saturated=-1", ""},
		"no line at all":                                            {"", ""},
		"a level that is not a number":                              {"keyboard level=x auto=1 saturated=1", ""},
	} {
		got := LightHeld(c.line)
		if (c.want == "") != (got == "") || !strings.Contains(got, c.want) {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
}

// A flash that cannot show says so: the helper's reason reaches `light test`, which reports an error, not a pass.
func TestATestSaysWhenTheKeyboardTookNoLevel(t *testing.T) {
	f, _ := lightSetup(t)
	f.runOut = "aivoicebus-kblight: the keyboard took no level: macOS held it at 0.000 and ignored a level with auto-brightness on and with it switched off for the flash; nothing showed\n"
	f.runErr = errors.New("exit status 8")
	err := LightTest(Approval)
	if err == nil || !strings.HasPrefix(err.Error(), "the keyboard took no level: macOS held it at 0.000") || strings.Contains(err.Error(), lightHelperName) {
		t.Fatalf("%v", err)
	}
	f.runOut, f.runErr = "flash: shown\n", nil
	if err := LightTest(Approval); err != nil {
		t.Fatalf("a flash that showed is a pass: %v", err)
	}
}

// ---- the real helper against a simulated keyboard ----

// The helper's own safety design (the journal, the guard process, the signals, the way auto-brightness is put back)
// is run for real, as processes, with a pretend keyboard in place of CoreBrightness (testdata/kbsim.h), so none of it
// needs the hardware, and none of it can leave a person's keyboard in a state.

func buildSimHelper(t *testing.T) string {
	t.Helper()
	if runtime.GOOS != "darwin" {
		t.Skip("the helper is built on a Mac")
	}
	if _, err := exec.LookPath("cc"); err != nil || exec.Command("xcode-select", "-p").Run() != nil {
		t.Skip("no developer tools here")
	}
	dir := t.TempDir()
	simSrc, err := os.ReadFile(filepath.Join("testdata", "kbsim.h"))
	if err != nil {
		t.Fatal(err)
	}
	src, out := filepath.Join(dir, "kblight.m"), filepath.Join(dir, "kblight-sim")
	if err := os.WriteFile(src, lightHelperSource, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "kbsim.h"), simSrc, 0o600); err != nil {
		t.Fatal(err)
	}
	if msg, err := exec.Command("cc", "-O2", "-Wall", "-Wextra", "-Werror", "-Wno-unused-parameter", `-DKBLIGHT_BACKEND="kbsim.h"`, "-I", dir,
		"-o", out, src, "-framework", "Foundation", "-framework", "IOKit").CombinedOutput(); err != nil {
		t.Fatalf("kblight.m does not build against the simulated keyboard: %v\n%s", err, msg)
	}
	return out
}

type simKeyboard struct {
	t                       *testing.T
	bin, file, lock, result string
	env                     []string
}

// newSim makes a keyboard that holds level, with auto-brightness on or off, that refuses levels as refuse says (see
// kbsim.h) and goes to autoLevel whenever auto-brightness is switched on.
func newSim(t *testing.T, bin string, level float64, auto, refuse int, autoLevel float64) *simKeyboard {
	t.Helper()
	dir := t.TempDir()
	k := &simKeyboard{t: t, bin: bin, file: filepath.Join(dir, "keyboard"), lock: filepath.Join(dir, "lock"), result: filepath.Join(dir, "result")}
	if err := os.WriteFile(k.file, []byte(fmt.Sprintf("%.6f %d %d %.6f\n", level, auto, refuse, autoLevel)), 0o600); err != nil {
		t.Fatal(err)
	}
	k.env = append(os.Environ(), "KBLIGHT_SIM="+k.file)
	return k
}

func (k *simKeyboard) state() (level float64, auto int) {
	k.t.Helper()
	b, err := os.ReadFile(k.file)
	var refuse int
	var autoLevel float64
	if err != nil {
		k.t.Fatal(err)
	}
	if n, _ := fmt.Sscanf(string(b), "%f %d %d %f", &level, &auto, &refuse, &autoLevel); n != 4 {
		k.t.Fatalf("keyboard file %q", b)
	}
	return level, auto
}

// did is what was done to the keyboard, in order: "set 1.000; auto 0; ...".
func (k *simKeyboard) did() string {
	b, _ := os.ReadFile(k.file + ".log")
	return strings.ReplaceAll(strings.TrimSpace(string(b)), "\n", "; ")
}

func (k *simKeyboard) cmd(extraEnv []string, args ...string) *exec.Cmd {
	c := exec.Command(k.bin, append([]string{"--lock", k.lock, "--result", k.result, "--trace"}, args...)...)
	c.Env = append(append([]string(nil), k.env...), extraEnv...)
	return c
}

// flash runs one flash to its end: what it printed (both streams) and its exit code.
func (k *simKeyboard) flash(extraEnv []string, args ...string) (string, int) {
	k.t.Helper()
	out, err := k.cmd(extraEnv, args...).CombinedOutput()
	return string(out), exitCode(err)
}

func (k *simKeyboard) journal() string {
	b, _ := os.ReadFile(k.lock)
	return strings.TrimSpace(string(b))
}

func (k *simKeyboard) lastResult() string {
	b, _ := os.ReadFile(k.result)
	return strings.TrimSpace(string(b))
}

func (k *simKeyboard) waitFor(what string, within time.Duration, ok func(level float64, auto int) bool) {
	k.t.Helper()
	for end := time.Now().Add(within); ; time.Sleep(20 * time.Millisecond) {
		if l, a := k.state(); ok(l, a) {
			return
		}
		if time.Now().After(end) {
			l, a := k.state()
			k.t.Fatalf("after %v: %s never came (level %.3f, auto-brightness %d; did: %s)", within, what, l, a, k.did())
		}
	}
}

func (k *simKeyboard) wantBack(level float64, auto int) {
	k.t.Helper()
	if l, a := k.state(); l < level-0.001 || l > level+0.001 || a != auto {
		k.t.Fatalf("the keyboard is at %.3f with auto-brightness %d, want %.3f and %d (did: %s)", l, a, level, auto, k.did())
	}
	if j := k.journal(); j != "" {
		k.t.Fatalf("the journal was left behind: %q", j)
	}
}

func TestTheHelperPutsAutoBrightnessBackWhateverHappensToItInAFlashMacOSWouldIgnore(t *testing.T) {
	bin := buildSimHelper(t)
	const (
		takes     = 0 // the keyboard takes every level
		holds     = 1 // macOS holds it and ignores a level while auto-brightness is on
		takesNone = 2 // it takes no level at all
	)
	blink := []string{"1,600"}

	t.Run("a keyboard that takes the level is flashed and auto-brightness is not touched", func(t *testing.T) {
		k := newSim(t, bin, 0.245, 1, takes, 0.245)
		out, code := k.flash(nil, "1,200", "0,100", "1,200")
		if code != 0 || !strings.Contains(out, "flash: shown\n") || strings.Contains(out, "ignored") {
			t.Fatalf("%d %q", code, out)
		}
		if strings.Contains(k.did(), "auto") {
			t.Fatalf("auto-brightness was touched without need: %s", k.did())
		}
		k.wantBack(0.245, 1)
		if r := k.lastResult(); !strings.Contains(r, "result=shown ") || !strings.Contains(r, "level=0.245 auto=1") {
			t.Fatalf("%q", r)
		}
	})

	t.Run("macOS holding the keyboard at 0: auto-brightness is off for the flash and on again after it", func(t *testing.T) {
		k := newSim(t, bin, 0, 1, holds, 0)
		c := k.cmd(nil, blink...)
		var out strings.Builder
		c.Stdout, c.Stderr = &out, &out
		if err := c.Start(); err != nil {
			t.Fatal(err)
		}
		k.waitFor("the flash", 3*time.Second, func(l float64, a int) bool { return l == 1 && a == 0 }) // lit, and auto-brightness off while it is
		if err := c.Wait(); err != nil {
			t.Fatalf("%v\n%s", err, out.String())
		}
		for _, want := range []string{"macOS ignored it", "auto-brightness off for the flash", "flash: shown, with auto-brightness switched off for it and put back"} {
			if !strings.Contains(out.String(), want) {
				t.Errorf("no %q in %q", want, out.String())
			}
		}
		if got := k.did(); got != "set 1.000; auto 0; set 1.000; set 0.000; auto 1" {
			t.Fatalf("did: %s", got)
		}
		k.wantBack(0, 1)
		if r := k.lastResult(); !strings.Contains(r, "result=shown-auto-off ") || !strings.Contains(r, "saturated=1") {
			t.Fatalf("%q", r)
		}
	})

	t.Run("a ramped pattern takes the same way", func(t *testing.T) {
		k := newSim(t, bin, 0, 1, holds, 0)
		_, code := k.flash(nil, "1,100,450", "0,0,450")
		if code != 0 {
			t.Fatal(code)
		}
		k.wantBack(0, 1)
	})

	t.Run("a flash with a machine's letter at the helper's limits is flashed whole while macOS holds the keyboard", func(t *testing.T) {
		// the fallback adds a few tens of milliseconds, once, to a flash the helper already limits to 16 items and
		// 3 s: the watchdog (4.5 s) must not cut the longest signed flash short
		slowest := LightPattern{Name: "slow", Args: []string{"1,0,450", "0,0,450", "1,0,450", "0,0,450"}}
		many := LightPattern{Name: "many", Args: []string{"1,50", "0,50", "1,50", "0,50", "1,50", "0,50", "1,50", "0,50"}}
		for _, c := range []struct {
			p      LightPattern
			letter string
			items  int
		}{{slowest, "j", 12}, {many, "h", 16}} {
			signed, ok := c.p.Sign(c.letter)
			if !ok || len(signed.Args) != c.items {
				t.Fatalf("%s + %s: %v, %d items", c.p.Name, c.letter, ok, len(signed.Args))
			}
			want, _ := argsMS(signed.Args)
			k := newSim(t, bin, 0, 1, holds, 0)
			begun := time.Now()
			out, code := k.flash(nil, signed.Args...)
			if code != 0 || !strings.Contains(out, "flash: shown, with auto-brightness switched off for it and put back") {
				t.Fatalf("%s + %s: %d %q", c.p.Name, c.letter, code, out)
			}
			if took := time.Since(begun); took < time.Duration(want-100)*time.Millisecond || took > 4*time.Second {
				t.Fatalf("%s + %s: %v for a %d ms flash", c.p.Name, c.letter, took, want)
			}
			lit := 0 // every lit item of the flash, the letter's last among them, reached the keyboard
			for _, a := range signed.Args {
				if strings.HasPrefix(a, "1,") {
					lit++
				}
			}
			did := k.did()
			if strings.Count(did, "auto 0") != 1 || !strings.HasSuffix(did, "set 0.000; auto 1") || strings.Count(did, "set 1.000") < lit || !strings.Contains(did, "auto 0; set ") {
				t.Fatalf("%s + %s (%d lit): %s", c.p.Name, c.letter, lit, did)
			}
			k.wantBack(0, 1)
		}
	})

	t.Run("a keyboard that takes no level is a flash that cannot show: said, and everything put back", func(t *testing.T) {
		k := newSim(t, bin, 0, 1, takesNone, 0)
		out, code := k.flash(nil, blink...)
		if code != 8 || !strings.Contains(out, "aivoicebus-kblight: the keyboard took no level: macOS held it at 0.000 and ignored a level with auto-brightness on and with it switched off for the flash; nothing showed") {
			t.Fatalf("%d %q", code, out)
		}
		if got := k.did(); !strings.HasSuffix(got, "auto 1") || strings.Count(got, "auto 0") != 1 {
			t.Fatalf("auto-brightness was switched off once and on again: %s", got)
		}
		k.wantBack(0, 1)
		if r := k.lastResult(); !strings.Contains(r, "result=ignored ") {
			t.Fatalf("%q", r)
		}
	})

	t.Run("no call to switch auto-brightness: said, and nothing else touched", func(t *testing.T) {
		k := newSim(t, bin, 0, 1, holds, 0)
		out, code := k.flash([]string{"KBLIGHT_SIM_NOAUTO=1"}, blink...)
		if code != 8 || !strings.Contains(out, "with auto-brightness on, and it could not be switched off for the flash; nothing showed") {
			t.Fatalf("%d %q", code, out)
		}
		if strings.Contains(k.did(), "auto") {
			t.Fatalf("%s", k.did())
		}
		k.wantBack(0, 1)
	})

	t.Run("auto-brightness already off and no level taken: it is not switched on or off", func(t *testing.T) {
		k := newSim(t, bin, 0.3, 0, takesNone, 0.3)
		out, code := k.flash(nil, blink...)
		if code != 8 || !strings.Contains(out, "macOS held it at 0.300 and ignored a level with auto-brightness off; nothing showed") {
			t.Fatalf("%d %q", code, out)
		}
		if strings.Contains(k.did(), "auto") {
			t.Fatalf("%s", k.did())
		}
		k.wantBack(0.3, 0)
	})

	t.Run("a signal while auto-brightness is off puts it back", func(t *testing.T) {
		for _, sig := range []syscall.Signal{syscall.SIGTERM, syscall.SIGINT, syscall.SIGHUP} {
			k := newSim(t, bin, 0, 1, holds, 0)
			c := k.cmd(nil, "1,900")
			if err := c.Start(); err != nil {
				t.Fatal(err)
			}
			k.waitFor("the flash", 3*time.Second, func(l float64, a int) bool { return l == 1 && a == 0 })
			if err := c.Process.Signal(sig); err != nil {
				t.Fatal(err)
			}
			err := c.Wait()
			if got := exitCode(err); got != 128+int(sig) {
				t.Errorf("%v: exit %d, want %d", sig, got, 128+int(sig))
			}
			k.wantBack(0, 1)
		}
	})

	t.Run("the helper killed right after it switched auto-brightness off: the guard process puts it back", func(t *testing.T) {
		k := newSim(t, bin, 0, 1, holds, 0)
		out, code := k.flash([]string{"KBLIGHT_SIM_KILL=autooff"}, blink...)
		if code != -1 {
			t.Fatalf("the helper was meant to be killed: %d %q", code, out)
		}
		k.waitFor("the guard to put it back", 3*time.Second, func(l float64, a int) bool { return l == 0 && a == 1 })
		for end := time.Now().Add(2 * time.Second); k.journal() != "" && time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		}
		k.wantBack(0, 1)
	})

	t.Run("the helper and its guard killed: the journal says auto-brightness is off, and the next flash switches it on", func(t *testing.T) {
		k := newSim(t, bin, 0, 1, holds, 0)
		if _, code := k.flash([]string{"KBLIGHT_SIM_KILL=autooff-all"}, blink...); code != -1 {
			t.Fatalf("exit %d", code)
		}
		time.Sleep(300 * time.Millisecond) // a guard that was still alive would have acted by now
		if l, a := k.state(); a != 0 || l != 0 {
			t.Fatalf("nothing was left to put it back, so it stays as the flash left it: %.3f %d", l, a)
		}
		if j := k.journal(); j != "0.000000000 0.000000000 1" {
			t.Fatalf("the journal says auto-brightness is off: %q", j)
		}
		out, code := k.flash(nil, "1,200")
		if code != 0 || !strings.Contains(out, "repaired a killed flash: auto-brightness was left off, switched on again") {
			t.Fatalf("%d %q", code, out)
		}
		k.wantBack(0, 1)
	})

	t.Run("a killed flash left the level up and auto-brightness off: the next flash puts both back", func(t *testing.T) {
		k := newSim(t, bin, 1, 0, holds, 0)
		if err := os.WriteFile(k.lock, []byte("0.000000000 1.000000000 1\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		out, code := k.flash(nil, "1,200")
		if code != 0 || !strings.Contains(out, "repaired a killed flash: auto-brightness was left off, switched on again") || !strings.HasPrefix(k.did(), "set 0.000; auto 1") {
			t.Fatalf("%d %q (did: %s)", code, out, k.did())
		}
		k.wantBack(0, 1)
	})

	t.Run("a killed flash left auto-brightness off but the person changed the level since: only auto-brightness goes back", func(t *testing.T) {
		k := newSim(t, bin, 0.7, 0, takes, 0.2)
		if err := os.WriteFile(k.lock, []byte("0.000000000 1.000000000 1\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		out, code := k.flash(nil, "1,200")
		if code != 0 || !strings.Contains(out, "repaired a killed flash: auto-brightness was left off") || strings.HasPrefix(k.did(), "set 0.000") {
			t.Fatalf("%d %q (did: %s)", code, out, k.did())
		}
		k.wantBack(0.2, 1) // with auto-brightness on again the level is the system's
	})

	t.Run("a hung helper is killed by the guard process, which puts auto-brightness back", func(t *testing.T) {
		if testing.Short() {
			t.Skip("waits for the guard's six seconds")
		}
		k := newSim(t, bin, 0, 1, holds, 0)
		began := time.Now()
		_, code := k.flash([]string{"KBLIGHT_SIM_HANG=autooff"}, blink...)
		if code != -1 {
			t.Fatalf("exit %d", code)
		}
		k.waitFor("the guard to put it back", 4*time.Second, func(l float64, a int) bool { return l == 0 && a == 1 })
		if took := time.Since(began); took > 9*time.Second {
			t.Fatalf("a helper that hangs was dealt with after %v", took)
		}
		for end := time.Now().Add(2 * time.Second); k.journal() != "" && time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		}
		k.wantBack(0, 1)
	})

	t.Run("a journal an earlier release left (two words) still puts the level back", func(t *testing.T) {
		k := newSim(t, bin, 1, 1, takes, 0)
		if err := os.WriteFile(k.lock, []byte("0.000000000 1.000000000\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		out, code := k.flash(nil, "1,200")
		if code != 0 || !strings.Contains(out, "repaired a killed flash: the keyboard was left at 1.000, back to 0.000") {
			t.Fatalf("%d %q", code, out)
		}
		k.wantBack(0, 1)
	})

	t.Run("a journal for a keyboard the person has changed since is not repaired", func(t *testing.T) {
		k := newSim(t, bin, 0.6, 1, takes, 0.6)
		if err := os.WriteFile(k.lock, []byte("0.000000000 1.000000000 0\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		out, code := k.flash(nil, "1,200")
		if code != 0 || strings.Contains(out, "repaired") {
			t.Fatalf("%d %q", code, out)
		}
		k.wantBack(0.6, 1) // what the person set is theirs
	})

	t.Run("a journal that says auto-brightness was switched off, when it is on, changes nothing", func(t *testing.T) {
		k := newSim(t, bin, 0.245, 1, takes, 0.245)
		if err := os.WriteFile(k.lock, []byte("0.100000000 0.900000000 1\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		out, code := k.flash(nil, "1,100")
		if code != 0 || strings.Contains(out, "repaired") || strings.Contains(k.did(), "auto") {
			t.Fatalf("%d %q (did: %s)", code, out, k.did())
		}
		k.wantBack(0.245, 1)
	})

	t.Run("a closed lid refuses before anything is touched", func(t *testing.T) {
		k := newSim(t, bin, 0, 1, holds, 0)
		if out, code := k.flash([]string{"KBLIGHT_SIM_LID=1"}, blink...); code != 5 || !strings.Contains(out, "the lid is closed") {
			t.Fatalf("%d %q", code, out)
		}
		if got := k.did(); got != "" {
			t.Fatalf("%s", got)
		}
		k.wantBack(0, 1)
	})

	t.Run("a probe says what macOS holds and changes nothing", func(t *testing.T) {
		k := newSim(t, bin, 0, 1, holds, 0)
		c := exec.Command(bin, "--probe")
		c.Env = k.env
		out, err := c.CombinedOutput()
		line := strings.TrimSpace(string(out))
		if err != nil || line != "keyboard id=1 builtin=1 level=0.000 auto=1 dimmed=0 suppressed=1 saturated=1 autoctl=1 lid=open" {
			t.Fatalf("%v %q", err, line)
		}
		if note := LightHeld(line); !strings.Contains(note, "the room is bright") {
			t.Fatalf("what the Go side makes of it: %q", note)
		}
		c = exec.Command(bin, "--probe")
		c.Env = append(append([]string(nil), k.env...), "KBLIGHT_SIM_NOAUTO=1")
		if out, _ := c.CombinedOutput(); !strings.Contains(string(out), "autoctl=0") {
			t.Fatalf("%q", out)
		}
		if got := k.did(); got != "" {
			t.Fatalf("a probe changed something: %s", got)
		}
	})
}
