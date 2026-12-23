#!/usr/bin/env bash
# Gives the nodes a token of their own for talking to each other (the replication token), so that
# the mesh can run with no shared token at all, and retires the shared token. DRY RUN by default.
#
#   deploy/node-token.sh status                       # which token does each node show its peers?
#   deploy/node-token.sh add [--apply]                # 1. every node gets the replication token and uses it
#   deploy/node-token.sh retire-shared HOST [--apply] # 2. no node accepts a shared token any more;
#                                                     #    this machine (HOST) switches to its own machine token
#   deploy/node-token.sh rotate [--apply]             # a new replication token beside the current one
#   deploy/node-token.sh drop-old [--apply]           # ... and the old one stops working
#
# Why: the shared token lets its holder send, acknowledge and retract as any machine and read
# everything, and the nodes used to need one to reach each other, so it could never go away. The
# replication token (a "+node:TOKEN" line in each node's token file) may only read what one node
# asks of another: the two replication feeds, a sealed chunk, health and the roster. It cannot
# send, acknowledge, retract or read an inbox. It still reads the whole log, so it stays on the
# nodes and on this machine (~/.config/aivoicebus/node-token, mode 600, never printed) and is never
# given to a client.
#
# The order, for a mesh that has a shared token today (docs/operations.md, "Retiring the shared token"):
#   0. every node runs a release that knows replication tokens (deploy/rollout.sh). `add` checks:
#      an older node reads the line as the token of a machine named "+node".
#   1. `add --apply`. Nothing stops working at any point: a node shows a peer the replication
#      token first and, while that peer does not take it yet, the shared token as before; it
#      offers the replication token again every 30 seconds. `status` shows each node's links.
#   2. every machine gets its own token (deploy/machine-token.sh add HOST --apply, then `aivoicebus
#      token hand HOST`), this one included: `machine-token.sh add <this machine> --apply` (no hand
#      needed, `retire-shared` installs it here).
#   3. `retire-shared <this machine> --apply`. It refuses while `aivoicebus token report --retire`
#      (AIVOICEBUS_BIN names the binary) finds a machine still on the shared token or a node link
#      not yet on the replication token. Then every node's token file is rewritten without the
#      shared token, one node at a time, each checked with its peer links up; when no node accepts
#      a shared token any more, this machine's ~/.config/aivoicebus/token becomes its own machine
#      token and the mark ~/.config/aivoicebus/shared-token-retired tells the other scripts.
# Safe to re-run after a failure at any step. After step 3 a node must not be rolled back to a
# release from before replication tokens: it would refuse its token file and not start.
#
# rotate / drop-old replace the replication token (if it leaked: `aivoicebus incident node`):
# `rotate` makes a new one and gives every node "new, old"; a node shows its peers the new one
# and falls back to the old for a peer not restarted yet. `drop-old` then leaves the new one alone.
#
# Every node must be reachable before any step that changes something starts.
set -euo pipefail
cd "$(dirname "$0")/.."
. deploy/nodes.sh

PORT="${AIVOICEBUS_PORT:-7777}"
. deploy/ops.sh
CONF="${AIVOICEBUS_CONFIG_DIR:-$HOME/.config/aivoicebus}"
TOKEN_FILE="${AIVOICEBUS_TOKEN_FILE:-$CONF/token}"
PAYLOAD="${AIVOICEBUS_NODE_TOKENS_FILE:-$CONF/token.nodes}"
DIR="${AIVOICEBUS_MACHINE_TOKENS_DIR:-$CONF/machine-tokens}"

usage() { echo "usage: $0 status | add [--apply] | retire-shared HOST [--apply] | rotate [--apply] | drop-old [--apply]" >&2; exit 2; }
[ $# -ge 1 ] || usage
CMD="$1"; shift
HOST=""; APPLY=0
if [ "$CMD" = retire-shared ]; then
  [ $# -ge 1 ] || usage
  HOST="$1"; shift
  [[ "$HOST" =~ ^[a-z0-9][a-z0-9._-]{0,62}$ ]] || { echo "host '$HOST' must be lowercase letters, digits, . _ - (this machine's name: the part of \`aivoicebus whoami\` before the slash)" >&2; exit 1; }
fi
for a in "$@"; do case "$a" in --apply) APPLY=1 ;; *) usage ;; esac; done
[ "$CMD" != status ] || [ "$APPLY" = 0 ] || usage
[ -s "$TOKEN_FILE" ] || { echo "no token at $TOKEN_FILE" >&2; exit 1; }

count_node_tokens() { node_token_lines | grep -c . || true; }

# status prints one line per node and counts what is not ready for the shared token to go.
NOT_READY=0; DOWN=0; STILL_SHARED=0
status() {
  NOT_READY=0; DOWN=0; STILL_SHARED=0
  local n name ip j rel takes links shared rc
  for n in "${NODES[@]}"; do IFS=: read -r name _ ip <<<"$n"
    j=$(node_health "$ip" "$CHECK_WITH")
    if [ -z "$j" ]; then
      printf '  %-10s UNREACHABLE (or it refuses %s)\n' "$name" "$CHECK_WITH"; DOWN=$((DOWN + 1)); NOT_READY=$((NOT_READY + 1)); continue
    fi
    rel="knows replication tokens"; knows_node_tokens "$j" || rel="TOO OLD for replication tokens"
    takes="-"
    if [ -s "$NODE_TOKEN_FILE" ]; then
      rc=0; node_token_known "$ip" first || rc=$?
      case "$rc" in 0) takes="takes it" ;; *) takes="does NOT take it" ;; esac
    fi
    links=$(links_of "$j"); shared=$(shared_tokens_of "$j")
    printf '  %-10s %s; replication token kept here: %s; peer links on it: %s; shared tokens it accepts: %s\n' "$name" "$rel" "$takes" "$links" "$shared"
    if [ "$rel" != "knows replication tokens" ] || [ "$takes" != "takes it" ] || [ "${links%/*}" != "${links#*/}" ]; then NOT_READY=$((NOT_READY + 1)); fi
    [ "$shared" = 0 ] || STILL_SHARED=$((STILL_SHARED + 1))
  done
}

# roll_out gives every node the token file install.sh now builds, one node at a time, and
# checks each answers (to the token in $CHECK_WITH) with its peer links up. Returns 1 at the
# first node that does not.
roll_out() {
  local n name ip r
  for n in "${NODES[@]}"; do IFS=: read -r name _ ip <<<"$n"
    r=0; deploy/install.sh --apply --tokens-only "$name" || r=$?
    if [ "$r" = 3 ]; then
      echo "node $name was left as it is (above), so it did not get the new token file; stopping here: going on could cut it off from its peers. Nodes already done keep the new file." >&2
      return 1
    fi
    if [ "$r" != 0 ] || ! verify_node "$ip" "$CHECK_WITH"; then
      echo "node $name did not come back healthy with its peers connected; stopping here. Nodes already done keep the new file, the others the old one, and every node still takes what the others show it. Run this command again once $name is fixed." >&2
      return 1
    fi
  done
}
plan_roll_out() {
  local n name
  for n in "${NODES[@]}"; do IFS=: read -r name _ _ <<<"$n"; echo "  would restart $name with the new token file"; done
}

# wait_links: every node reaches every peer with the replication token. A node that fell back to
# the shared token for a peer not yet restarted offers the replication token again within 30
# seconds, so this takes that long after the last restart.
wait_links() {
  local i
  for i in $(seq 1 "${AIVOICEBUS_LINK_WAIT:-90}"); do
    status >/dev/null
    [ "$NOT_READY" != 0 ] || return 0
    [ "$i" = 1 ] && echo "waiting for every node to reach its peers with the replication token (up to ${AIVOICEBUS_LINK_WAIT:-90}s)..."
    sleep 1
  done
  return 1
}

# The token this script asks the nodes with: this machine's, which every node takes until the
# shared token is retired half way; `retire-shared` switches to HOST's machine token.
CHECK_WITH="$TOKEN_FILE"

case "$CMD" in
status)
  if shared_retired; then echo "the shared token is retired ($SHARED_RETIRED_FILE): the nodes get the replication token and the machine tokens only"
  elif [ -s "$NODE_TOKEN_FILE" ]; then echo "replication token: $NODE_TOKEN_FILE ($(count_node_tokens) token(s)); the shared token is still in use"
  else echo "no replication token yet ($NODE_TOKEN_FILE): the nodes reach each other with the shared token. Start with: $0 add"; fi
  status
  [ "$DOWN" = 0 ] || echo "  ($DOWN node(s) did not answer: no step will start until they do)"
  ;;
add)
  if [ "$APPLY" = 0 ]; then
    [ -s "$NODE_TOKEN_FILE" ] && echo "the replication token exists; --apply would give it to every node again" || echo "would make a replication token at $NODE_TOKEN_FILE"
    echo "each node would get it as a '+node:' line beside what it has"; plan_roll_out
    echo "dry run only (re-run with --apply)"; exit 0
  fi
  all_reachable || exit 1
  for n in "${NODES[@]}"; do IFS=: read -r name _ ip <<<"$n"
    knows_node_tokens "$(node_health "$ip" "$TOKEN_FILE")" || { echo "$name does not say it knows replication tokens (it runs an older release, or does not answer $TOKEN_FILE): it would read the line as the token of a machine named '+node'. Roll the release out first (deploy/rollout.sh). Nothing was changed." >&2; exit 1; }
  done
  if [ ! -s "$NODE_TOKEN_FILE" ]; then
    mkdir -p "$(dirname "$NODE_TOKEN_FILE")"; gen_token "$NODE_TOKEN_FILE"
    echo "replication token written to $NODE_TOKEN_FILE (mode 600, not printed)"
  fi
  roll_out || exit 1
  if wait_links; then
    echo; echo "added. Every node shows its peers the replication token and takes it from them."
    shared_retired || echo "The shared token still works. When every machine has its own token (deploy/machine-token.sh, this machine included): $0 retire-shared <this machine> --apply"
  else
    status
    echo "every node has the replication token, but not every peer link uses it yet (above). Replication goes on with the shared token meanwhile; do not retire it until '$0 status' shows every link on the replication token." >&2
    exit 1
  fi
  ;;
retire-shared)
  MT="$DIR/$HOST"
  BIN="${AIVOICEBUS_BIN:-aivoicebus}"
  command -v "$BIN" >/dev/null 2>&1 || { echo "no aivoicebus binary ($BIN); set AIVOICEBUS_BIN" >&2; exit 1; }
  me=$(env -u AIVOICEBUS_TOKEN "$BIN" whoami 2>/dev/null || true)
  [ -n "$me" ] || { echo "'$BIN whoami' did not say which machine this is. Nothing was changed." >&2; exit 1; }
  [ "${me%%/*}" = "$HOST" ] || { echo "this machine is '${me%%/*}' (aivoicebus whoami), not '$HOST': retire-shared installs HOST's machine token HERE, so HOST must be this machine. Nothing was changed." >&2; exit 1; }
  [ -s "$NODE_TOKEN_FILE" ] || { echo "no replication token at $NODE_TOKEN_FILE: the nodes could not reach each other without the shared token. First: $0 add --apply" >&2; exit 1; }
  [ "$(count_node_tokens)" = 1 ] || { echo "the replication token is being rotated ($NODE_TOKEN_FILE holds $(count_node_tokens) tokens): finish with '$0 drop-old --apply' first" >&2; exit 1; }
  [ ! -s "$TOKEN_FILE.next" ] || { echo "a rotation of the shared token is under way ($TOKEN_FILE.next): finish it first (deploy/rotate-token.sh status)" >&2; exit 1; }
  if [ ! -s "$MT" ]; then
    if shared_retired && [ ! -e "$MT" ]; then echo "the shared token is retired already, and $HOST has no machine token in $DIR. Nothing was changed." >&2
    else echo "$HOST has no machine token yet: deploy/machine-token.sh add $HOST --apply (no 'token hand' for this machine: this step installs it here)" >&2; fi
    exit 1
  fi
  all_reachable || exit 1
  CHECK_WITH="$MT"   # every node takes it before, during and after
  for n in "${NODES[@]}"; do IFS=: read -r name _ ip <<<"$n"
    http_get "$MT" "http://$ip:$PORT/v1/token" | grep -q "\"host\":\"$HOST\"" || { echo "$name does not take $MT as the machine token of $HOST: deploy/machine-token.sh add $HOST --apply gives it to every node. Nothing was changed." >&2; exit 1; }
    rc=0; node_token_known "$ip" first || rc=$?
    [ "$rc" = 0 ] || { echo "$name does not take the replication token in $NODE_TOKEN_FILE as one: '$0 add --apply' gives it to every node ('$0 status' shows them). Nothing was changed." >&2; exit 1; }
  done
  names=""
  for n in "${NODES[@]}"; do IFS=: read -r name alias _ <<<"$n"; names="$names,$name,$alias"; done
  # Asked with this machine's own token, by file: every node answers it, also one that has let go
  # of the shared token already (a run that stopped half way).
  rc=0
  env -u AIVOICEBUS_TOKEN AIVOICEBUS_URL="$(node_urls)" AIVOICEBUS_TOKEN_FILE="$MT" \
    "$BIN" token report --retire --check --deploy "$HOST" --nodes "${names#,}" || rc=$?
  case "$rc" in
    0) ;;
    1) echo "do not retire the shared token now: see above. Nothing was changed." >&2; exit 1 ;;
    *) echo "could not tell (exit $rc); the shared token stays until it can. Nothing was changed." >&2; exit "$rc" ;;
  esac
  if [ "$APPLY" = 0 ]; then
    echo "each node would get a token file without the shared token: the replication token and the machine tokens only"; plan_roll_out
    echo "then $TOKEN_FILE here would become the machine token of $HOST, and $SHARED_RETIRED_FILE would mark the shared token as retired"
    echo "dry run only (re-run with --apply)"; exit 0
  fi
  (umask 077; printf 'the shared token of this mesh is retired: the nodes get the replication token (%s) and the machine tokens only. Written by deploy/node-token.sh retire-shared.\n' "$NODE_TOKEN_FILE" >"$SHARED_RETIRED_FILE")
  roll_out || { echo "retire did not finish: the nodes done so far no longer take the shared token, the others still do; replication is not affected (it uses the replication token). To go back instead of on: rm $SHARED_RETIRED_FILE, then AIVOICEBUS_FORCE_TOKEN=1 deploy/install.sh --apply --tokens-only (every node takes the shared token in $TOKEN_FILE again)." >&2; exit 1; }
  status
  [ "$STILL_SHARED" = 0 ] && [ "$DOWN" = 0 ] || { echo "a node still accepts a shared token or did not answer (above); $TOKEN_FILE is left as it is. Run this again." >&2; exit 1; }
  if ! cmp -s "$MT" "$TOKEN_FILE"; then
    for n in "${NODES[@]}"; do IFS=: read -r name _ ip <<<"$n"
      ! accepts "$TOKEN_FILE" "$ip" || { echo "$name still accepts the token in $TOKEN_FILE; keeping it on this machine. Run this again." >&2; exit 1; }
    done
    (umask 077; cat "$MT" >"$TOKEN_FILE.new")
    mv "$TOKEN_FILE.new" "$TOKEN_FILE"
  fi
  rm -f "$PAYLOAD"
  echo; echo "retired. No node accepts a shared token; the nodes reach each other with the replication token."
  echo "$TOKEN_FILE is now the machine token of $HOST. A new machine gets its own token (deploy/machine-token.sh add HOST --apply, then deploy/make-client-bundle.sh HOST); a backup reads the log with the observer token (docs/operations.md)."
  ;;
rotate)
  [ "$(count_node_tokens)" = 1 ] || { echo "rotate needs exactly one replication token in $NODE_TOKEN_FILE (it holds $(count_node_tokens)): '$0 add --apply' makes the first, '$0 drop-old --apply' finishes a rotation" >&2; exit 1; }
  if [ "$APPLY" = 0 ]; then
    echo "would make a new replication token and give every node the new one, then the current one"; plan_roll_out
    echo "dry run only (re-run with --apply)"; exit 0
  fi
  all_reachable || exit 1
  gen_token "$NODE_TOKEN_FILE.new"
  (umask 077; { cat "$NODE_TOKEN_FILE.new"; echo; node_token_lines; } >"$NODE_TOKEN_FILE.both")
  mv "$NODE_TOKEN_FILE.both" "$NODE_TOKEN_FILE"; rm -f "$NODE_TOKEN_FILE.new"
  roll_out || exit 1
  echo; echo "rotated. Every node shows its peers the new replication token and still takes the old one. To end the old one: $0 drop-old --apply"
  ;;
drop-old)
  [ "$(count_node_tokens)" -ge 2 ] || { echo "nothing to drop: $NODE_TOKEN_FILE holds one replication token"; exit 0; }
  if [ "$APPLY" = 0 ]; then
    echo "each node would keep the first replication token of $NODE_TOKEN_FILE only"; plan_roll_out
    echo "dry run only (re-run with --apply)"; exit 0
  fi
  all_reachable || exit 1
  for n in "${NODES[@]}"; do IFS=: read -r name _ ip <<<"$n"
    rc=0; node_token_known "$ip" first || rc=$?
    [ "$rc" = 0 ] || { echo "$name does not take the new replication token yet: finish '$0 rotate --apply' first. Nothing was changed." >&2; exit 1; }
  done
  (umask 077; node_token_lines | head -n1 >"$NODE_TOKEN_FILE.one")
  mv "$NODE_TOKEN_FILE.one" "$NODE_TOKEN_FILE"
  roll_out || exit 1
  wait_links || { status; echo "the old replication token is gone, but not every link is back on the new one yet (above): check again with '$0 status'" >&2; exit 1; }
  echo; echo "dropped. Every node takes the new replication token only."
  ;;
*) usage ;;
esac
