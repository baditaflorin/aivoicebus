package sound

// The keyboard light is another output of the same events the trackpad taps for (`aivoicebus light`): when
// something needs the person, the backlight of the Mac's keyboard flashes, so it is seen from across a desk and
// with the Mac muted and the trackpad out of reach of the hand. It is off until the person turns it on, and it is
// asked for wherever Play is, so a session's read and the listener light it without knowing about it.
//
// By default only what needs the person flashes (approval, escalated, stuck, urgent); a person can give any event a
// pattern or silence one (`light set`). The brightness is reached through a private macOS framework that a static Go
// binary cannot call, so a second small helper (helper/kblight.m, embedded here, built once on the Mac like the
// trackpad's) is run for each flash. It changes the brightness and nothing else, always puts it back exactly as it
// found it (even when killed: see the helper's header for how), and never runs more than a few seconds. Playing
// never fails the caller: a Mac with no backlit keyboard, a macOS that changed the private API or no helper makes a
// flash silently not happen; `light test` and `light` say what is wrong.

import (
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/baditaflorin/aivoicebus/internal/config"
)

const (
	lightFile     = "light"            // the settings, in the config directory
	lightStamp    = "light-last"       // when each event last flashed, for the gap between flashes of one event
	lightLockFile = "light.lock"       // the helper's lock and journal (it keeps two flashes from running at once)
	lightEnv      = "AIVOICEBUS_LIGHT" // 0/off or 1/on for this process, over the saved setting

	// LightGap is the least time between two flashes of one event, across every process of this Mac: a burst of
	// urgent mail is one flash, not a strobe. A flash lasts up to two seconds, so this leaves a pause after it.
	LightGap = 5 * time.Second
)

// LightPattern is a short run of brightness changes. Args are the helper's items, AMOUNT,HOLD_MS[,RAMP_MS] (see
// helper/kblight.m): go to AMOUNT (0 is the level the keyboard has, 1 is as far from it as it can go, up from a dim
// keyboard and down from a bright one so the change always shows) over RAMP_MS, then stay HOLD_MS. The keyboard is
// put back at the end, so a pattern never ends with an item that does.
type LightPattern struct {
	Name string
	Desc string
	Args []string
}

// MaxLightMS bounds a pattern's length, a bit over two seconds: a flash is a signal, not a show.
const MaxLightMS = 2200

var lightPresets = []LightPattern{
	{"blink", "one short flash", []string{"1,250"}},
	{"twice", "two quick flashes", []string{"1,140", "0,120", "1,140"}},
	{"flash", "three quick flashes", []string{"1,130", "0,110", "1,130", "0,110", "1,130"}},
	{"swell", "one slow rise and fall", []string{"1,100,450", "0,0,450"}},
	{"breathe", "two slow rises and falls", []string{"1,0,450", "0,0,450", "1,0,450", "0,0,450"}},
}

// What flashes when the person chose nothing: what needs them, and nothing else (the other events have no entry,
// which is off). The sharp patterns are for what is wrong now (an urgent message, a task nobody took), the slow
// ones for what waits for them (an approval, a stuck agent).
var lightDefaults = map[Event]string{
	Approval: "breathe", Escalated: "twice", Stuck: "swell", Urgent: "flash",
}

// LightPresets lists the patterns a light setting can name.
func LightPresets() []LightPattern { return append([]LightPattern(nil), lightPresets...) }

// LightSettings is what the person chose, saved in ~/.config/aivoicebus/light.
type LightSettings struct {
	On       bool             `json:"on"`
	Patterns map[Event]string `json:"patterns,omitempty"` // per event: a pattern's name, Off or Default
	// NoSign turns off the signature: the machine's letter in Morse after a flash (light_sign.go). Off by its zero
	// value being "signed", so a file written before signatures existed gets them.
	NoSign bool `json:"no_signature,omitempty"`
	// Letters are the letters the person gave machines in place of the first letter of their names.
	Letters map[string]string `json:"letters,omitempty"`
}

// Name is the pattern chosen for e, Default when none was (the setting as typed).
func (s LightSettings) Name(e Event) string {
	if n := s.Patterns[e]; n != "" {
		return n
	}
	return Default
}

// LightRefusal says why e never flashes the keyboard, "" for an event the person may give a pattern. `local` is what
// sessions of one Mac write to each other: the taps keep it to a faint tick at a third of the level, but a flash has
// no faint, and busy agents would make the keyboard blink all day for nothing the person has to act on.
func LightRefusal(e Event) string {
	if e == Local {
		return "`local` is sessions of this Mac writing to each other: the taps make it a faint tick, a keyboard flash has no faint and would blink all day"
	}
	return ""
}

// ResolveLight turns a setting into the pattern to flash: Default is e's own (none for an event that does not
// flash unless asked: that is errSilent), a name is looked up (case does not matter). Off is errSilent, and so is
// every setting of an event LightRefusal refuses, a settings file edited by hand included.
func ResolveLight(name string, e Event) (LightPattern, error) {
	if LightRefusal(e) != "" {
		return LightPattern{}, errSilent
	}
	switch name = strings.ToLower(strings.TrimSpace(name)); name {
	case Off:
		return LightPattern{}, errSilent
	case "", Default:
		if name = lightDefaults[e]; name == "" {
			return LightPattern{}, errSilent
		}
	}
	for _, p := range lightPresets {
		if p.Name == name {
			return p, nil
		}
	}
	names := make([]string, len(lightPresets))
	for i, p := range lightPresets {
		names[i] = p.Name
	}
	sort.Strings(names)
	return LightPattern{}, fmt.Errorf("no light pattern named %q (%s, or off)", name, strings.Join(names, ", "))
}

// DescribeLight is what e does under s: name is the pattern it flashes (a default is named too), or Off, and desc
// says what that looks like, "" for Off. err says why a setting flashes nothing (a pattern that is not there).
func DescribeLight(s LightSettings, e Event) (name, desc string, err error) {
	name = s.Name(e)
	p, err := ResolveLight(name, e)
	if errors.Is(err, errSilent) {
		return Off, "", nil
	}
	if err != nil {
		return name, "", err
	}
	return p.Name, p.Desc, nil
}

// LightDefault is the pattern e flashes when the person chose none: "" when it does not flash.
func LightDefault(e Event) string { return lightDefaults[e] }

// LightLoad reads the saved settings; anything missing, unreadable or malformed means off.
func LightLoad() LightSettings {
	var s LightSettings
	if d := config.Dir(); d != "" {
		if text, err := config.ReadSmall(filepath.Join(d, lightFile)); err == nil && json.Unmarshal([]byte(strings.TrimSpace(text)), &s) != nil {
			s = LightSettings{}
		}
	}
	return s
}

// LightUpdate changes the saved settings under the config directory's lock. edit may refuse the change.
func LightUpdate(edit func(*LightSettings) error) error {
	return config.UpdateSmall(lightFile, func(old string) (string, error) {
		var s LightSettings
		if strings.TrimSpace(old) != "" && json.Unmarshal([]byte(strings.TrimSpace(old)), &s) != nil {
			s = LightSettings{} // a malformed file is replaced, as LightLoad reads it as off
		}
		if err := edit(&s); err != nil {
			return "", err
		}
		b, err := json.Marshal(s)
		if err != nil {
			return "", err
		}
		return string(b) + "\n", nil
	})
}

// LightEnabled reports whether the light is on for this process: AIVOICEBUS_LIGHT when it says so, else the saved
// setting. A machine nobody turned it on for (a node, a worker, CI) stays dark.
func LightEnabled() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(lightEnv))) {
	case "0", "off", "false", "no":
		return false
	case "1", "on", "true", "yes":
		return true
	}
	return LightLoad().On
}

// Active reports whether any output of the events is on, the trackpad's taps or the keyboard light: what a process
// that only looks for mail to announce (a session's read, the listener) asks before it bothers the mesh.
func Active() bool { return Enabled() || LightEnabled() }

// LightSupported says whether the keyboard light can be flashed on this system.
func LightSupported() error {
	if goos != "darwin" {
		return fmt.Errorf("the keyboard backlight can be flashed on macOS only (this is %s)", goos)
	}
	return nil
}

// Seams for tests: how the Objective-C helper is built.
var compileObjC = func(src, out string) ([]byte, error) {
	return exec.Command("cc", "-O2", "-o", out, src, "-framework", "Foundation", "-framework", "IOKit").CombinedOutput()
}

var (
	lightMu     sync.Mutex
	lightPlayed = map[Event]time.Time{}
)

// lightClaim says whether e may flash now: not when it flashed less than LightGap ago, in this process or in any
// other of this Mac (a small file keeps the times, under the config directory's lock). A file that cannot be
// kept leaves the gap to this process alone.
func lightClaim(e Event) bool {
	t := now()
	lightMu.Lock()
	if last, ok := lightPlayed[e]; ok && t.Sub(last) >= 0 && t.Sub(last) < LightGap {
		lightMu.Unlock()
		return false
	}
	lightPlayed[e] = t
	lightMu.Unlock()
	allowed := true
	_ = config.UpdateSmall(lightStamp, func(old string) (string, error) {
		times := map[string]int64{}
		_ = json.Unmarshal([]byte(strings.TrimSpace(old)), &times) // a malformed file is a fresh one
		ms := t.UnixMilli()
		if last, ok := times[string(e)]; ok && ms >= last && ms-last < LightGap.Milliseconds() {
			allowed = false
			return old, nil
		}
		times[string(e)] = ms
		b, err := json.Marshal(times)
		return string(b) + "\n", err
	})
	return allowed
}

// playLight flashes the keyboard for e when the light is on for it, followed by the letter of the machine the
// message came from ("" for none) when signatures are on. Play has already looked at quiet hours and the Focus. It
// never reports a problem: see LightTest.
func playLight(e Event, machine string) {
	st := LightLoad()
	p, err := ResolveLight(st.Name(e), e)
	if err != nil || !lightClaim(e) {
		return
	}
	if cmd, err := lightCommand(signedFor(st, p, machine)); err == nil {
		_ = start(cmd)
	}
}

// LightTest flashes the pattern the person chose for e now, whether or not the light is on and whatever the hour,
// and waits for it to end. The error says what is missing: no helper, no backlit keyboard, a pattern that is gone.
func LightTest(e Event) error { return LightTestFrom(e, "") }

// LightTestFrom is LightTest as it would flash for a message of e from machine: with the machine's letter after the
// pattern when signatures are on ("" is a message that is no machine's).
func LightTestFrom(e Event, machine string) error {
	st := LightLoad()
	p, err := ResolveLight(st.Name(e), e)
	if err != nil {
		return err
	}
	return LightTestPattern(signedFor(st, p, machine))
}

// LightTestPattern flashes p now and waits for it to end.
func LightTestPattern(p LightPattern) error {
	cmd, err := lightCommand(p)
	if err != nil {
		return err
	}
	out, err := run(cmd)
	if err == nil {
		return nil
	}
	if msg := strings.TrimSpace(string(out)); msg != "" {
		return errors.New(strings.TrimPrefix(msg, lightHelperName+": "))
	}
	return fmt.Errorf("the keyboard light helper failed: %v", err)
}

// lightCommand is the helper's command line for p, or the reason there is none.
func lightCommand(p LightPattern) (*exec.Cmd, error) {
	if err := LightSupported(); err != nil {
		return nil, err
	}
	path, err := lightHelperReady()
	if err != nil {
		return nil, err
	}
	d := config.Dir()
	if d == "" {
		return nil, errors.New("no home directory to keep the light's lock in")
	}
	if err := os.MkdirAll(d, 0o700); err != nil {
		return nil, err
	}
	return exec.Command(path, append([]string{"--lock", filepath.Join(d, lightLockFile)}, p.Args...)...), nil
}

// ---- the helper ----

//go:embed helper/kblight.m
var lightHelperSource []byte

const lightHelperName = "aivoicebus-kblight"

// lightHelperPath is where the helper for this release lives: the name carries a hash of its source, so a release
// with a changed helper builds its own and never runs an old one.
func lightHelperPath() string {
	d := config.Dir()
	if d == "" {
		return ""
	}
	sum := sha256.Sum256(lightHelperSource)
	return filepath.Join(d, "bin", lightHelperName+"-"+hex.EncodeToString(sum[:4]))
}

// lightHelperReady returns the helper's path when it is built and is the person's own, not writable by others.
func lightHelperReady() (string, error) {
	p := lightHelperPath()
	if p == "" {
		return "", errors.New("no home directory to keep the helper in")
	}
	fi, err := os.Lstat(p)
	switch {
	case err != nil:
		return "", errors.New("the keyboard light helper is not built yet: run `aivoicebus light on`")
	case !fi.Mode().IsRegular() || fi.Mode().Perm()&0o022 != 0 || fi.Mode().Perm()&0o100 == 0:
		return "", fmt.Errorf("%s is not a private executable file; remove it and run `aivoicebus light on`", p)
	}
	return p, nil
}

// LightSetup builds the helper from its embedded source unless this release's is there, and says which. It needs
// the Mac's developer tools once, as the trackpad's does; nothing is downloaded.
func LightSetup() (path string, built bool, err error) {
	if err := LightSupported(); err != nil {
		return "", false, err
	}
	if p, err := lightHelperReady(); err == nil {
		return p, false, nil
	}
	target := lightHelperPath()
	if target == "" {
		return "", false, errors.New("no home directory to keep the helper in")
	}
	if haveTools() != nil {
		return "", false, errors.New("building the keyboard light helper needs the Mac's developer tools (Xcode, or run `xcode-select --install`); nothing else is needed")
	}
	dir := filepath.Dir(target)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", false, err
	}
	src, err := os.CreateTemp(dir, ".kblight-*.m")
	if err != nil {
		return "", false, err
	}
	defer os.Remove(src.Name())
	if _, err := src.Write(lightHelperSource); err != nil {
		src.Close()
		return "", false, err
	}
	if err := src.Close(); err != nil {
		return "", false, err
	}
	tmp := target + ".build"
	defer os.Remove(tmp)
	if out, err := compileObjC(src.Name(), tmp); err != nil {
		return "", false, fmt.Errorf("the compiler failed: %s", strings.TrimSpace(string(out)))
	}
	if err := os.Chmod(tmp, 0o700); err != nil {
		return "", false, err
	}
	if err := os.Rename(tmp, target); err != nil {
		return "", false, err
	}
	if old, _ := filepath.Glob(filepath.Join(dir, lightHelperName+"-*")); len(old) > 0 { // helpers of earlier releases
		for _, o := range old {
			if o != target {
				_ = os.Remove(o)
			}
		}
	}
	return target, true, nil
}

// LightProbe asks the helper which keyboard it finds and how it is, without flashing it: "" and an error saying why
// there is nothing to flash (no backlit keyboard, a closed lid, a private API that changed).
func LightProbe() (string, error) {
	if err := LightSupported(); err != nil {
		return "", err
	}
	path, err := lightHelperReady()
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second) // a helper that hangs must not hold a command
	defer cancel()
	out, err := run(exec.CommandContext(ctx, path, "--probe"))
	msg := strings.TrimSpace(string(out))
	if err != nil {
		if msg == "" {
			msg = "the keyboard light helper failed: " + err.Error()
		}
		return "", errors.New(strings.TrimPrefix(msg, lightHelperName+": "))
	}
	return msg, nil
}
