#!/usr/bin/env bash
# Assembles the client bundle new Macs install from: both Mac binaries (stamped
# with the release and commit), the node URL list from deploy/nodes.conf, the
# install script, and a token: the shared token, or one machine's own. The result
# CONTAINS THE TOKEN: never commit it (dist/ and *.tgz are gitignored) and delete it after use.
#
#   ./deploy/make-client-bundle.sh           # -> dist/aivoicebus-client-bundle.tgz, with the shared token
#   ./deploy/make-client-bundle.sh laptop-b  # ... with laptop-b's own machine token, for that machine only
#
# With a host the bundle carries ~/.config/aivoicebus/machine-tokens/<host> (make it first:
# deploy/machine-token.sh add <host> --apply). That is the only kind on a mesh that retired its
# shared token (deploy/node-token.sh retire-shared): there ~/.config/aivoicebus/token is this
# machine's own token, which must go to no other machine, so a host is required.
#
# Needs Go (run it on a build host, not a laptop) and the token at
# $AIVOICEBUS_TOKEN_FILE or ~/.config/aivoicebus/token. Then serve it with
# deploy/bootstrap-share.sh (BUNDLE=dist/aivoicebus-client-bundle.tgz).
set -euo pipefail
cd "$(dirname "$0")/.."
. deploy/nodes.sh
. deploy/ops.sh

[ $# -le 1 ] || { echo "usage: $0 [host]" >&2; exit 2; }
HOST="${1:-}"
TOKEN_FILE="${AIVOICEBUS_TOKEN_FILE:-$HOME/.config/aivoicebus/token}"
if [ -n "$HOST" ]; then
  [[ "$HOST" =~ ^[a-z0-9][a-z0-9._-]{0,62}$ ]] || { echo "host '$HOST' must be lowercase letters, digits, . _ - (the part of an identity before the slash)" >&2; exit 1; }
  TOKEN_FILE="${AIVOICEBUS_MACHINE_TOKENS_DIR:-$HOME/.config/aivoicebus/machine-tokens}/$HOST"
  [ -s "$TOKEN_FILE" ] || { echo "$HOST has no machine token: deploy/machine-token.sh add $HOST --apply makes it" >&2; exit 1; }
  echo "the bundle carries the machine token of $HOST: install it on that machine only"
elif shared_retired; then
  echo "this mesh has retired its shared token ($SHARED_RETIRED_FILE), and $TOKEN_FILE is this machine's own token: a bundle is made for one machine. Run: deploy/machine-token.sh add HOST --apply, then $0 HOST" >&2; exit 1
else
  [ -s "$TOKEN_FILE" ] || { echo "no token at $TOKEN_FILE" >&2; exit 1; }
  # During a token rotation (deploy/rotate-token.sh) a new machine must get the NEW token: the old
  # one stops working at `retire`.
  if [ -s "$TOKEN_FILE.next" ]; then
    TOKEN_FILE="$TOKEN_FILE.next"
    echo "a token rotation is in progress: the bundle carries the NEW token ($TOKEN_FILE)"
  fi
fi

OUT=dist
D="$OUT/aivoicebus-client-bundle"
rm -rf "$D" "$OUT/aivoicebus-client-bundle.tgz"
mkdir -p "$D"
scripts/build.sh darwin arm64 "$D/aivoicebus-arm64"
scripts/build.sh darwin amd64 "$D/aivoicebus-amd64"
install -m 755 deploy/install-client.sh "$D/install-client.sh"
node_urls >"$D/urls"
(umask 077; cp "$TOKEN_FILE" "$D/token")
tar -C "$OUT" -czf "$OUT/aivoicebus-client-bundle.tgz" aivoicebus-client-bundle
rm -rf "$D"
echo "bundle: $OUT/aivoicebus-client-bundle.tgz ($(wc -c <"$OUT/aivoicebus-client-bundle.tgz") bytes) - contains the token"
