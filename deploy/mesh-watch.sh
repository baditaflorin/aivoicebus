#!/usr/bin/env bash
# Tells the person when the mesh is losing nodes. One run asks every node for /healthz and
# posts to an ntfy topic when something needs them; a timer runs it every few minutes. It reads
# only: it starts, stops and changes nothing on any node.
#
#   MESH_WATCH_NODES  "name=http://ip:port name=http://ip:port ..."   required: every node that should answer
#   MESH_WATCH_ALERT  ntfy topic URL                                  required (may carry user:password)
#   MESH_WATCH_PROXY  host:port of a SOCKS5 proxy, for a host that reaches the mesh through one
#   MESH_WATCH_MIN    say so when fewer than this many answer (default 2)
#   MESH_WATCH_AFTER  seconds one node must be down before it is reported (default 3600)
#   MESH_WATCH_STATE  where it remembers what it has said (default /var/lib/aivoicebus-mesh-watch)
#
# Each thing is said once, and its recovery once. A post that fails is tried again on the next run.
# Fewer than MESH_WATCH_MIN is said on the second run in a row that sees it, so one lost probe says nothing.
set -euo pipefail

NODES="${MESH_WATCH_NODES:?set MESH_WATCH_NODES to \"name=url ...\"}"
ALERT="${MESH_WATCH_ALERT:?set MESH_WATCH_ALERT to the ntfy topic URL}"
MIN="${MESH_WATCH_MIN:-2}"
AFTER="${MESH_WATCH_AFTER:-3600}"
STATE="${MESH_WATCH_STATE:-/var/lib/aivoicebus-mesh-watch}"
NOW="${MESH_WATCH_NOW:-$(date +%s)}"
mkdir -p "$STATE"

probe() {
  local args=(-fsS -m 10 -o /dev/null)
  [ -n "${MESH_WATCH_PROXY:-}" ] && args+=(--socks5-hostname "$MESH_WATCH_PROXY")
  curl "${args[@]}" "$1/healthz" 2>/dev/null
}

# say PRIORITY TEXT: the topic URL is never printed, it may carry a password.
say() {
  curl -fsS -m 10 -o /dev/null -H "Title: aivoicebus mesh" -H "Priority: $1" -H "Tags: satellite" \
    --data-binary "$2" "$ALERT" 2>/dev/null && return 0
  echo "could not post the alert, will try again: $2" >&2
  return 1
}

total=0 up=0 down_names=""
for node in $NODES; do
  name="${node%%=*}" url="${node#*=}"
  case "$name" in ''|*[!A-Za-z0-9_-]*) echo "bad node name in MESH_WATCH_NODES: $name" >&2; exit 2 ;; esac
  case "$url" in http://*|https://*) ;; *) echo "bad url for $name in MESH_WATCH_NODES" >&2; exit 2 ;; esac
  total=$((total + 1))
  if probe "${url%/}"; then
    up=$((up + 1))
    if [ -e "$STATE/said.$name" ]; then
      say default "node $name answers again ($url)" && rm -f "$STATE/said.$name" "$STATE/down.$name"
    else
      rm -f "$STATE/down.$name"
    fi
    continue
  fi
  down_names="$down_names $name"
  [ -s "$STATE/down.$name" ] || echo "$NOW" >"$STATE/down.$name"
  since="$(cat "$STATE/down.$name")"
  if [ $((NOW - since)) -ge "$AFTER" ] && [ ! -e "$STATE/said.$name" ]; then
    say high "node $name ($url) has not answered for $(((NOW - since) / 60)) min. On its host: systemctl status aivoicebus. If it moved or was retired, publish a new node list (deploy/publish-nodes.sh)." &&
      : >"$STATE/said.$name"
  fi
done

if [ "$up" -lt "$MIN" ]; then
  low=$(($(cat "$STATE/low" 2>/dev/null || echo 0) + 1))
  echo "$low" >"$STATE/low"
  if [ "$low" -ge 2 ] && [ ! -e "$STATE/said.low" ]; then
    say urgent "only $up of $total nodes answer (down:$down_names). Agents are close to losing the bus." &&
      : >"$STATE/said.low"
  fi
else
  rm -f "$STATE/low"
  if [ -e "$STATE/said.low" ]; then
    say default "$up of $total nodes answer again" && rm -f "$STATE/said.low"
  fi
fi

echo "$up of $total nodes answer${down_names:+ (down:$down_names)}"
