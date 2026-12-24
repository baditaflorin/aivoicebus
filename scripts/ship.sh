#!/usr/bin/env bash
# One release, from a merged VERSION bump commit to a verified mesh. DRY RUN by default.
#
#   scripts/ship.sh <commit>            # check what can be checked without changing anything, print the plan
#   scripts/ship.sh <commit> --apply    # do it, stopping at the first failure
#
# Options: --canary NODE, --soak SECONDS, --skip NODE (as deploy/rollout.sh takes them),
# --full-install, --allow-new-flag NAME (a new serve flag the nodes' units need not pass),
# --notes FILE (default: docs/release-notes-<version>.md of the commit).
#
#   build     on the build host: two byte-identical builds and both mixed-version gates
#             (scripts/release-prepare.sh of the commit); the result is copied back and checked
#   compare   serve's flags and the unit against the oldest release a node runs: unchanged, the
#             nodes get the binary alone (unit, node.env and token files left as they are)
#   sign      scripts/release.sh sign (a published release is not signed again)
#   rehearse  scripts/e2e-update.sh, with the previous release as the older client
#   github    scripts/release.sh github
#   publish   deploy/publish-release.sh --apply
#   rollout   deploy/rollout.sh --apply: canary, soak, rollback, the release lock
#   verify    every node runs the release with its peers up and serves it; aivoicebus mesh
#
# Every step runs the scripts of the release commit, in a worktree of it. A run that stopped is run
# again with the same command: what is done is not done twice.
#
# Config, both git-ignored: deploy/release.conf (BUILD_HOST=<ssh alias>, optionally CANARY= and
# SOAK=, see release.conf.example) and deploy/nodes.conf. AIVOICEBUS_BUILD_HOST,
# AIVOICEBUS_NODES_CONF and AIVOICEBUS_SHIP_DIR (default ~/aivoicebus-release) override.
# It opens no signing key itself: release.sh and e2e-update.sh use it, and with a key that is not
# sealed the whole run needs no terminal (docs/releasing.md, "Unattended releases"). It waives no
# gate and forces no token.
# What the rollout will ask of a node (its unit and binary, and with --full-install the shared
# token and every machine token the node holds) is asked in the preflight, before anything is built
# or published.
set -euo pipefail
START=$PWD
cd "$(dirname "$0")/.."
ROOT=$PWD
REPO=baditaflorin/aivoicebus

STEP=preflight
die() { echo "ship.sh: $*" >&2; exit 1; }
usage() { echo "usage: $0 <commit> [--apply | --dry-run] [--canary NODE] [--soak SECONDS] [--skip NODE]... [--full-install] [--allow-new-flag NAME]... [--notes FILE]" >&2; exit 2; }
step() { STEP=$1; echo; echo "== $1: $2"; }
abs() { case $1 in /*) printf '%s\n' "$1" ;; *) printf '%s\n' "$START/$1" ;; esac; }

REF=""; APPLY=0; DRY=0; CANARY=""; SOAK=""; SKIP=(); FULL=0; NOTES_FILE=""; ALLOW=()
while [ $# -gt 0 ]; do
  case "$1" in
    --apply) APPLY=1 ;;
    --dry-run) DRY=1 ;;
    --canary) CANARY="${2:?--canary needs a node name}"; shift ;;
    --soak) SOAK="${2:?--soak needs seconds}"; shift ;;
    --skip) SKIP+=("${2:?--skip needs a node name}"); shift ;;
    --full-install) FULL=1 ;;
    --allow-new-flag) a=${2:?--allow-new-flag needs a flag name}; a=${a#-}; ALLOW+=("${a#-}"); shift ;;
    --notes) NOTES_FILE=$(abs "${2:?--notes needs a file}"); shift ;;
    -h | --help) sed -n '2,/^set -euo/p' "$0" | sed '$d'; exit 0 ;;
    -*) usage ;;
    *) [ -z "$REF" ] || usage; REF=$1 ;;
  esac
  shift
done
[ -n "$REF" ] || usage
[ "$APPLY$DRY" != 11 ] || usage
[ "$FULL" = 0 ] || [ ${#ALLOW[@]} = 0 ] || { echo "ship.sh: --allow-new-flag is about a binary-only rollout: it does not go with --full-install" >&2; exit 2; }

for v in AIVOICEBUS_SKIP_COMPAT AIVOICEBUS_FORCE_TOKEN AIVOICEBUS_DROP_TOKENS AIVOICEBUS_ALLOW_QUARANTINED; do
  [ -z "${!v:-}" ] || die "$v is set. This command waives no check and forces no token: unset it (a release that needs it is made by hand, docs/releasing.md)"
done
unset COMPAT_RECORD COMPAT_ON_RECORD # the records are the ones this run's build brought back

conf() { [ ! -f deploy/release.conf ] || sed -n "s/^$1=//p" deploy/release.conf | tail -n 1; }
BUILD_HOST=${AIVOICEBUS_BUILD_HOST:-$(conf BUILD_HOST)}
[ -n "$CANARY" ] || CANARY=$(conf CANARY)
[ -n "$SOAK" ] || SOAK=$(conf SOAK)
SOAK=${SOAK:-30}
[[ "$SOAK" =~ ^[0-9]+$ ]] && [ "$SOAK" -ge 1 ] || die "--soak takes a whole number of seconds, at least 1 (got '$SOAK')"

NODES_CONF=$(abs "${AIVOICEBUS_NODES_CONF:-$ROOT/deploy/nodes.conf}")
[ -s "$NODES_CONF" ] || die "no node list at $NODES_CONF (copy deploy/nodes.conf.example)"
export AIVOICEBUS_NODES_CONF="$NODES_CONF"
PORT="${AIVOICEBUS_PORT:-7777}"
. deploy/nodes.sh
. deploy/ops.sh
TOKEN_FILE="${AIVOICEBUS_TOKEN_FILE:-$HOME/.config/aivoicebus/token}"
KEY=$(abs "${AIVOICEBUS_SIGNING_KEY:-$HOME/.config/aivoicebus/release-signing.key}")
export AIVOICEBUS_SIGNING_KEY="$KEY" # the one key: looked for here, used by release.sh sign and e2e-update.sh

known() { local n; for n in "${NODES[@]}"; do [ "${n%%:*}" != "$1" ] || return 0; done; return 1; }
skipped() { local s; for s in ${SKIP[@]+"${SKIP[@]}"}; do [ "$s" != "$1" ] || return 0; done; return 1; }
allowed() { local a; for a in ${ALLOW[@]+"${ALLOW[@]}"}; do [ "$a" != "$1" ] || return 0; done; return 1; }
releases() { git tag -l 'v[0-9]*' | sed -n 's/^v\([0-9]*\.[0-9]*\.[0-9]*\)$/\1/p'; }
older_than() { [ "$1" != "$2" ] && [ "$(printf '%s\n%s\n' "$1" "$2" | sort -V | head -n 1)" = "$1" ]; }
sha() { if command -v sha256sum >/dev/null 2>&1; then sha256sum "$1"; else shasum -a 256 "$1"; fi | cut -d' ' -f1; }

# release_state: published, draft or none; fails when GitHub cannot be asked.
release_state() {
  local out
  if out=$(gh release view "v$VER" --repo "$REPO" --json isDraft --jq .isDraft 2>&1); then
    case "$out" in false) echo published ;; true) echo draft ;; *) echo "$out" >&2; return 1 ;; esac
  elif grep -qi 'release not found' <<<"$out"; then
    echo none
  else
    echo "$out" >&2; return 1
  fi
}

# ---- preflight: everything here only reads
step preflight "the commit, the config and the nodes (nothing is changed)"
for t in git curl ssh tar gh; do command -v "$t" >/dev/null 2>&1 || die "$t is not installed"; done
git fetch -q --tags origin || die "cannot fetch origin"
COMMIT=$(git rev-parse --verify --quiet "$REF^{commit}") || die "$REF is not a commit here"
git merge-base --is-ancestor "$COMMIT" origin/main || die "$REF is not merged into origin/main"
VER=$(git show "$COMMIT:VERSION" 2>/dev/null | tr -d '[:space:]' || true)
[[ "$VER" =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]] || die "no release number in VERSION at $REF"
BEFORE=$(git show "$COMMIT^:VERSION" 2>/dev/null | tr -d '[:space:]' || true)
[ "$VER" != "$BEFORE" ] || die "$REF does not change VERSION ($VER): give the commit that bumps it"
NEWEST=$({ releases; echo "$VER"; } | sort -V | tail -n 1)
[ "$NEWEST" = "$VER" ] || die "release $NEWEST is already newer than $VER"
PREV=$(releases | { grep -vx "$VER" || true; } | sort -V | tail -n 1)
[ -n "$PREV" ] || die "no earlier release tag v* here"
if TAGGED=$(git rev-parse --verify --quiet "v$VER^{commit}"); then
  [ "$TAGGED" = "$COMMIT" ] || die "v$VER is already released, from commit ${TAGGED:0:9} and not ${COMMIT:0:9}"
  echo "   v$VER is tagged at this commit: going on where an earlier run stopped"
fi
if [ -n "$NOTES_FILE" ]; then
  [ -s "$NOTES_FILE" ] || die "no release notes at $NOTES_FILE"
else
  git cat-file -e "$COMMIT:docs/release-notes-$VER.md" 2>/dev/null || die "no docs/release-notes-$VER.md at $REF (--notes FILE names another)"
fi
listed=$(git show "$COMMIT:scripts/compat-releases.txt" 2>/dev/null || true)
grep -qxF "$PREV" <<<"$listed" || die "scripts/compat-releases.txt at $REF does not list $PREV, so the mixed-version gate would not test against it"

[[ "$BUILD_HOST" =~ ^[A-Za-z0-9_@][A-Za-z0-9_.@-]*$ ]] || die "no build host: set BUILD_HOST=<ssh alias> in deploy/release.conf or AIVOICEBUS_BUILD_HOST"
[ -z "$CANARY" ] || known "$CANARY" || die "no node named $CANARY in $NODES_CONF"
for s in ${SKIP[@]+"${SKIP[@]}"}; do
  known "$s" || die "no node named $s in $NODES_CONF"
  [ "$s" != "$CANARY" ] || die "$s cannot be both the canary and skipped"
done
[ -f "$KEY" ] || die "no signing key at $KEY" # only that it is there: this script never opens it
gh auth status >/dev/null 2>&1 || die "gh is not logged in (gh auth login)"
GHSTATE=$(release_state) || die "cannot ask GitHub about release v$VER"
[ "$GHSTATE" != draft ] || die "a draft release v$VER exists on $REPO: publish or delete it by hand first"

ssh_ok "$BUILD_HOST" || die "cannot reach the build host $BUILD_HOST over ssh"
ssh -n -o BatchMode=yes "$BUILD_HOST" 'for t in git docker curl flock; do command -v $t >/dev/null || exit 1; done' || die "$BUILD_HOST lacks git, docker, curl or flock"
ssh -n -o BatchMode=yes "$BUILD_HOST" 'docker version >/dev/null 2>&1' || die "docker does not answer on $BUILD_HOST for the user ssh logs in as (is it in the docker group, is the daemon up?)"
all_reachable || die "every node has to answer ssh"
[ -s "$TOKEN_FILE" ] || die "no token at $TOKEN_FILE to ask the nodes with"
BASE=$PREV
for n in "${NODES[@]}"; do
  IFS=: read -r name _ ip <<<"$n"
  if skipped "$name"; then continue; fi
  h=$(http_get "$TOKEN_FILE" "http://$ip:$PORT/v1/health") || die "$name does not answer /v1/health"
  v=$(printf '%s' "$h" | grep -o '"version":"[^"]*"' | head -n 1 | cut -d'"' -f4 || true)
  echo "   $name runs ${v:-?}"
  [[ "$v" =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]] || die "$name runs '${v:-?}', not a release"
  # verify, the last step, asks every node to serve the release: one that serves none would be found there, with
  # the release already public and rolled out
  http_get "$TOKEN_FILE" "http://$ip:$PORT/v1/release/manifest.json" >/dev/null ||
    die "$name serves no release: give its serve --release-dir (RELEASE_ARGS in /etc/aivoicebus/node.env), restart it and publish $PREV to it (deploy/publish-release.sh), or --skip $name"
  ! older_than "$VER" "$v" || die "$name runs $v, newer than $VER"
  ! older_than "$v" "$BASE" || BASE=$v
done
git rev-parse --verify --quiet "v$BASE^{commit}" >/dev/null || die "a node runs $BASE, and there is no tag v$BASE here"
# what the rollout will ask of each node, asked now: found there, it is after the release is public
bad=0
for n in "${NODES[@]}"; do
  IFS=: read -r name alias ip <<<"$n"
  if skipped "$name"; then continue; fi
  if ! why=$(binary_swap_problem "$name" "$alias"); then echo "ship.sh: $name: $why" >&2; bad=1; fi
  if [ "$FULL" = 1 ] && ! node_custom "$name"; then
    if ! why=$(token_write_problem "$TOKEN_FILE" "$ip"); then echo "ship.sh: --full-install: $name $why" >&2; bad=1; fi
  fi
done
# and what a full install asks before it writes any token file (would it drop a machine's token?):
# asked of install.sh itself, in its dry run, which changes nothing
if [ "$FULL" = 1 ] && ! out=$(deploy/install.sh --tokens-only 2>&1); then printf '%s\n' "$out" >&2; bad=1; fi
[ "$bad" = 0 ] || die "the rollout would stop at a node above (put its unit= or bin= on its line in $NODES_CONF; a full install needs the shared token and every token the nodes hold)"
rc=0; lock=$(deploy/release-lock.sh status 2>&1) || rc=$?
case "$rc:$lock" in
  0:*) echo "   $lock" ;;
  3:*", STALE") echo "   $lock: the run that took it is gone, publish and rollout replace it" ;;
  *) die "$lock" ;;
esac
if [ "$FULL" = 0 ] && ! git diff --quiet "v$BASE" "$COMMIT" -- deploy/aivoicebus.service; then
  die "deploy/aivoicebus.service changed since $BASE (the oldest release a node runs), so the binary alone is not enough: run again with --full-install, which needs the shared token on this machine"
fi
git cat-file -e "$COMMIT:scripts/release-prepare.sh" 2>/dev/null ||
  die "commit ${COMMIT:0:9} is from before this command (it has no scripts/release-prepare.sh): make that release by hand"

how="the binary only (unit, node.env and tokens left alone), unless serve's flags turn out to have changed"
[ "$FULL" = 0 ] || how="a full install"
echo
echo "release $VER from commit ${COMMIT:0:9} (the last release is $PREV, the oldest a node runs $BASE)"
echo "  1. build on $BUILD_HOST: two identical builds and both mixed-version gates"
if [ "$GHSTATE" = published ]; then
  echo "  2. nothing to sign: v$VER is published, its manifest is used"
else
  echo "  2. sign it on this machine"
fi
echo "  3. rehearse the update from $PREV here (scripts/e2e-update.sh)"
echo "  4. GitHub release v$VER"
echo "  5. put the release on ${#NODES[@]} node(s)"
echo "  6. update them one at a time, ${CANARY:-the first in the list} first, soak ${SOAK}s: $how"
[ ${#SKIP[@]} = 0 ] || echo "     left as they are: ${SKIP[*]}"
echo "  7. verify every node and the mesh"
if [ "$APPLY" = 0 ]; then
  echo "dry run only: nothing was changed (--apply does it)"
  exit 0
fi

# ---- the run: one at a time on this machine, a state directory per release
SHIP_DIR=$(abs "${AIVOICEBUS_SHIP_DIR:-$HOME/aivoicebus-release}")
STATE=$SHIP_DIR/ship-$VER-${COMMIT:0:9}
mkdir -p "$STATE/done" "$STATE/logs"
LOCK=$SHIP_DIR/.ship.lock
if ! mkdir "$LOCK" 2>/dev/null; then
  pid=$(cat "$LOCK/pid" 2>/dev/null || true)
  [ -n "$pid" ] && ! kill -0 "$pid" 2>/dev/null || die "another ship.sh is running here (pid ${pid:-unknown}); if none is, remove $LOCK"
fi
echo $$ >"$LOCK/pid"
finish() {
  local rc=$?
  rm -rf "$LOCK"
  [ "$rc" = 0 ] || echo "ship.sh: stopped at step '$STEP'; nothing after it was done. Fix that and run the same command again." >&2
}
trap finish EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

WT=$STATE/wt
if [ -e "$WT" ]; then
  [ "$(git -C "$WT" rev-parse HEAD 2>/dev/null || true)" = "$COMMIT" ] && [ -z "$(git -C "$WT" status --porcelain)" ] ||
    die "$WT is not a clean worktree of ${COMMIT:0:9}: remove it (git worktree remove --force $WT)"
else
  git worktree add -q --detach "$WT" "$COMMIT" || die "could not make a worktree of the release commit at $WT"
fi

OUT=$STATE/release
os=$(uname -s | tr '[:upper:]' '[:lower:]')
case "$(uname -m)" in arm64 | aarch64) arch=arm64 ;; x86_64) arch=amd64 ;; *) die "unsupported arch $(uname -m)" ;; esac
TOOL=$OUT/aivoicebus-$os-$arch

sums_ok() { # sums_ok <dir>: SHA256SUMS lists every binary there, with its hash
  local d=$1 sum name f n=0 have=0
  [ -s "$d/SHA256SUMS" ] || return 1
  while read -r sum name; do
    name=${name#\*}
    [ -f "$d/$name" ] && [ "$(sha "$d/$name")" = "$sum" ] || return 1
    n=$((n + 1))
  done <"$d/SHA256SUMS"
  for f in "$d"/aivoicebus-*; do [ ! -f "$f" ] || have=$((have + 1)); done
  [ "$n" -gt 0 ] && [ "$n" = "$have" ]
}

step build "two identical builds and both mixed-version gates on $BUILD_HOST"
if [ -f "$STATE/done/build" ] && sums_ok "$OUT"; then
  echo "   done before: $OUT"
else
  rm -rf "$OUT" "$STATE/done" # a new build starts the release over
  mkdir -p "$OUT" "$STATE/done"
  log=$STATE/logs/build.log
  ssh -o BatchMode=yes -o ServerAliveInterval=30 "$BUILD_HOST" "bash -s -- $COMMIT" <"$WT/scripts/release-prepare.sh" 2>&1 |
    tee "$log" || die "the build or a gate failed on $BUILD_HOST (log: $log)"
  dir=$(sed -n 's/^PREPARED //p' "$log" | tail -n 1)
  [[ "$dir" =~ ^/[A-Za-z0-9_./-]+$ ]] || die "the build host named no directory to copy (log: $log)"
  ssh -n -o BatchMode=yes "$BUILD_HOST" "tar -C '$dir' -cf - ." | tar -C "$OUT" -xf - || die "could not copy the release back from $BUILD_HOST"
  sums_ok "$OUT" || die "what came back does not match SHA256SUMS"
  for f in compat-pass.txt compat-on-pass.txt; do [ -s "$OUT/$f" ] || die "no $f came back from the gates"; done
  : >"$STATE/done/build"
fi
chmod 755 "$OUT"/aivoicebus-*
stamped=$("$WT/scripts/release.sh" stamp "$OUT") || die "cannot read what the binaries are"
[ "$stamped" = "$VER $COMMIT" ] || die "the binaries are '$stamped', not '$VER $COMMIT'"

# fetch_release <version>: a published release, checked by this build's `release verify` before any of it runs
fetch_release() {
  local v=$1 d=$STATE/release-$1 t f
  if [ ! -d "$d" ]; then
    t=$(mktemp -d "$STATE/.tmp.XXXXXX")
    for f in manifest.json manifest.sig aivoicebus-{darwin,linux}-{arm64,amd64}; do
      curl -fsSL --retry 3 -o "$t/$f" "https://github.com/$REPO/releases/download/v$v/$f" || die "cannot download $f of release $v"
    done
    chmod 755 "$t" "$t"/aivoicebus-*
    mv "$t" "$d"
  fi
  "$TOOL" release verify --dir "$d" >/dev/null || die "release $v in $d does not verify"
}
# serve_flags <binary>: its flags' names and kinds, one per line.
serve_flags() { "$1" serve -h 2>&1 | sed -n 's/^  -\([^[:space:]]*\)\( [^[:space:]]*\)\{0,1\}.*/\1\2/p' | sort; }

step compare "what changed for a node since $BASE"
fetch_release "$PREV"
[ "$BASE" = "$PREV" ] || fetch_release "$BASE"
old=$(serve_flags "$STATE/release-$BASE/aivoicebus-$os-$arch") || die "$BASE does not print serve's flags"
new=$(serve_flags "$TOOL") || die "the new binary does not print serve's flags"
[ -n "$old" ] && [ -n "$new" ] || die "could not read serve's flags"
MODE=binary-only
if [ "$FULL" = 1 ]; then
  MODE=full
else
  # a line is a name and a kind: a flag that changed kind is both gone and new
  gone=$(comm -23 <(printf '%s\n' "$old") <(printf '%s\n' "$new"))
  added=$(comm -13 <(printf '%s\n' "$old") <(printf '%s\n' "$new") | cut -d' ' -f1)
  for f in ${ALLOW[@]+"${ALLOW[@]}"}; do
    grep -qxF -e "$f" <<<"$added" || die "--allow-new-flag $f: serve has no new flag of that name since $BASE"
  done
  unnamed=""
  for f in $added; do allowed "$f" || unnamed="$unnamed $f"; done
  if [ -n "$gone$unnamed" ]; then
    diff <(printf '%s\n' "$old") <(printf '%s\n' "$new") >&2 || true
    [ -z "$gone" ] || die "serve's flags changed since $BASE: one is gone or takes another kind of value, and a unit that passes it would not start. Run again with --full-install (it needs the shared token here)"
    die "serve's flags changed since $BASE: it has new ones:$unnamed. If no node's unit or node.env needs them, name each one with --allow-new-flag NAME; otherwise --full-install (it needs the shared token here)"
  fi
  [ -z "$added" ] || echo "   new in serve, and not given to any node (--allow-new-flag):" $added
fi
echo "   the nodes get: $MODE"

step sign "release $VER"
GHSTATE=$(release_state) || die "cannot ask GitHub about release v$VER"
if [ "$GHSTATE" = published ]; then
  theirs=$(gh release download "v$VER" --repo "$REPO" -p SHA256SUMS -O -) || die "cannot read the SHA256SUMS of the published v$VER"
  [ "$theirs" = "$(cat "$OUT/SHA256SUMS")" ] || die "v$VER is published with other binaries than this build: nothing is signed or published again"
  for f in manifest.json manifest.sig; do
    gh release download "v$VER" --repo "$REPO" -p "$f" -O "$OUT/$f" --clobber || die "cannot fetch $f of the published v$VER"
  done
  echo "   v$VER is already published: its signed manifest is used, nothing is signed"
elif [ -s "$OUT/manifest.sig" ] && "$TOOL" release verify --dir "$OUT" >/dev/null 2>&1; then
  echo "   signed before"
else
  "$WT/scripts/release.sh" sign "$OUT" </dev/null || die "signing failed (a sealed key needs a person at a terminal: docs/releasing.md, 'Unattended releases')"
fi
"$TOOL" release verify --dir "$OUT" || die "the release in $OUT does not verify"

step rehearse "the update from $PREV on this machine, and the attacks on it"
mark=$(sha "$OUT/SHA256SUMS")
if [ "$(cat "$STATE/done/rehearse" 2>/dev/null || true)" = "$mark" ]; then
  echo "   passed before"
else
  env -u AIVOICEBUS_URL -u AIVOICEBUS_TOKEN -u AIVOICEBUS_TOKEN_FILE "$WT/scripts/e2e-update.sh" "$OUT" "$STATE/release-$PREV/aivoicebus-$os-$arch" </dev/null 2>&1 |
    tee "$STATE/logs/rehearse.log" || die "the rehearsal failed: nothing is published"
  echo "$mark" >"$STATE/done/rehearse"
fi

step github "release v$VER"
GHSTATE=$(release_state) || die "cannot ask GitHub about release v$VER"
if [ "$GHSTATE" = published ]; then
  echo "   already published"
else
  NOTES="${NOTES_FILE:-$WT/docs/release-notes-$VER.md}" "$WT/scripts/release.sh" github "$OUT" || die "the GitHub release was not made"
  [ "$(release_state)" = published ] || die "GitHub does not show release v$VER as published"
fi

step publish "the release files on the nodes"
"$WT/deploy/publish-release.sh" "$OUT" --apply || die "not every node has the release"

step rollout "one node at a time"
args=("$OUT" --apply --soak "$SOAK")
[ "$MODE" != binary-only ] || args+=(--binary-only)
[ -z "$CANARY" ] || args+=(--canary "$CANARY")
for s in ${SKIP[@]+"${SKIP[@]}"}; do args+=(--skip "$s"); done
AIVOICEBUS_VERIFY_BIN="${AIVOICEBUS_VERIFY_BIN:-$(command -v aivoicebus || echo "$TOOL")}" "$WT/deploy/rollout.sh" "${args[@]}" || die "the rollout stopped"

step verify "every node, and the mesh as a whole"
for n in "${NODES[@]}"; do
  IFS=: read -r name _ ip <<<"$n"
  if skipped "$name"; then echo "   $name: skipped, not checked"; continue; fi
  verify_node "$ip" "$TOKEN_FILE" "$VER" || die "$name does not run $VER with every peer link up"
  m=$(http_get "$TOKEN_FILE" "http://$ip:$PORT/v1/release/manifest.json") || die "$name serves no release"
  [ "$m" = "$(cat "$OUT/manifest.json")" ] || die "$name serves another manifest than the one of this release"
  echo "   $name: $VER, peers up, serves the release"
done
# a node just restarted may be a few records behind: ask again after 2, 4, 8 ... (at most 30) seconds
good=""; noport=""; delay=2; waited=0
while :; do
  if mesh=$(env -u AIVOICEBUS_TOKEN AIVOICEBUS_URL="$(node_urls)" AIVOICEBUS_TOKEN_FILE="$TOKEN_FILE" "$TOOL" mesh 2>&1); then good=1; break; fi
  # errno 49 is this machine out of local ports: every further try only keeps it that way
  if grep -qi "assign requested address" <<<"$mesh"; then noport=1; break; fi
  [ "$waited" -lt "${AIVOICEBUS_VERIFY_WAIT:-60}" ] || break
  sleep "$delay"; waited=$((waited + delay))
  delay=$((delay * 2)); [ "$delay" -le 30 ] || delay=30
done
printf '%s\n' "$mesh" | sed 's/^/   /'
[ -z "$noport" ] || die "this machine cannot open another connection (can't assign requested address), so the mesh was not checked. The release is on every node; wait a few minutes and run this again"
[ -n "$good" ] || [ ${#SKIP[@]} -gt 0 ] || die "aivoicebus mesh finds something wrong (above). The release is on every node"

STEP=finished
echo
echo "release $VER is on GitHub and on the nodes, and they run it."
[ ${#SKIP[@]} = 0 ] || echo "left as they are (--skip): ${SKIP[*]}"
echo "the worktree of the release commit is kept: git worktree remove $WT"
