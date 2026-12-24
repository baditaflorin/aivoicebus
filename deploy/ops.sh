# shellcheck shell=bash
# Helpers shared by the operator scripts (install.sh, rotate-token.sh, machine-token.sh,
# rollout.sh, add-node.sh, remove-node.sh). Sourced, not run. Needs bash, curl and ssh, and the caller to
# have sourced deploy/nodes.sh (NODES, node_urls) and set PORT.
#
# Tokens only ever travel on stdin or in a file: curl gets its Authorization header from a
# config on stdin, so no token is ever in a process list.

# ssh_ok <alias>: the node answers ssh at all.
ssh_ok() { ssh -n -o ConnectTimeout=10 -o BatchMode=yes "$1" true 2>/dev/null; }

# all_reachable: every node of nodes.conf answers ssh. A step that must reach every node
# (a token change, a revoke) checks this BEFORE changing anything, so a node that is down is
# a refusal to start, not a node silently left behind.
all_reachable() {
  local n name alias bad=""
  for n in "${NODES[@]}"; do
    IFS=: read -r name alias _ <<<"$n"
    ssh_ok "$alias" || bad="$bad $name"
  done
  [ -z "$bad" ] || { echo "cannot reach:$bad. Nothing was changed. Bring them back (or take them out of deploy/nodes.conf on purpose) and run this again." >&2; return 1; }
}

# node_up_cmd <ip> <port> <tries> [unit]: shell for a node, defining up(), which ends 0 once aivoicebus serves on <ip>:<port>.
# It asks /healthz as the node. A firewall on the node may drop a connection to its own address (it arrives on lo, not on
# the interface a rule allows): then every request from the node times out without ever connecting while the node serves
# everyone else. After three of those, an active unit with that socket listening counts; the caller's own checks from this
# machine are what show that it answers.
node_up_cmd() {
  local ip="$1" port="$2" tries="$3" unit="${4:-aivoicebus}" sock=""
  if [[ "$ip" =~ ^([0-9]+)\.([0-9]+)\.([0-9]+)\.([0-9]+)$ ]]; then # as /proc/net/tcp writes it
    sock=$(printf '%02X%02X%02X%02X:%04X' "${BASH_REMATCH[4]}" "${BASH_REMATCH[3]}" "${BASH_REMATCH[2]}" "${BASH_REMATCH[1]}" "$port")
  fi
  cat <<EOF
up() {
  t=0
  for i in \$(seq 1 $tries); do
    rc=0; tc=\$(curl -fsS --connect-timeout 2 --max-time 3 -o /dev/null -w '%{time_connect}' http://$ip:$port/healthz 2>/dev/null) || rc=\$?
    [ \$rc != 0 ] || return 0
    case "\$rc:\$tc" in 28:0.000000) t=\$((t + 1)) ;; *) t=0 ;; esac
    if [ \$t -ge 3 ] && [ -n '$sock' ] && systemctl is-active $unit >/dev/null 2>&1 && grep -q ' $sock 00000000:0000 0A ' /proc/net/tcp; then
      echo '   (this node cannot reach its own address: taken as up because $unit.service is active and listening)'
      return 0
    fi
    sleep 1
  done
  return 1
}
EOF
}

# binary_swap_problem <name> <alias>: replacing a file upgrades a node only when its unit is running and
# starts that very file (unit= and bin= on its line in nodes.conf name them). Says why not, and fails.
# install.sh --binary-only asks before it writes, scripts/ship.sh before anything is built or published.
binary_swap_problem() {
  local unit bin state exec starts
  unit=$(node_opt "$1" unit aivoicebus)
  bin=$(node_opt "$1" bin /usr/local/bin/aivoicebus)
  state=$(ssh -n -o BatchMode=yes "$2" "systemctl is-active $unit 2>/dev/null; true" 2>/dev/null || true)
  case "$state" in
    active | activating | reloading) ;;
    *) echo "$unit does not run there (unit=NAME on its line in nodes.conf names another unit)"; return 1 ;;
  esac
  exec=$(ssh -n -o BatchMode=yes "$2" "systemctl show $unit -p ExecStart --value 2>/dev/null; true" 2>/dev/null || true)
  case "$exec" in
    *"path=$bin ;"*) return 0 ;;
  esac
  starts=$(printf '%s\n' "$exec" | sed -n 's/^{ path=\([^ ]*\) ;.*/\1/p' | head -n 1)
  echo "$unit does not start $bin${starts:+ but $starts} (bin=/PATH on its line in nodes.conf names the binary)"
  return 1
}

# token_write_problem <token-file> <ip>: why a full install must not replace the token file of the
# node, or nothing. It must take the token as its shared one (the staged "<token-file>.next" counts: a
# rotation may be half done), or, once that is retired, a replication token kept here. A node nothing
# answers on has nothing to lose. PORT and the files named above are the caller's.
token_write_problem() {
  local f="$1" ip="$2" probe rc trusted=0 answered=0
  if shared_retired; then
    # No shared token to know the node by: it must already take a replication token kept here, or
    # a stale node-token file on another admin's machine would cut this node off from its peers.
    rc=0; node_token_known "$ip" || rc=$?
    if [ "$rc" = 1 ] && [ "$(http_code "$f" "http://$ip:${PORT:-7777}/healthz")" != 000 ]; then
      echo "does not take the replication token in $NODE_TOKEN_FILE"; return 1
    fi
    return 0
  fi
  for probe in "$f" "$f.next"; do
    [ -s "$probe" ] || continue
    rc=0; is_shared_token "$probe" "$ip" || rc=$?
    [ "$rc" = 2 ] && trusted=1                           # an older node cannot say
    [ "$rc" = 0 ] && trusted=1
    [ "$(http_code "$probe" "http://$ip:${PORT:-7777}/v1/who")" = 000 ] || answered=1
  done
  [ "$trusted" = 1 ] || [ "$answered" = 0 ] || { echo "does not accept $f as the shared token (or it is a machine token)"; return 1; }
}

# http_code <token-file> <url> [curl args]: the HTTP status, "000" when nothing answered.
http_code() {
  local f="$1" u="$2"; shift 2
  printf 'header = "Authorization: Bearer %s"\n' "$(tr -d '\n' <"$f" | head -c 200)" |
    curl -s -o /dev/null -w '%{http_code}' --max-time 5 -K - "$@" "$u" || true
}

# http_get <token-file> <url>: the body on success, nothing and status 1 otherwise.
http_get() {
  printf 'header = "Authorization: Bearer %s"\n' "$(tr -d '\n' <"$1" | head -c 200)" |
    curl -fsS --max-time 5 -K - "$2" 2>/dev/null
}

# log_total <health json>: how many records a node holds: the sum of the version vector it reports
# under "log" (records per origin, 0 for an answer with none). Compare nodes by this and not by
# "messages" plus "acks": a retraction is an ack to a release that predates retraction and is not counted among
# the acks by one that applies it (it is not a read receipt), so those two numbers differ between nodes that hold
# exactly the same records. Origins are node names, so no ':' or '}' is expected inside the object.
log_total() {
  local s=0 x
  for x in $(printf '%s' "$1" | grep -o '"log":{[^}]*}' | head -1 | grep -o ':[0-9][0-9]*' | tr -d :); do s=$((s + x)); done
  echo "$s"
}

# log_vector <health json>: the same version vector, one "origin count" line per origin, sorted.
# remove-node.sh compares nodes by it origin by origin: a sum can hide a node that is ahead on one
# origin and behind on another.
log_vector() {
  printf '%s' "$1" | grep -o '"log":{[^}]*}' | head -1 | sed 's/^"log":{//; s/}$//' | tr ',' '\n' |
    sed -n 's/^"\([^"]*\)":\([0-9][0-9]*\)$/\1 \2/p' | sort
}

# vector_missing <have> <want>: what a node holding the vector <have> lacks of <want> (both as
# log_vector prints them), one "origin missing-count" line per origin; nothing when it holds all of it.
vector_missing() {
  printf '%s\n--\n%s\n' "$1" "$2" | awk '$0 == "--" { w = 1; next } NF == 2 { if (w) want[$1] = $2; else have[$1] = $2 }
    END { for (o in want) if (want[o] > have[o] + 0) print o, want[o] - have[o] }' | sort
}

# vector_max <vector>...: the per-origin maximum of the vectors given: what the nodes hold between them.
vector_max() {
  printf '%s\n' "$@" | awk 'NF == 2 && (!($1 in m) || $2 > m[$1]) { m[$1] = $2 } END { for (o in m) print o, m[o] }' | sort
}

# accepts <token-file> <ip>: the node accepts this token (/v1/who exists in every release).
accepts() { [ "$(http_code "$1" "http://$2:${PORT:-7777}/v1/who")" = 200 ]; }

# quarantined_of <health json>: the node's "quarantined" count, 0 when the field is absent (a
# release before the replication check, which cannot quarantine anything). The count is permanent
# (the placeholder replicates and stays), so it is never a pass/fail test on its own: rollout.sh and
# watch.sh compare it with what the node held before, and verify_node ignores it.
quarantined_of() {
  local q
  q=$(printf '%s' "$1" | grep -o '"quarantined":[0-9]*' | head -1 | cut -d: -f2)
  echo "${q:-0}"
}

# verify_node <ip> <token-file> [expect-version]: the node answers with this token, runs the
# expected release when one is given, and every peer link of it is up. Retried for
# AIVOICEBUS_VERIFY_WAIT seconds (default 20): peer links need a replication tick after a
# restart. A node too old to have /v1/health is judged by an authenticated /v1/who only
# (and cannot be checked for a version).
verify_node() {
  local ip="$1" tf="$2" want="${3:-}" j v bad code
  for _ in $(seq 1 "${AIVOICEBUS_VERIFY_WAIT:-20}"); do
    code=$(http_code "$tf" "http://$ip:${PORT:-7777}/v1/health")
    case "$code" in
      200)
        j=$(http_get "$tf" "http://$ip:${PORT:-7777}/v1/health") || j=""
        v=$(printf '%s' "$j" | grep -o '"version":"[^"]*"' | head -1 | cut -d'"' -f4) # the node's own, before its peers'
        bad=$(printf '%s' "$j" | grep -o '"ok":false' | wc -l | tr -d ' ')
        if { [ -z "$want" ] || [ "$v" = "$want" ]; } && [ "$bad" = 0 ]; then return 0; fi ;;
      404)
        if [ -z "$want" ] && accepts "$tf" "$ip"; then return 0; fi ;;
    esac
    sleep 1
  done
  echo "   verify failed on $ip: answer ${code:-?}, version '${v:-?}'${want:+ (want $want)}, ${bad:-?} peer link(s) not ok" >&2
  return 1
}

# is_shared_token <token-file> <ip>: the node says this token is an unrestricted shared token
# (not a machine token, which may act only as one machine, not the read-only observer, and not
# the nodes' replication token).
# Returns 0 yes, 1 no, 2 the node cannot say (older than the release that added /v1/token).
is_shared_token() {
  local ip="$2" code body
  code=$(http_code "$1" "http://$ip:${PORT:-7777}/v1/token")
  case "$code" in
    200) body=$(http_get "$1" "http://$ip:${PORT:-7777}/v1/token") || return 2
         printf '%s' "$body" | grep -q '"host":""' && printf '%s' "$body" | grep -q '"observer":false' &&
           ! printf '%s' "$body" | grep -q '"replication":true' ;;
    404) return 2 ;;
    *) return 1 ;;
  esac
}

# The nodes' replication token (deploy/node-token.sh): what the nodes show each other, good for
# nothing else. One token per line; two lines while it is being rotated (the new one first).
# deploy/install.sh gives every node a "+node:TOKEN" line for each.
NODE_TOKEN_FILE="${AIVOICEBUS_NODE_TOKEN_FILE:-$HOME/.config/aivoicebus/node-token}"
# The mark `deploy/node-token.sh retire-shared` leaves here: the nodes get no shared token from this
# machine any more, and ~/.config/aivoicebus/token is this machine's own machine token.
SHARED_RETIRED_FILE="${AIVOICEBUS_SHARED_RETIRED_FILE:-$HOME/.config/aivoicebus/shared-token-retired}"
shared_retired() { [ -e "$SHARED_RETIRED_FILE" ]; }

# node_token_lines: the replication tokens kept here, one per line ("" when there is none).
node_token_lines() {
  local tok
  [ -s "$NODE_TOKEN_FILE" ] || return 0
  while IFS= read -r tok || [ -n "$tok" ]; do
    [ -z "$tok" ] || printf '%s\n' "$tok"
  done <"$NODE_TOKEN_FILE"
}

# is_node_token <token-file> <ip>: the node says this token is a replication token.
# Returns 0 yes, 1 no (a release from before replication tokens calls it the token of a machine
# named "+node"; a node that does not hold it refuses it), 2 the node cannot say.
is_node_token() {
  local ip="$2" code body
  code=$(http_code "$1" "http://$ip:${PORT:-7777}/v1/token")
  case "$code" in
    200) body=$(http_get "$1" "http://$ip:${PORT:-7777}/v1/token") || return 2
         printf '%s' "$body" | grep -q '"replication":true' ;;
    404) return 2 ;;
    *) return 1 ;;
  esac
}

# node_token_known <ip> [first]: the node takes a replication token kept here as one (with
# "first": the first line, the one every node shows its peers). Returns as is_node_token does.
node_token_known() {
  local ip="$1" only="${2:-}" tok tf rc=1 r
  tf=$(mktemp)
  while IFS= read -r tok; do
    [ -n "$tok" ] || continue
    printf '%s' "$tok" >"$tf"
    r=0; is_node_token "$tf" "$ip" || r=$?
    case "$r" in 0) rc=0 ;; 2) [ "$rc" = 0 ] || rc=2 ;; esac
    [ "$rc" != 0 ] && [ -z "$only" ] || break
  done <<EOF_TOKENS
$(node_token_lines)
EOF_TOKENS
  rm -f "$tf"
  return "$rc"
}

# node_health <ip> <token-file>: the node's /v1/health, "" when it does not answer.
node_health() { http_get "$2" "http://$1:${PORT:-7777}/v1/health" || true; }

# knows_node_tokens <health json>: the node runs a release that knows a "+node:" line.
knows_node_tokens() { printf '%s' "$1" | grep -q '"replication-token"'; }

# shared_tokens_of <health json>: how many unrestricted tokens the node accepts ("?" from a
# release that does not say, where it is at least 1).
shared_tokens_of() {
  local n
  n=$(printf '%s' "$1" | grep -o '"shared_tokens":[0-9]*' | head -1 | cut -d: -f2)
  echo "${n:-?}"
}

# links_of <health json>: "<on the replication token>/<all>" of the node's peer links.
links_of() {
  local all repl
  all=$(printf '%s' "$1" | grep -o '"url":"' | wc -l | tr -d ' ')
  repl=$(printf '%s' "$1" | grep -o '"auth":"replication"' | wc -l | tr -d ' ')
  echo "$repl/$all"
}

# lost_tokens_cmd: shell for a node. It reads on stdin the token file the node is about to get and
# prints what the file it holds has that the new one would not keep, one "<name> missing" or
# "<name> different" line each. Compared on the node: no token, and nothing made from one, comes
# back, and nothing is written there. It looks at named lines only (machine tokens); the shared and
# "+node:" lines have their own checks in install.sh.
lost_tokens_cmd() { # [credential]: the node holds its token file as this encrypted systemd credential
  local prog
  IFS= read -r -d '' prog <<'EOF' || true
  function trim(s) { gsub(/^[ \t\r]+|[ \t\r]+$/, "", s); return s }
  {
    line = trim($0); i = index(line, ":"); first = substr(line, 1, 1)
    if (i < 2 || first == "#" || first == "+") next
    name = tolower(trim(substr(line, 1, i - 1))); tok = trim(substr(line, i + 1))
    if (incoming) { named[name] = 1; kept[name, tok] = 1 }
    else if (!((name, tok) in kept)) print name, ((name in named) ? "different" : "missing")
  }
EOF
  if [ -n "${1:-}" ]; then
    # decrypted into this shell's memory alone; a credential that cannot be read stops the run
    printf 'exec 3<&0\ncur=$(systemd-creds decrypt --name=token %s -) || exit 1\n' "$1"
    printf 'printf "%%s\\n" "$cur" | awk %s incoming=1 /dev/fd/3 incoming=0 -\n' "'$prog'"
  else
    printf 'f=/etc/aivoicebus/token\n[ -e "$f" ] || { cat >/dev/null; exit 0; }\n'
    printf 'awk %s incoming=1 - incoming=0 "$f"\n' "'$prog'"
  fi
}

# gen_token <file>: 48 random characters, mode 600, never printed.
gen_token() {
  (umask 077
   until [ "$( { wc -c <"$1"; } 2>/dev/null || echo 0)" -ge 40 ]; do
     head -c 36 /dev/urandom | base64 | tr -d '\n=+/' | head -c 48 >"$1"
   done)
}
