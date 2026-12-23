#!/usr/bin/env bash
# Rehearses the signed update of a release on a BUILD HOST, with no signing key of the project: it
# builds <commit> and the older release <old ref> with a throwaway key built in, and runs
# scripts/e2e-update.sh between the two. A laptop has nothing to run and no real signature is made.
#
#   scripts/rehearse-update.sh <commit> v0.25.0
#
# It needs git, docker and a clone that holds both; all else lives in one container and goes with it.
# What it does not cover is the real signature: `aivoicebus release verify` does, on the signed files.
set -euo pipefail
cd "$(dirname "$0")/.."
C=$(git rev-parse --verify "${1:?usage: rehearse-update.sh <commit> <old ref>}^{commit}")
O=$(git rev-parse --verify "${2:?usage: rehearse-update.sh <commit> <old ref>}^{commit}")
exec docker run --rm -i --cpus "${AIVOICEBUS_PREPARE_CPUS:-8}" --memory "${AIVOICEBUS_PREPARE_MEM:-8g}" \
  -v "$(git rev-parse --path-format=absolute --git-common-dir):/src:ro" -e GOFLAGS=-buildvcs=false -e C="$C" -e O="$O" \
  "$(tr -d '[:space:]' <scripts/build-image)" bash -s <<'IN'
set -euo pipefail
export HOME=/tmp/home; mkdir -p "$HOME"; git config --global --add safe.directory '*'
get() { git init -q "/tmp/$1" && git -C "/tmp/$1" fetch -q --depth 1 /src "$2" && git -C "/tmp/$1" checkout -q --detach FETCH_HEAD; }
get new "$C"; get old "$O"
cd /tmp/new
scripts/build.sh linux amd64 /tmp/tool >/dev/null
/tmp/tool release keygen --no-passphrase --out /tmp/key >/dev/null 2>&1
AIVOICEBUS_TRUST_KEY=$(tr -d '[:space:]' </tmp/key.pub); export AIVOICEBUS_TRUST_KEY
for d in new old; do (cd "/tmp/$d" && scripts/release.sh build dist/release) >"/tmp/$d.log" 2>&1 & done
for _ in new old; do wait -n || { cat /tmp/new.log /tmp/old.log; exit 1; }; done
AIVOICEBUS_SIGNING_KEY=/tmp/key scripts/e2e-update.sh dist/release /tmp/old/dist/release/aivoicebus-linux-amd64 </dev/null
IN
