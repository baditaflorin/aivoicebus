package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

// scripts/ship.sh is driven against a throwaway repository in which every script it calls is a
// stand-in that records the call, and ssh, curl, gh and docker are stand-ins too: what is tested is
// its order, its refusals, where it stops and what it does not do twice.

const shipNodes = "a:ssh-a:10.0.0.1\nb:ssh-b:10.0.0.2\n"

var shipStubs = map[string]string{
	"scripts/release-prepare.sh": `echo prepare >>"$CALLS"
d=$FIX/prepared/dist/release; mkdir -p "$d"
for t in darwin-arm64 darwin-amd64 linux-amd64 linux-arm64; do "$FIX/mkbin" "$d/aivoicebus-$t" "$SHIP_VER" "${1:0:9}"; done
(cd "$d" && if command -v sha256sum >/dev/null; then sha256sum aivoicebus-*; else shasum -a 256 aivoicebus-*; fi >SHA256SUMS)
echo pass >"$d/compat-pass.txt"; echo pass >"$d/compat-on-pass.txt"
echo "PREPARED $d"
`,
	"scripts/release.sh": `echo "release $1" >>"$CALLS"
cd "$(dirname "$0")/.."
case "$1" in
  stamp) echo "$(tr -d '[:space:]' <VERSION) $(git rev-parse HEAD)" ;;
  sign) echo "$AIVOICEBUS_SIGNING_KEY" >"$FIX/signed-with"; printf '{"version": "%s"}\n' "$(cat VERSION)" >"$2/manifest.json"; echo sig >"$2/manifest.sig" ;;
  github) [ -s "$NOTES" ] && mkdir -p "$FIX/published" && cp "$2/SHA256SUMS" "$2/manifest.json" "$2/manifest.sig" "$FIX/published/" ;;
esac
`,
	"scripts/e2e-update.sh": `echo "rehearse ${2##*/release-}" >>"$CALLS"
[ -x "$2" ] && exit ${E2E_RC:-0}
`,
	"deploy/publish-release.sh": `echo "publish $2" >>"$CALLS"
cp "$1/manifest.json" "$FIX/served"
exit ${PUBLISH_RC:-0}
`,
	"deploy/rollout.sh": `v=$(sed -n 's/.*"version": "\([^"]*\)".*/\1/p' "$1/manifest.json")
shift
echo "rollout $*" >>"$CALLS"
[ "${ROLLOUT_RC:-0}" = 0 ] || exit "$ROLLOUT_RC"
for f in "$FIX"/health/*; do printf '{"version":"%s","peers":[{"url":"x","ok":true}]}' "$v" >"$f"; done
`,
	"deploy/release-lock.sh": `echo "${LOCK_SAYS:-release lock: free}"
exit ${LOCK_RC:-0}
`,
}

var shipTools = map[string]string{
	"ssh": `while [ $# -gt 0 ]; do case "$1" in -o) shift 2 ;; -*) shift ;; *) break ;; esac; done
host=$1; shift
[ "$host" != build-host ] || exec bash -c "$*"
# a node: $FIX/unit/<alias> says "unit binary" when it is not run the usual way
read -r unit bin <<<"$(cat "$FIX/unit/$host" 2>/dev/null || echo aivoicebus /usr/local/bin/aivoicebus)"
case "$*" in
  "systemctl is-active $unit "*) echo active ;;
  "systemctl is-active "*) echo inactive ;;
  "systemctl show $unit -p ExecStart "*) echo "{ path=$bin ; argv[]=$bin serve ; ignore_errors=no }" ;;
  *"f=/etc/aivoicebus/token"*) cat >/dev/null; cat "$FIX/lost/$host" 2>/dev/null ;; # what the node would lose
esac
exit 0
`,
	"curl": `out= url= code=
while [ $# -gt 0 ]; do
  case "$1" in
    -o) out=$2; shift ;;
    -w) code=1; shift ;;
    -K) cat >/dev/null; shift ;;
    --retry | --max-time) shift ;;
    -*) ;;
    *) url=$1 ;;
  esac
  shift
done
host=${url#*://}; host=${host%%[:/]*}
case "$url" in
  */v1/health) f=$FIX/health/$host ;;
  */v1/token) f=$FIX/token-kind/$host ;;
  */v1/who) f=$FIX/who/$host ;;
  */v1/release/manifest.json) f=$FIX/served; [ ! -f "$FIX/noserve/$host" ] || f=$FIX/nothing ;;
  */releases/download/*) f=$FIX/old/${url##*/} ;;
  *) exit 22 ;;
esac
if [ -n "$code" ]; then [ -f "$f" ] && printf 200 || printf 000; exit 0; fi
[ -f "$f" ] || exit 22
if [ -n "$out" ]; then cp "$f" "$out"; else cat "$f"; fi
`,
	"gh": `case "$1 $2" in
  "auth status") exit 0 ;;
  "release view") [ -d "$FIX/published" ] && { echo false; exit 0; }; echo "release not found" >&2; exit 1 ;;
  "release download")
    name= out=
    while [ $# -gt 0 ]; do case "$1" in -p) name=$2; shift ;; -O) out=$2; shift ;; esac; shift; done
    if [ "$out" = - ]; then cat "$FIX/published/$name"; else cp "$FIX/published/$name" "$out"; fi ;;
  *) exit 1 ;;
esac
`,
	"docker": "exit 0\n",
	"flock":  "exit 0\n",
}

// mkbin writes a stand-in release binary: <file> <version> <short commit>.
const shipMkbin = `cat >"$1" <<EOF
#!/usr/bin/env bash
case "\$1 \$2" in
  "version ") echo "aivoicebus $2 (commit $3, test)" ;;
  "serve -h") cat "\$FIX/flags-$2" >&2 ;;
  "release verify") [ -s "\$4/manifest.sig" ] ;;
  "mesh ") echo >>"\$FIX/mesh-calls"; if [ -f "\$FIX/mesh-says" ]; then cat "\$FIX/mesh-says"; exit 1; fi; echo "mesh: nothing wrong" ;;
  *) exit 2 ;;
esac
EOF
chmod 755 "$1"
`

type shipFixture struct {
	t                     *testing.T
	root, work, fix, ship string
	calls                 string
	release               string // the commit that bumps VERSION to 1.1.0
	env                   []string
}

func (f *shipFixture) write(path, body string, mode os.FileMode) {
	f.t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		f.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), mode); err != nil {
		f.t.Fatal(err)
	}
}

func (f *shipFixture) git(args ...string) string {
	f.t.Helper()
	cmd := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@example.invalid", "-c", "commit.gpgsign=false", "-c", "tag.gpgsign=false"}, args...)...)
	cmd.Dir, cmd.Env = f.work, f.env
	out, err := cmd.CombinedOutput()
	if err != nil {
		f.t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func (f *shipFixture) commit(msg string) string {
	f.git("add", "-A")
	f.git("commit", "-qm", msg)
	return f.git("rev-parse", "HEAD")
}

func newShipFixture(t *testing.T) *shipFixture {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the release scripts are bash")
	}
	for _, tool := range []string{"bash", "git", "tar"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("no %s", tool)
		}
	}
	root := t.TempDir()
	f := &shipFixture{t: t, root: root, work: filepath.Join(root, "work"), fix: filepath.Join(root, "fix"), ship: filepath.Join(root, "ship")}
	f.calls = filepath.Join(root, "calls")
	tools, home := filepath.Join(root, "bin"), filepath.Join(root, "home")
	for name, body := range shipTools {
		f.write(filepath.Join(tools, name), "#!/usr/bin/env bash\n"+body, 0o755)
	}
	f.write(filepath.Join(home, ".config/aivoicebus/token"), strings.Repeat("x", 30), 0o600)
	f.write(filepath.Join(home, ".config/aivoicebus/release-signing.key"), "a stand-in, never read", 0o600)
	f.write(filepath.Join(root, "nodes.conf"), shipNodes, 0o644)
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "AIVOICEBUS_") && !strings.HasPrefix(kv, "GIT_") {
			f.env = append(f.env, kv)
		}
	}
	f.env = append(f.env,
		"PATH="+tools+string(os.PathListSeparator)+os.Getenv("PATH"), "HOME="+home, "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1",
		"AIVOICEBUS_NODES_CONF="+filepath.Join(root, "nodes.conf"), "AIVOICEBUS_BUILD_HOST=build-host", "AIVOICEBUS_SHIP_DIR="+f.ship,
		"AIVOICEBUS_VERIFY_WAIT=2", "CALLS="+f.calls, "FIX="+f.fix, "SHIP_VER=1.1.0")

	f.write(filepath.Join(f.fix, "mkbin"), "#!/usr/bin/env bash\n"+shipMkbin, 0o755)
	f.write(filepath.Join(f.fix, "flags-1.0.0"), "Usage of serve:\n  -addr string\n    \tlisten\n  -node string\n    \tid\n", 0o644)
	f.write(filepath.Join(f.fix, "flags-1.1.0"), "Usage of serve:\n  -addr string\n    \tlisten, reworded\n  -node string\n    \tid\n", 0o644)
	for _, ip := range []string{"10.0.0.1", "10.0.0.2"} {
		f.write(filepath.Join(f.fix, "health", ip), `{"version":"1.0.0","peers":[{"url":"x","ok":true}]}`, 0o644)
		f.write(filepath.Join(f.fix, "token-kind", ip), `{"host":"","observer":false}`, 0o644)
		f.write(filepath.Join(f.fix, "who", ip), `{}`, 0o644)
	}
	old := filepath.Join(f.fix, "old")
	f.write(filepath.Join(f.fix, "served"), `{"version": "1.0.0"}`, 0o644) // what the nodes serve before the run
	f.write(filepath.Join(old, "manifest.json"), `{"version": "1.0.0"}`, 0o644)
	f.write(filepath.Join(old, "manifest.sig"), "sig\n", 0o644)
	for _, p := range []string{"darwin-arm64", "darwin-amd64", "linux-amd64", "linux-arm64"} {
		cmd := exec.Command(filepath.Join(f.fix, "mkbin"), filepath.Join(old, "aivoicebus-"+p), "1.0.0", "0000000")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("mkbin: %v %s", err, out)
		}
	}

	f.write(filepath.Join(f.work, "VERSION"), "1.0.0\n", 0o644)
	for _, real := range []string{"scripts/ship.sh", "deploy/nodes.sh", "deploy/ops.sh", "deploy/install.sh"} {
		body, err := os.ReadFile(real)
		if err != nil {
			t.Fatal(err)
		}
		f.write(filepath.Join(f.work, real), string(body), 0o755)
	}
	for name, body := range shipStubs {
		f.write(filepath.Join(f.work, name), "#!/usr/bin/env bash\n"+body, 0o755)
	}
	f.write(filepath.Join(f.work, "deploy/aivoicebus.service"), "[Service]\n", 0o644)
	f.write(filepath.Join(f.work, "scripts/compat-releases.txt"), "0.9.0\n", 0o644)
	origin := filepath.Join(root, "origin.git")
	f.git("init", "-q", "-b", "main")
	f.git("init", "-q", "--bare", origin)
	f.git("remote", "add", "origin", origin)
	f.commit("release 1.0.0")
	f.git("tag", "v1.0.0")
	f.write(filepath.Join(f.work, "VERSION"), "1.1.0\n", 0o644)
	f.write(filepath.Join(f.work, "docs/release-notes-1.1.0.md"), "# 1.1.0\n", 0o644)
	f.write(filepath.Join(f.work, "scripts/compat-releases.txt"), "0.9.0\n1.0.0\n", 0o644)
	f.release = f.commit("release 1.1.0")
	f.push()
	return f
}

func (f *shipFixture) push() { f.git("push", "-q", "origin", "main", "--tags") }

// run runs ship.sh with extra environment, and returns its output, whether it succeeded, and the
// calls this run made.
func (f *shipFixture) run(env []string, args ...string) (string, bool, []string) {
	f.t.Helper()
	_ = os.Remove(f.calls)
	cmd := exec.Command("bash", append([]string{"scripts/ship.sh"}, args...)...)
	cmd.Dir, cmd.Env = f.work, append(slices.Clone(f.env), env...)
	out, err := cmd.CombinedOutput()
	raw, _ := os.ReadFile(f.calls)
	var calls []string
	if s := strings.TrimSpace(string(raw)); s != "" {
		calls = strings.Split(s, "\n")
	}
	return string(out), err == nil, calls
}

func (f *shipFixture) untouched(out string, calls []string) {
	f.t.Helper()
	if len(calls) != 0 {
		f.t.Errorf("it called %v:\n%s", calls, out)
	}
	if _, err := os.Stat(f.ship); !os.IsNotExist(err) {
		f.t.Errorf("it made the state directory:\n%s", out)
	}
	if n := len(strings.Split(f.git("worktree", "list"), "\n")); n != 1 {
		f.t.Errorf("it made a worktree (%d):\n%s", n, out)
	}
}

func TestShipDryRunOnlyReads(t *testing.T) {
	f := newShipFixture(t)
	for _, args := range [][]string{{f.release}, {f.release, "--dry-run"}} {
		out, ok, calls := f.run(nil, args...)
		if !ok || !strings.Contains(out, "dry run only") || !strings.Contains(out, "release 1.1.0 from commit") {
			t.Fatalf("dry run: %v\n%s", ok, out)
		}
		f.untouched(out, calls)
	}
}

func TestShipRunsEveryStepInOrder(t *testing.T) {
	f := newShipFixture(t)
	out, ok, calls := f.run(nil, f.release, "--apply", "--canary", "b")
	if !ok || !strings.Contains(out, "release 1.1.0 is on GitHub and on the nodes") {
		t.Fatalf("ship failed:\n%s", out)
	}
	want := []string{"prepare", "release stamp", "release sign", "rehearse 1.0.0/aivoicebus-" + runtime.GOOS + "-" + runtime.GOARCH,
		"release github", "publish --apply", "rollout --apply --soak 30 --binary-only --canary b"}
	if !slices.Equal(calls, want) {
		t.Errorf("calls:\n%q\nwant:\n%q\n%s", calls, want, out)
	}
}

func TestShipStopsAtTheFirstFailureAndDoesNotRepeatWhatIsDone(t *testing.T) {
	f := newShipFixture(t)
	out, ok, calls := f.run([]string{"E2E_RC=1"}, f.release, "--apply")
	if ok || !strings.Contains(out, "stopped at step 'rehearse'") {
		t.Fatalf("a failed rehearsal: %v\n%s", ok, out)
	}
	if slices.ContainsFunc(calls, func(c string) bool {
		return strings.HasPrefix(c, "publish") || strings.HasPrefix(c, "rollout") || c == "release github"
	}) {
		t.Fatalf("it went on after the failure: %q", calls)
	}

	out, ok, calls = f.run([]string{"PUBLISH_RC=3"}, f.release, "--apply")
	if ok || !strings.Contains(out, "stopped at step 'publish'") || slices.Contains(calls, "prepare") || slices.Contains(calls, "release sign") {
		t.Fatalf("the second run builds and signs nothing again, and stops at a node without the release: %v %q\n%s", ok, calls, out)
	}

	// without the state directory (another machine, say): a published release is neither signed nor made again
	if err := os.RemoveAll(f.ship); err != nil {
		t.Fatal(err)
	}
	f.git("worktree", "prune")
	out, ok, calls = f.run(nil, f.release, "--apply")
	if !ok || slices.Contains(calls, "release sign") || slices.Contains(calls, "release github") || !slices.Contains(calls, "publish --apply") {
		t.Fatalf("after publication: %v %q\n%s", ok, calls, out)
	}
}

func TestShipRefusesBeforeDoingAnything(t *testing.T) {
	f := newShipFixture(t)
	refuse := func(why, wants string, env []string, args ...string) {
		t.Helper()
		out, ok, calls := f.run(env, args...)
		if ok || !strings.Contains(out, wants) {
			t.Errorf("%s: %v, wanted %q in:\n%s", why, ok, wants, out)
		}
		f.untouched(out, calls)
	}
	refuse("a waived gate", "waives no check", []string{"AIVOICEBUS_SKIP_COMPAT=because I say so"}, f.release, "--apply")
	refuse("a forced token", "forces no token", []string{"AIVOICEBUS_FORCE_TOKEN=1"}, f.release, "--apply")
	refuse("a token to be dropped", "forces no token", []string{"AIVOICEBUS_DROP_TOKENS=laptop-b"}, f.release, "--apply")
	refuse("an unknown canary", "no node named z", nil, f.release, "--apply", "--canary", "z")
	refuse("no build host", "no build host", []string{"AIVOICEBUS_BUILD_HOST="}, f.release, "--apply")

	f.write(filepath.Join(f.work, "README"), "later\n", 0o644)
	later := f.commit("docs")
	refuse("a commit that is not merged", "not merged", nil, later, "--apply")
	f.push()
	refuse("a commit that bumps nothing", "does not change VERSION", nil, later, "--apply")

	f.write(filepath.Join(f.work, "VERSION"), "1.2.0\n", 0o644)
	f.write(filepath.Join(f.work, "docs/release-notes-1.2.0.md"), "# 1.2.0\n", 0o644)
	f.write(filepath.Join(f.work, "deploy/aivoicebus.service"), "[Service]\nMemoryMax=1G\n", 0o644)
	unit := f.commit("release 1.2.0")
	f.push()
	refuse("a changed unit", "aivoicebus.service changed since 1.0.0", nil, unit, "--apply")
}

// What the rollout would stop at is asked of every node before anything is built or published.
func TestShipRefusesANodeItCannotUpgradeBeforeBuilding(t *testing.T) {
	f := newShipFixture(t)
	f.write(filepath.Join(f.fix, "unit", "ssh-b"), "other-unit /opt/other/aivoicebus\n", 0o644)
	refuse := func(line, wants string) {
		t.Helper()
		f.write(filepath.Join(f.root, "nodes.conf"), "a:ssh-a:10.0.0.1\n"+line+"\n", 0o644)
		out, ok, calls := f.run(nil, f.release, "--apply")
		if ok || !strings.Contains(out, wants) || !strings.Contains(out, "stopped at") && !strings.Contains(out, "would stop at a node") {
			t.Errorf("%q: %v, wanted %q in:\n%s", line, ok, wants, out)
		}
		f.untouched(out, calls)
	}
	refuse("b:ssh-b:10.0.0.2", "b: aivoicebus does not run there (unit=NAME")
	refuse("b:ssh-b:10.0.0.2 unit=other-unit", "b: other-unit does not start /usr/local/bin/aivoicebus but /opt/other/aivoicebus (bin=/PATH")

	for _, c := range []struct {
		line string
		args []string
	}{
		{"b:ssh-b:10.0.0.2 unit=other-unit bin=/opt/other/aivoicebus", nil},
		{"b:ssh-b:10.0.0.2", []string{"--skip", "b"}},
	} {
		f.write(filepath.Join(f.root, "nodes.conf"), "a:ssh-a:10.0.0.1\n"+c.line+"\n", 0o644)
		if out, ok, _ := f.run(nil, append([]string{f.release}, c.args...)...); !ok || !strings.Contains(out, "dry run only") {
			t.Errorf("%q %v: %v\n%s", c.line, c.args, ok, out)
		}
	}
}

// A full install writes the nodes' token files, so it needs the shared token: asked before publishing.
// The release of 2026-12-24 was published and rolled out before verify found a node that had never served
// one.
func TestShipRefusesANodeThatServesNoReleaseBeforeBuilding(t *testing.T) {
	f := newShipFixture(t)
	f.write(filepath.Join(f.fix, "noserve", "10.0.0.2"), "", 0o644)
	out, ok, calls := f.run(nil, f.release, "--apply")
	if ok || !strings.Contains(out, "b serves no release") {
		t.Fatalf("%v:\n%s", ok, out)
	}
	f.untouched(out, calls)
	if out, ok, _ := f.run(nil, f.release, "--skip", "b"); !ok || !strings.Contains(out, "dry run only") {
		t.Errorf("a skipped node is not asked: %v\n%s", ok, out)
	}
}

func TestShipFullInstallNeedsTheSharedToken(t *testing.T) {
	f := newShipFixture(t)
	for _, ip := range []string{"10.0.0.1", "10.0.0.2"} {
		f.write(filepath.Join(f.fix, "token-kind", ip), `{"host":"laptop","observer":false}`, 0o644)
	}
	out, ok, calls := f.run(nil, f.release, "--apply", "--full-install")
	if ok || !strings.Contains(out, "--full-install: a does not accept") || !strings.Contains(out, "--full-install: b does not accept") {
		t.Fatalf("a machine token and --full-install: %v\n%s", ok, out)
	}
	f.untouched(out, calls)
	// the binary alone needs no shared token
	if out, ok, _ = f.run(nil, f.release); !ok {
		t.Fatalf("binary-only dry run with a machine token: %s", out)
	}
}

// A full install is refused where it would take a machine's token away: asked before publishing.
func TestShipFullInstallDropsNoMachineToken(t *testing.T) {
	f := newShipFixture(t)
	f.write(filepath.Join(f.fix, "lost", "ssh-b"), "laptop-b missing\n", 0o644)
	out, ok, calls := f.run(nil, f.release, "--apply", "--full-install")
	if ok || !strings.Contains(out, "b: laptop-b (missing)") {
		t.Fatalf("a token this machine does not keep: %v\n%s", ok, out)
	}
	f.untouched(out, calls)
	// the binary alone writes no token file
	if out, ok, _ = f.run(nil, f.release); !ok {
		t.Fatalf("binary-only dry run: %s", out)
	}
}

func TestShipPassesAStaleReleaseLockOnly(t *testing.T) {
	f := newShipFixture(t)
	held := "LOCK_SAYS=release lock: held by x@y:1 (from z) for 'rollout 1.0.0', taken or renewed 200 min ago"
	out, ok, calls := f.run([]string{"LOCK_RC=3", held}, f.release, "--apply")
	if ok || !strings.Contains(out, "held by x@y:1") {
		t.Fatalf("a held lock: %v\n%s", ok, out)
	}
	f.untouched(out, calls)
	out, ok, _ = f.run([]string{"LOCK_RC=3", held + ", STALE"}, f.release)
	if !ok || !strings.Contains(out, "publish and rollout replace it") {
		t.Fatalf("a stale lock: %v\n%s", ok, out)
	}
}

func TestShipSignsWithTheKeyItLookedFor(t *testing.T) {
	f := newShipFixture(t)
	f.write(filepath.Join(f.work, ".git", "a-key"), "a stand-in, never read", 0o600)
	for _, c := range []struct{ env, want string }{
		{"", "/home/.config/aivoicebus/release-signing.key"},
		{"AIVOICEBUS_SIGNING_KEY=.git/a-key", "/work/.git/a-key"},
	} {
		if err := os.RemoveAll(f.ship); err != nil {
			t.Fatal(err)
		}
		_ = os.RemoveAll(filepath.Join(f.fix, "published"))
		f.git("worktree", "prune")
		out, ok, _ := f.run([]string{c.env}, f.release, "--apply")
		got, _ := os.ReadFile(filepath.Join(f.fix, "signed-with"))
		if key := strings.TrimSpace(string(got)); !ok || !strings.HasPrefix(key, "/") || !strings.HasSuffix(key, c.want) {
			t.Errorf("%q: signed with %q, wanted one ending %q: %v\n%s", c.env, key, c.want, ok, out)
		}
	}
}

func TestShipVerifyBacksOffAndGivesUpWithoutPorts(t *testing.T) {
	f := newShipFixture(t)
	asked := func() int {
		b, _ := os.ReadFile(filepath.Join(f.fix, "mesh-calls"))
		_ = os.Remove(filepath.Join(f.fix, "mesh-calls"))
		return strings.Count(string(b), "\n")
	}
	f.write(filepath.Join(f.fix, "mesh-says"), "b is behind\n", 0o644)
	out, ok, _ := f.run(nil, f.release, "--apply")
	if n := asked(); ok || n != 2 || !strings.Contains(out, "stopped at step 'verify'") {
		t.Fatalf("a mesh that stays behind: %v, asked %d times\n%s", ok, n, out)
	}
	f.write(filepath.Join(f.fix, "mesh-says"), "dial tcp 10.0.0.1:7777: connect: can't assign requested address\n", 0o644)
	out, ok, _ = f.run([]string{"AIVOICEBUS_VERIFY_WAIT=600"}, f.release, "--apply")
	if n := asked(); ok || n != 1 || !strings.Contains(out, "cannot open another connection") {
		t.Fatalf("no local ports left: %v, asked %d times\n%s", ok, n, out)
	}
}

func TestShipStopsWhenServeFlagsChanged(t *testing.T) {
	f := newShipFixture(t)
	f.write(filepath.Join(f.fix, "flags-1.1.0"), "Usage of serve:\n  -addr string\n  -node string\n  -new-thing\n", 0o644)
	out, ok, calls := f.run(nil, f.release, "--apply")
	if ok || !strings.Contains(out, "serve's flags changed since 1.0.0: it has new ones: new-thing") || slices.Contains(calls, "release sign") {
		t.Fatalf("changed flags: %v %q\n%s", ok, calls, out)
	}
	out, ok, calls = f.run(nil, f.release, "--apply", "--allow-new-flag", "other")
	if ok || !strings.Contains(out, "serve has no new flag of that name") || slices.Contains(calls, "release sign") {
		t.Fatalf("a flag that is not new: %v %q\n%s", ok, calls, out)
	}
	if out, ok, _ = f.run(nil, f.release, "--apply", "--full-install", "--allow-new-flag", "new-thing"); ok || !strings.Contains(out, "does not go with --full-install") {
		t.Fatalf("both ways at once: %v\n%s", ok, out)
	}
	out, ok, calls = f.run(nil, f.release, "--apply", "--full-install")
	if !ok || !slices.Contains(calls, "rollout --apply --soak 30") || slices.Contains(calls, "prepare") {
		t.Fatalf("--full-install: %v %q\n%s", ok, calls, out)
	}
}

// --allow-new-flag names a flag no unit has to pass; a flag that is gone would stop a unit that does.
func TestShipAllowsANamedNewFlagButNoLostOne(t *testing.T) {
	f := newShipFixture(t)
	f.write(filepath.Join(f.fix, "flags-1.1.0"), "Usage of serve:\n  -addr string\n  -node string\n  -new-thing\n", 0o644)
	out, ok, calls := f.run(nil, f.release, "--apply", "--allow-new-flag", "--new-thing")
	if !ok || !slices.Contains(calls, "rollout --apply --soak 30 --binary-only") || !strings.Contains(out, "not given to any node") {
		t.Fatalf("an allowed new flag: %v %q\n%s", ok, calls, out)
	}

	f = newShipFixture(t)
	f.write(filepath.Join(f.fix, "flags-1.1.0"), "Usage of serve:\n  -addr string\n  -new-thing\n", 0o644)
	out, ok, calls = f.run(nil, f.release, "--apply", "--allow-new-flag", "new-thing")
	if ok || !strings.Contains(out, "one is gone or takes another kind of value") || slices.Contains(calls, "release sign") {
		t.Fatalf("a lost flag: %v %q\n%s", ok, calls, out)
	}
}
