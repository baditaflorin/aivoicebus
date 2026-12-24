#!/usr/bin/env bash
# The build-and-gate step of a release, on a BUILD HOST: build one commit twice (byte-identical or
# nothing) and run both mixed-version gates on the release binary. It signs and publishes nothing.
#
#   scripts/release-prepare.sh <full commit>                 # on the build host
#   ssh <build host> 'bash -s -- <commit>' < scripts/release-prepare.sh      # what scripts/ship.sh does
#
# It needs git, curl, flock and docker (the image is scripts/build-image of that commit) and nothing
# from a checkout: it keeps its own clone and the older releases under AIVOICEBUS_PREPARE_DIR
# (default ~/aivoicebus-release) and reads everything else from the commit. AIVOICEBUS_PREPARE_CPUS
# and AIVOICEBUS_PREPARE_MEM bound each container (8 and 8g). The last line of a passing run is
#   PREPARED <directory with the binaries, SHA256SUMS and both gate records>
set -euo pipefail

die() { echo "release-prepare: $*" >&2; exit 1; }

# fetch <version>: one older signed release into $R/olds. compat.sh verifies its signature and
# hashes before it runs anything of it.
fetch() {
  local d=$R/olds/release-$1 t f
  [ ! -d "$d" ] || return 0
  t=$(mktemp -d "$R/olds/.tmp.XXXXXX")
  for f in manifest.json manifest.sig aivoicebus-{darwin,linux}-{arm64,amd64}; do
    curl -fsSL --retry 3 -o "$t/$f" "$REPO_URL/releases/download/v$1/$f"
  done
  chmod 755 "$t" "$t"/aivoicebus-*
  mv "$t" "$d"
}

# safe.directory is the system one: compat.sh gives itself a HOME of its own, and a user who is not
# root owns the clone the container (root) has to read, or the gates cannot name the commit
run() { # run <shell commands>: in the pinned image, in the worktree
  docker run --rm --cpus "${AIVOICEBUS_PREPARE_CPUS:-8}" --memory "${AIVOICEBUS_PREPARE_MEM:-8g}" \
    -v "$W:$W" -v "$R/olds:/olds:ro" -w "$W" -e GOFLAGS=-buildvcs=false -e HOME=/tmp "$IMG" \
    bash -c "git config --system --add safe.directory '*'; $1"
}

main() {
  local C=${1:-} short v olds="" gates logs a b c rc=0 f
  [[ "$C" =~ ^[0-9a-f]{40}$ ]] || die "usage: release-prepare.sh <full 40-character commit>"
  R=${AIVOICEBUS_PREPARE_DIR:-$HOME/aivoicebus-release}
  REPO_URL=${AIVOICEBUS_REPO_URL:-https://github.com/baditaflorin/aivoicebus}
  mkdir -p "$R/olds"
  cd "$R"
  short=${C:0:9}
  W=$R/rel-$short
  exec 9>"$R/.$short.lock"
  flock -n 9 || die "another run is preparing $short here"

  [ -d src ] || git clone -q "$REPO_URL" src
  git -C src fetch -q origin '+refs/heads/*:refs/remotes/origin/*'
  # a clone of its own, so the containers see a whole repository under one mount
  if [ "$(git -C "$W" rev-parse --verify --quiet HEAD 2>/dev/null || true)" != "$C" ]; then
    rm -rf "$W"
    git clone -q --no-checkout "$R/src" "$W"
    git -C "$W" fetch -q "$R/src" '+refs/remotes/origin/*:refs/remotes/upstream/*'
    git -C "$W" checkout -q --detach "$C"
  fi
  cd "$W"
  [ -z "$(git status --porcelain)" ] || die "$W is not clean: remove it and run again"
  IMG=$(tr -d '[:space:]' <scripts/build-image)

  v=$(tr -d '[:space:]' <VERSION)
  olds=$(grep -v '^#' scripts/compat-releases.txt | grep -vx "$v" | grep . || true)
  [ -n "$olds" ] || die "scripts/compat-releases.txt lists no older release to test against"
  export R REPO_URL
  export -f fetch
  printf '%s\n' "$olds" | xargs -P 8 -I{} bash -euc 'fetch {}'

  # made here, by the caller: the containers run as root, and a dist/ they make first cannot be
  # added to by a user who is not root
  mkdir -p dist/release dist/logs
  run 'scripts/release.sh build dist/release && scripts/release.sh sums dist/release'

  gates="--dir /olds $(printf '%s\n' "$olds" | sed 's/^/--old /' | tr '\n' ' ') --new dist/release/aivoicebus-linux-amd64"
  logs=$W/dist/logs # under dist/, which git ignores: the gates write no record when the tree is not clean
  mkdir -p "$logs"
  # the second, independent build and both gates, side by side
  scripts/reproduce.sh "$C" dist/release >"$logs/reproduce.log" 2>&1 &
  a=$!
  run "scripts/compat.sh $gates --record dist/release/compat-pass.txt" >"$logs/compat-off.log" 2>&1 &
  b=$!
  run "scripts/compat.sh $gates --new-retention-mode on --retention-record dist/release/compat-on-pass.txt" >"$logs/compat-on.log" 2>&1 &
  c=$!
  wait "$a" || { echo "release-prepare: the two builds differ, or the second failed:"; tail -n 40 "$logs/reproduce.log"; rc=1; }
  wait "$b" || { echo "release-prepare: the mixed-version gate failed:"; tail -n 40 "$logs/compat-off.log"; rc=1; }
  wait "$c" || { echo "release-prepare: the mixed-version gate with lease retention on failed:"; tail -n 40 "$logs/compat-on.log"; rc=1; }
  for f in compat-pass.txt compat-on-pass.txt; do
    [ -s "dist/release/$f" ] || { echo "release-prepare: no record $f"; rc=1; }
  done
  [ "$rc" = 0 ] || die "nothing to sign; the logs are in $logs"
  # the retention gate writes its record for its owner alone, root in the container: the caller copies it
  run 'chmod 644 dist/release/compat-*pass.txt'
  tail -n 3 "$logs"/*.log
  echo "PREPARED $W/dist/release"
}

# one line: when the script arrives on stdin (ssh ... 'bash -s'), no command in it may read the rest
main "$@" </dev/null; exit
