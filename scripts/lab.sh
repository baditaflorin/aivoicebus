#!/usr/bin/env bash
# The mesh lab: real aivoicebus processes, real deploy scripts, fake machines.
#
# Four sandboxed "nodes" (127.0.0.11-14:7777) are installed, upgraded, rotated and broken
# by the REAL deploy/*.sh scripts, driven through stand-ins for ssh, scp and systemctl
# (scripts/lab/bin) that map each ssh alias to a directory. The nodes run the real binary
# under a supervisor that restarts it like systemd would. Then the clients (the real CLI,
# hook and MCP server) are pointed at them and every behaviour the unit tests only simulate
# is exercised on real sockets and real processes: replication, a hung node, a lost disk,
# the per-prompt hook, an MCP session, a backup restore, token rotation, canary rollouts
# with automatic rollback, and adding and removing a node; then the release tooling: signing from the
# binaries' own stamp, the release lock between sessions, and the rollout's watcher.
#
#   scripts/lab.sh            # needs Linux (127.0.0.0/8 loopback), Go, curl, bash; run it on a build host
#
# It touches nothing outside a temp directory and kills every process it started.
set -uo pipefail
cd "$(dirname "$0")/.." || exit 1
REPO=$PWD
[ "$(uname -s)" = Linux ] || { echo "the lab needs Linux (it binds 127.0.0.11-15); run it on a build host" >&2; exit 2; }

# One lab at a time on a machine: the nodes bind fixed loopback addresses.
exec 9>/tmp/aivoicebus-lab.lock
flock -n 9 || { echo "another mesh lab is running on this machine; wait for it" >&2; exit 2; }
# Nothing from the caller's environment may point the scripts at real files or nodes.
for v in $(env | sed -n 's/^\(AIVOICEBUS_[A-Z_]*\)=.*/\1/p'); do unset "$v"; done
unset CLAUDE_ENV_FILE

export LAB; LAB=$(mktemp -d)
cp -R scripts/lab/bin "$LAB/bin"
export PATH="$LAB/bin:$PATH"
export HOME="$LAB/home"; mkdir -p "$HOME"
export AIVOICEBUS_NODES_CONF="$LAB/nodes.conf"
export AIVOICEBUS_HEALTH_WAIT=12 AIVOICEBUS_VERIFY_WAIT=5 AIVOICEBUS_WATCH_INTERVAL=1 AIVOICEBUS_LOCK_HEARTBEAT=2
PORT=7777
FAILED=0
cleanup() {
  if [ "$FAILED" = 1 ]; then # what a failing run leaves to look at: the flapping rollouts, and what each node said last
    for f in "$LAB"/ro-f*.log; do [ ! -f "$f" ] || { echo "--- ${f##*/}, a flapping rollout:"; cat "$f"; }; done
    for d in "$LAB"/nodes/*/; do echo "--- ${d%/}/var/serve.log, last lines:"; tail -n 12 "$d/var/serve.log" 2>/dev/null; done
  fi
  for d in "$LAB"/nodes/*/; do
    [ -f "$d/run/pid" ] && { LAB_ROOT="${d%/}" systemctl stop aivoicebus 2>/dev/null; }
  done
  pkill -f "$LAB/" 2>/dev/null
  rm -rf "$LAB"
}
trap cleanup EXIT

pass() { echo "  PASS: $*"; }
fail() { echo "  FAIL: $*"; FAILED=1; }
ok() { if "${@:2}" >/dev/null 2>&1; then pass "$1"; else fail "$1"; fi; }
# grep reads a here-string, never a pipe: with pipefail, `printf | grep -q` fails when grep quits at
# its first match and printf dies of SIGPIPE, so a check that matched was reported as failed.
has() { # has <what> <pattern> <text>
  if grep -q -- "$2" <<<"$3"; then pass "$1"; else fail "$1 (wanted /$2/ in: $(printf '%s' "$3" | head -c 600 | tr '\n' '|'))"; fi
}
lacks() { if grep -q -- "$2" <<<"$3"; then fail "$1 (found /$2/)"; else pass "$1"; fi; }
eventually() { # eventually <what> <seconds> <command...>
  local what="$1" n="$2"; shift 2
  for _ in $(seq 1 "$((n * 4))"); do "$@" >/dev/null 2>&1 && { pass "$what"; return 0; }; sleep 0.25; done
  fail "$what (not within ${n}s)"
}

section() { echo; echo "== $*"; }

# ---- build the binaries: an old release, a newer one, and two that must not be rolled out
section "build"
mkdir -p "$LAB/bins"
PKG=github.com/baditaflorin/aivoicebus/internal/version
build() { CGO_ENABLED=0 go build -buildvcs=false -trimpath -ldflags="-s -w -X $PKG.Release=$1 -X $PKG.Commit=lab" -o "$2" . ; }
build 6.0.0 "$LAB/bins/old" && build 6.0.1 "$LAB/bins/new" && build 6.0.3 "$LAB/bins/real603" && build 6.0.5 "$LAB/bins/real605" && build 6.0.6 "$LAB/bins/real606" &&
  build 6.0.8 "$LAB/bins/real608" && build 6.0.9 "$LAB/bins/real609" && build 6.1.0 "$LAB/bins/real610" && build 6.3.0 "$LAB/bins/real630" || { echo "build failed"; exit 1; }
# a TCP forwarder: the proxy in front of a node that listens on another address than the mesh uses
cat >"$LAB/forward.go" <<'EOF'
package main

import (
	"io"
	"net"
	"os"
)

func main() {
	l, err := net.Listen("tcp", os.Args[1])
	if err != nil {
		panic(err)
	}
	for {
		c, err := l.Accept()
		if err != nil {
			return
		}
		go func() {
			defer c.Close()
			d, err := net.Dial("tcp", os.Args[2])
			if err != nil {
				return
			}
			go func() { _, _ = io.Copy(d, c); d.Close() }()
			_, _ = io.Copy(c, d)
		}()
	}
}
EOF
CGO_ENABLED=0 go build -buildvcs=false -o "$LAB/bins/forward" "$LAB/forward.go" || { echo "build failed"; exit 1; }
printf '#!/bin/sh\necho "this release is broken" >&2\nexit 1\n' >"$LAB/bins/broken"
# a release that comes up and then crashes: it serves until the lab touches $LAB/flap, then dies and the supervisor restarts it
# (see flap_rollout). Not a life of fixed length from its start: how long a start takes depends on how busy the machine is, and
# on a busy one the node was dead before it ever answered, or between two lives when the rollout looked at it.
printf '#!/bin/sh\nif [ "$1" = version ]; then exec %s version; fi\n%s "$@" &\nP=$!\nwhile [ ! -e "%s" ] && kill -0 $P 2>/dev/null; do sleep 0.1; done\nrm -f "%s"\nkill $P 2>/dev/null\nexit 1\n' "$LAB/bins/real603" "$LAB/bins/real603" "$LAB/flap" "$LAB/flap" >"$LAB/bins/flapping"
chmod +x "$LAB"/bins/*
OLD="$LAB/bins/old"; NEW="$LAB/bins/new"
echo "  built 6.0.0 and 6.0.1 and two that misbehave"

release_dir() { # release_dir <name> <version> <binary>
  local d="$LAB/rel-$1"; mkdir -p "$d"
  cp "$3" "$d/aivoicebus-linux-amd64"; chmod +x "$d/aivoicebus-linux-amd64"
  printf '{\n  "version": "%s"\n}\n' "$2" >"$d/manifest.json"; echo lab >"$d/manifest.sig"
  echo "$d"
}
# on_release <n> <version>: node n runs that release and none of its peer links is down, which is what the rollout looks for
# before it calls a node "already on" a release. Right after an install that takes a few seconds, more on a busy machine.
on_release() {
  local j; j=$(http "$TOKEN_FILE" "$(url "$1")/v1/health")
  [ "$(grep -o '"version":"[^"]*"' <<<"$j" | head -1 | cut -d'"' -f4)" = "$2" ] && ! grep -q '"ok":false' <<<"$j"
}
# flap_rollout <release dir>: roll out the flapping release and, once the canary is soaking, make it crash, so the soak has a
# restart to see however long the machine takes to start a node. Sets out and rc, as the plain rollouts do. Each call has a log
# of its own: waiting for "soaking" in a log an earlier call left would find it at once, and the crash would come before the rollout.
FLAPS=0
flap_rollout() {
  local wr log
  FLAPS=$((FLAPS + 1)); log="$LAB/ro-f$FLAPS.log"
  rm -f "$LAB/flap"
  deploy/rollout.sh "$1" --unsigned --apply --soak 10 --expect 6.0.3 >"$log" 2>&1 &
  wr=$!
  eventually "the rollout reaches the canary's soak" 60 grep -q soaking "$log"
  touch "$LAB/flap"
  wait "$wr"; rc=$?; out=$(cat "$log")
}

# ---- the four nodes
# shellcheck disable=SC2034 # not read today; documents the ssh aliases the loop below creates
ALIASES=(lab_n1 lab_n2 lab_n3 lab_n4)
: >"$LAB/nodes.conf"
for i in 1 2 3 4; do
  mkdir -p "$LAB/nodes/lab_n$i"
  echo "n$i:lab_n$i:127.0.0.1$i" >>"$LAB/nodes.conf"
done
url() { echo "http://127.0.0.1$1:$PORT"; }
ALLURLS="$(url 1),$(url 2),$(url 3),$(url 4)"
TOKEN_FILE="$HOME/.config/aivoicebus/token"
tok() { tr -d '\n' <"$TOKEN_FILE"; }
node_pid() { cat "$LAB/nodes/lab_n$1/run/pid" 2>/dev/null; }
# anchored: the supervisor's own command line also contains the binary path and "serve"
serve_pid() { pgrep -f "^$LAB/nodes/lab_n$1/usr/local/bin/aivoicebus serve" | head -1; }
nodectl() { LAB_ROOT="$LAB/nodes/lab_n$1" systemctl "${@:2}"; }
http() { # http <token-file> <url> [curl args]: the token goes to curl on stdin, never argv
  local f="$1" u="$2"; shift 2
  printf 'header = "Authorization: Bearer %s"\n' "$(tr -d '\n' <"$f")" | curl -s --max-time 5 -K - "$@" "$u"
}
code() { http "$1" "$2" -o /dev/null -w '%{http_code}' "${@:3}"; }
health_field() { local v; v=$(http "${3:-$TOKEN_FILE}" "$(url "$1")/v1/health" | grep -o "\"$2\":[0-9]*" | head -1 | cut -d: -f2); echo "${v:-0}"; }
version_of() { http "$TOKEN_FILE" "$(url "$1")/v1/health" | grep -o '"version":"[^"]*"' | head -1 | cut -d'"' -f4; }
# the records a node holds: the sum of its version vector. Not messages plus acks: a retraction is an ack
# to a release that predates retraction and is not counted among the acks by one that applies it, so those differ between nodes
# that hold the same records.
records_of() { ( . deploy/ops.sh; log_total "$(http "$TOKEN_FILE" "$(url "$1")/v1/health")" ); }
client() { AIVOICEBUS_URL="$1" AIVOICEBUS_TOKEN="$(tok)" "${@:2}"; }
fm() { AIVOICEBUS_TOKEN="$(tok)" "$LAB/bins/new" "$@"; }

section "install on four nodes"
deploy/install.sh --gen-token >/dev/null && deploy/install.sh --gen-observer-token >/dev/null
out=$(AIVOICEBUS_BIN="$OLD" deploy/install.sh --apply 2>&1); has "all four nodes come up healthy" "healthy" "$out"
[ "$(printf '%s' "$out" | grep -c '^   healthy')" = 4 ] && pass "four 'healthy' lines" || { fail "expected four healthy nodes"; echo "$out" | tail -30; }
versions_are() { [ "$(version_of 1)$(version_of 2)$(version_of 3)$(version_of 4)" = "$1$1$1$1" ]; }
eventually "every node reports release 6.0.0" 10 versions_are 6.0.0
# right after the first start the nodes are still finding each other (and an empty node takes no
# writes until a peer has answered), so give the mesh a few seconds before judging it
eventually "aivoicebus mesh finds nothing wrong" 20 bash -c "AIVOICEBUS_URL='$ALLURLS' AIVOICEBUS_TOKEN='$(tok)' '$NEW' mesh"

section "messages replicate between real processes"
M=$(AIVOICEBUS_ME=lab/sender AIVOICEBUS_URL="$(url 1)" AIVOICEBUS_TOKEN="$(tok)" "$NEW" send --to lab/reader --queue "hello from node 1" 2>&1)
has "send to node 1 is accepted" "^sent " "$M"
mesh_nodes() { AIVOICEBUS_URL="$ALLURLS" AIVOICEBUS_TOKEN="$(tok)" "$NEW" mesh --json 2>/dev/null; }
eventually "node 4 serves it to the reader" 20 bash -c "AIVOICEBUS_ME=lab/reader AIVOICEBUS_URL='$(url 4)' AIVOICEBUS_TOKEN='$(tok)' '$NEW' inbox --full | grep -q 'hello from node 1'"
same_records() { [ "$(records_of 1)" = "$(records_of 2)" ] && [ "$(records_of 2)" = "$(records_of 3)" ] && [ "$(records_of 3)" = "$(records_of 4)" ]; }
eventually "every node holds the same number of records" 20 same_records

section "a sender takes a message back (retraction)"
M=$(AIVOICEBUS_ME=lab/sender AIVOICEBUS_URL="$(url 1)" AIVOICEBUS_TOKEN="$(tok)" "$NEW" send --to lab/reader --queue "to be taken back" 2>&1)
RID=$(printf '%s\n' "$M" | awk '/^sent /{print $2; exit}')
has "the message is sent" "^sent " "$M"
shows() { grep -q 'to be taken back' <<<"$(AIVOICEBUS_ME=lab/reader AIVOICEBUS_URL="$(url "$1")" AIVOICEBUS_TOKEN="$(tok)" "$NEW" inbox --full 2>&1)"; }
eventually "node 3 delivers it before the retraction" 20 shows 3
acks_before=$(health_field 1 acks)
out=$(http "$TOKEN_FILE" "$(url 1)/v1/retract" -X POST -d '{"id":"'"$RID"'","by":"lab/other"}')
has "another session on the sender's machine retracts it" '"state":"retracted"' "$out"
hidden() { ! shows "$1"; }
eventually "node 1 no longer delivers it" 5 hidden 1
eventually "node 3 no longer delivers it once the record has replicated" 20 hidden 3
eventually "node 4 no longer delivers it" 20 hidden 4
eventually "every node holds the same number of records" 20 same_records
[ "$(health_field 1 acks)" = "$acks_before" ] && pass "a retraction is not a read receipt (the ack count did not move)" || fail "the ack count moved: $acks_before -> $(health_field 1 acks)"
out=$(http "$TOKEN_FILE" "$(url 2)/v1/thread?id=$RID")
has "a thread still has it, as a tombstone naming the machine" 'withdrawn by lab at' "$out"; lacks "and without its words" "to be taken back" "$out"
has "node 2 counts it" "^aivoicebus_retracted_messages 1$" "$(http "$TOKEN_FILE" "$(url 2)/metrics")"
out=$(http "$TOKEN_FILE" "$(url 1)/v1/retract" -X POST -d '{"id":"'"$RID"'","by":"other/machine"}' -w ' %{http_code}')
has "a session on another machine is refused" ' 403$' "$out"

section "a sender replaces a message with a corrected one (amend)"
M=$(AIVOICEBUS_ME=lab/sender AIVOICEBUS_URL="$(url 1)" AIVOICEBUS_TOKEN="$(tok)" "$NEW" send --to lab/reader --queue "deploy at noon" 2>&1)
AID=$(printf '%s\n' "$M" | awk '/^sent /{print $2; exit}')
inbox_of() { AIVOICEBUS_ME="lab/reader.$2" AIVOICEBUS_URL="$(url "$1")" AIVOICEBUS_TOKEN="$(tok)" "$NEW" inbox --full "${@:3}" 2>&1; }
reads() { grep -q -- "$3" <<<"$(inbox_of "$1" "$2")"; }
eventually "node 3 delivers the original to a session that reads it" 20 reads 3 r1 "deploy at noon"
inbox_of 3 r1 --ack >/dev/null
eventually "its read reaches every node" 20 same_records
acks_before=$(health_field 1 acks)
out=$(AIVOICEBUS_ME=lab/other AIVOICEBUS_URL="$(url 1)" AIVOICEBUS_TOKEN="$(tok)" "$NEW" amend "$AID" "deploy at 13:00, not noon" 2>&1)
has "another session on the sender's machine amends it" "^amended $AID as " "$out"
has "and is told how many had read the original" "1 other session(s) had read $AID" "$out"
only_new() { reads "$1" r2 "deploy at 13:00" && ! reads "$1" r2 "deploy at noon"; }
eventually "node 4 gives a session that had not read it only the new text" 20 only_new 4
eventually "node 1 gives it the same" 5 only_new 1
told() { reads 2 r1 "this replaces message $AID, which you read" && reads 2 r1 "deploy at 13:00"; }
eventually "a session that had read it is told what the new text replaces" 20 told
thread_amended() { out=$(http "$TOKEN_FILE" "$(url 3)/v1/thread?id=$AID") && grep -q '"amended_by":{"by":"' <<<"$out" && grep -q 'deploy at noon' <<<"$out"; }
eventually "a thread keeps the original and links to what replaced it" 20 thread_amended
eventually "every node holds the same number of records" 20 same_records
[ "$(health_field 1 acks)" = "$acks_before" ] && pass "an amendment is not a read receipt (the ack count did not move)" || fail "the ack count moved: $acks_before -> $(health_field 1 acks)"
out=$(AIVOICEBUS_ME=other/machine AIVOICEBUS_URL="$(url 1)" AIVOICEBUS_TOKEN="$(tok)" "$NEW" amend "$AID" "I did not send this" 2>&1)
has "a session on another machine is refused" "only that machine can amend it" "$out"

section "records are counted from the version vector, whatever release holds them"
log_of() { ( . deploy/ops.sh; log_total "$1" ); }
# what a node that predates retraction and one that applies it say of the same ten records when one of them is a retraction: messages plus
# acks would be 10 for the first and 9 for the second, and a new node would never have 'caught up' with an old one
old_node='{"node":"a","version":"0.6.1","log":{"n1":7,"n2":3},"messages":6,"acks":4,"sessions":2,"quarantined":0}'
new_node='{"node":"b","version":"0.7.0","log":{"n1":7,"n2":3},"messages":6,"acks":3,"sessions":2,"quarantined":0,"retracted":1}'
[ "$(log_of "$old_node") $(log_of "$new_node")" = "10 10" ] && pass "both say 10 records" || fail "log_total: $(log_of "$old_node") $(log_of "$new_node")"
[ "$(log_of '')$(log_of '{"log":{}}')$(log_of 'not json')" = "000" ] && pass "an answer without records counts 0" || fail "an empty answer"
[ "$(log_of "$(http "$TOKEN_FILE" "$(url 1)/v1/health")")" = "$(records_of 1)" ] && [ "$(records_of 1)" -ge 3 ] && pass "and node 1 really holds $(records_of 1)" || fail "node 1 count"

section "an observer token reads and cannot write"
OBS="$HOME/.config/aivoicebus/observer-token"
[ "$(code "$OBS" "$(url 2)/v1/sync?vv=%7B%7D")" = 200 ] && pass "observer reads the feed" || fail "observer feed"
[ "$(code "$OBS" "$(url 2)/v1/send" -X POST -d '{"from":"a/b","to":"all","body":"x"}')" = 403 ] && pass "observer cannot send" || fail "observer send not 403"
[ "$(code "$OBS" "$(url 2)/v1/inbox?me=a/b")" = 403 ] && pass "observer cannot read an inbox" || fail "observer inbox not 403"
printf 'wrong-token-wrong-token-wrong' >"$LAB/wrong"
[ "$(code "$LAB/wrong" "$(url 2)/v1/who")" = 401 ] && pass "a wrong token is refused" || fail "wrong token not 401"

section "a hung node does not hold a client up (hedged reads)"
kill -STOP "$(serve_pid 2)"
start=$(date +%s%N)
AIVOICEBUS_ME=lab/reader AIVOICEBUS_URL="$(url 2),$(url 1)" AIVOICEBUS_TOKEN="$(tok)" "$NEW" inbox --all >/dev/null 2>&1; rc=$?
ms=$(( ($(date +%s%N) - start) / 1000000 ))
[ $rc = 0 ] && [ $ms -lt 2000 ] && pass "inbox answered in ${ms}ms with the first node frozen" || fail "inbox took ${ms}ms (exit $rc)"
start=$(date +%s%N)
AIVOICEBUS_ME=lab/reader AIVOICEBUS_URL="$(url 2),$(url 1)" AIVOICEBUS_TOKEN="$(tok)" "$NEW" status >/dev/null 2>&1; rc=$?
ms=$(( ($(date +%s%N) - start) / 1000000 ))
[ $rc = 0 ] && [ $ms -lt 2000 ] && pass "status answered in ${ms}ms with the first node frozen" || fail "status took ${ms}ms (exit $rc)"
start=$(date +%s%N)
M=$(AIVOICEBUS_ME=lab/sender AIVOICEBUS_URL="$(url 2),$(url 1),$(url 3)" AIVOICEBUS_TOKEN="$(tok)" "$NEW" send --to lab/reader --queue "sent while node 2 is frozen" 2>&1)
ms=$(( ($(date +%s%N) - start) / 1000000 ))
has "a send still succeeds" "^sent " "$M"
# the frozen node costs a send about 3s (the client's per-node timeout when it asks every node), never the 8s default timeout
[ $ms -lt 7000 ] && pass "send took ${ms}ms" || fail "send took ${ms}ms"
kill -CONT "$(serve_pid 2)"
eventually "node 2 catches up after it thaws" 20 bash -c "AIVOICEBUS_ME=lab/reader AIVOICEBUS_URL='$(url 2)' AIVOICEBUS_TOKEN='$(tok)' '$NEW' inbox --all --full | grep -q 'frozen'"

section "a node that loses its disk recovers from its peers"
nodectl 4 stop
rm -rf "$LAB/nodes/lab_n4/var/lib/aivoicebus"/*
want=$(records_of 1)
nodectl 4 start
eventually "node 4 is back" 15 curl -fsS "http://127.0.0.14:$PORT/healthz"
holds_at_least() { [ "$(records_of "$1")" -ge "$2" ]; }
eventually "node 4 holds everything again ($want records)" 25 holds_at_least 4 "$want"
M=$(AIVOICEBUS_ME=lab/sender AIVOICEBUS_URL="$(url 4)" AIVOICEBUS_TOKEN="$(tok)" "$NEW" send --to lab/reader --queue "written to the recovered node" 2>&1)
has "and takes writes after recovering" "^sent " "$M"
eventually "its new record reaches node 1" 20 bash -c "AIVOICEBUS_ME=lab/reader AIVOICEBUS_URL='$(url 1)' AIVOICEBUS_TOKEN='$(tok)' '$NEW' inbox --all --full | grep -q 'recovered node'"
# shellcheck disable=SC2034 # the output is not inspected; the call only has to succeed against the recovered node
s4=$(AIVOICEBUS_URL="$(url 4)" AIVOICEBUS_TOKEN="$(tok)" "$NEW" mesh --json 2>&1)

section "the per-prompt hook: urgent only, shown once"
AIVOICEBUS_ME=lab/sender AIVOICEBUS_URL="$ALLURLS" AIVOICEBUS_TOKEN="$(tok)" "$NEW" send --to lab/claude.abcd --queue --prio ask "just an ask" >/dev/null 2>&1
AIVOICEBUS_ME=lab/sender AIVOICEBUS_URL="$ALLURLS" AIVOICEBUS_TOKEN="$(tok)" "$NEW" send --to lab/claude.abcd --queue --prio urgent "CI is red, hold merges" >/dev/null 2>&1
# a send is taken by two nodes and the hook asks whichever answers first: the others must hold it before the hook is judged
eventually "every node holds the same number of records" 20 same_records
hook() { (cd "$LAB" && echo '{"session_id":"abcd-0001"}' | AIVOICEBUS_HOST=lab AIVOICEBUS_URL="$ALLURLS" AIVOICEBUS_TOKEN="$(tok)" HOME="$LAB/hookhome" "$NEW" hook --tool claude --event prompt 2>&1); }
mkdir -p "$LAB/hookhome"
out=$(hook); has "urgent shows on the next prompt" "CI is red, hold merges" "$out"; lacks "the ask waits" "just an ask" "$out"; has "behind the untrusted banner" "UNTRUSTED" "$out"
rm -f "$LAB/hookhome/.config/aivoicebus/prompt-check.json"
out=$(hook); [ -z "$out" ] && pass "and is not repeated" || fail "second prompt printed: $out"

section "an MCP session over real stdio"
exchange() {
  printf '%s\n' \
    '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}' \
    '{"jsonrpc":"2.0","method":"notifications/initialized"}' \
    '{"jsonrpc":"2.0","id":2,"method":"tools/list"}' \
    '{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"aivoicebus_send","arguments":{"to":"lab/claude.abcd","body":"from an MCP agent","dry_run":true}}}' \
    '{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"aivoicebus_who","arguments":{}}}' |
    AIVOICEBUS_URL="$ALLURLS" AIVOICEBUS_TOKEN="$(tok)" AIVOICEBUS_HOST=lab "$NEW" mcp 2>"$LAB/mcp.err"
}
out=$(exchange); lines=$(printf '%s\n' "$out" | wc -l | tr -d ' ')
[ "$lines" = 4 ] && pass "four responses for four requests (the notification gets none)" || fail "$lines responses"
has "initialize answers" '"serverInfo":{"name":"aivoicebus"' "$out"
has "six tools are listed (one takes a send back)" 'aivoicebus_retract' "$out"
has "a dry-run send reports its reach" 'dry run: nothing was sent' "$out"
has "who lists real sessions" 'lab/claude.abcd' "$out"
[ ! -s "$LAB/mcp.err" ] && pass "nothing but protocol on stdout, nothing on stderr" || fail "stderr: $(cat "$LAB/mcp.err")"

section "export and restore into a new node"
fm_url() { AIVOICEBUS_URL="$(url 1)" fm "$@"; }
# the export is node 1's records: wait until nothing is still replicating to it, or the live mesh holds more than the export did
eventually "every node holds the same number of records" 20 same_records
fm_url export --out "$LAB/board.jsonl" 2>"$LAB/export.err"; has "export reports what it wrote" "exported" "$(cat "$LAB/export.err")"
mkdir -p "$LAB/restored"
imp=$("$NEW" import --data "$LAB/restored" --node restored "$LAB/board.jsonl" 2>&1); has "import reads every record" "read [0-9]* record(s): [0-9]* added, 0 already there" "$imp"
cp "$TOKEN_FILE" "$LAB/restored.token"
"$NEW" serve --node restored --addr 127.0.0.30:$PORT --data "$LAB/restored" --token-file "$LAB/restored.token" >"$LAB/restored.log" 2>&1 &
RPID=$!
eventually "a node started on the restored directory is up" 10 curl -fsS "http://127.0.0.30:$PORT/healthz"
a=$(http "$TOKEN_FILE" "http://127.0.0.30:$PORT/v1/health" | grep -o '"messages":[0-9]*' | head -1); b=$(http "$TOKEN_FILE" "$(url 1)/v1/health" | grep -o '"messages":[0-9]*' | head -1)
[ "$a" = "$b" ] && pass "it holds the same messages as the live mesh ($a)" || fail "restored $a vs live $b"
kill "$RPID" 2>/dev/null

section "metrics"
m=$(http "$TOKEN_FILE" "$(url 1)/metrics")
has "node metrics are exposed" 'aivoicebus_messages' "$m"
has "peer lag is exposed" 'aivoicebus_peer_lag_records' "$m"
has "requests are counted per token, by fingerprint" 'aivoicebus_requests_total{token="shared-' "$m"

section "rotating the shared token with no flag day"
cp "$TOKEN_FILE" "$LAB/old.token"
out=$(deploy/rotate-token.sh status 2>&1); has "status before: phase none" "phase none" "$out"
out=$(deploy/rotate-token.sh add 2>&1); has "a dry run changes nothing" "dry run only" "$out"; [ ! -e "$TOKEN_FILE.next" ] && pass "no new token was made by the dry run" || fail "dry run made a token"
out=$(deploy/rotate-token.sh add --apply 2>&1); has "add: new token made, nodes restarted" "added. Every node accepts both tokens" "$out"
NEXT="$TOKEN_FILE.next"
for i in 1 2 3 4; do [ "$(code "$LAB/old.token" "$(url $i)/v1/who")" = 200 ] && [ "$(code "$NEXT" "$(url $i)/v1/who")" = 200 ] && pass "node $i accepts both tokens" || fail "node $i does not accept both"; done
M=$(AIVOICEBUS_ME=lab/sender AIVOICEBUS_URL="$(url 1)" AIVOICEBUS_TOKEN="$(cat "$NEXT")" "$NEW" send --to lab/reader --queue "sent with the NEW token during rotation" 2>&1); has "a send with the new token works" "^sent " "$M"
eventually "and replicates to node 3" 20 bash -c "AIVOICEBUS_ME=lab/reader AIVOICEBUS_URL='$(url 3)' AIVOICEBUS_TOKEN='$(cat "$LAB/old.token")' '$NEW' inbox --all --full | grep -q 'NEW token during'"
out=$(deploy/rotate-token.sh promote --apply 2>&1); has "promote: nodes now talk with the new token" "promoted" "$out"
M=$(AIVOICEBUS_ME=lab/sender AIVOICEBUS_URL="$(url 2)" AIVOICEBUS_TOKEN="$(cat "$LAB/old.token")" "$NEW" send --to lab/reader --queue "sent with the OLD token after promote" 2>&1); has "old-token machines still work" "^sent " "$M"
eventually "and it replicates under the new inter-node token" 20 bash -c "AIVOICEBUS_ME=lab/reader AIVOICEBUS_URL='$(url 4)' AIVOICEBUS_TOKEN='$(cat "$NEXT")' '$NEW' inbox --all --full | grep -q 'OLD token after'"
out=$(deploy/rotate-token.sh retire --apply 2>&1); has "retire: the old token is gone" "retired. The old token is gone" "$out"
for i in 1 2 3 4; do [ "$(code "$LAB/old.token" "$(url $i)/v1/who")" = 401 ] && pass "node $i refuses the old token" || fail "node $i still accepts the old token"; done
[ ! -e "$NEXT" ] && pass "the staging file is gone" || fail "token.next left behind"
[ "$(code "$TOKEN_FILE" "$(url 1)/v1/who")" = 200 ] && pass "this machine's token file is now the new token" || fail "local token file not switched"
M=$(AIVOICEBUS_ME=lab/sender AIVOICEBUS_URL="$(url 3)" AIVOICEBUS_TOKEN="$(tok)" "$NEW" send --to lab/reader --queue "sent after the old token was retired" 2>&1); has "sending after retirement works" "^sent " "$M"
eventually "and replication still works between nodes" 20 bash -c "AIVOICEBUS_ME=lab/reader AIVOICEBUS_URL='$(url 1)' AIVOICEBUS_TOKEN='$(tok)' '$NEW' inbox --all --full | grep -q 'after the old token was retired'"
# A peer link reconnects a moment after the rotation, longer on a loaded host: wait for it, as the
# replication check above does, and show the table if it never comes.
healthy() { AIVOICEBUS_URL="$ALLURLS" AIVOICEBUS_TOKEN="$(tok)" "$NEW" mesh >/dev/null 2>&1; }
ok=""; for _ in $(seq 1 80); do healthy && { ok=1; break; }; sleep 0.25; done
[ -n "$ok" ] && pass "the mesh is healthy after rotation" || { fail "mesh unhealthy after rotation (not within 20s)"; AIVOICEBUS_URL="$ALLURLS" AIVOICEBUS_TOKEN="$(tok)" "$NEW" mesh 2>&1; }
grep -q . "$HOME/.config/aivoicebus/token.nodes" 2>/dev/null && fail "rotation payload left behind" || pass "no rotation leftovers"

section "a machine's own token: bound to that machine and revocable alone"
MT="$HOME/.config/aivoicebus/machine-tokens/lab"
out=$(deploy/machine-token.sh add lab 2>&1); has "a dry run says what it would do" "dry run only" "$out"; [ ! -e "$MT" ] && pass "and makes nothing" || fail "dry run made a token"
# This is a successful refresh, which can wait for startup's peer/share recovery.
# Give it the operator's readiness budget; the lab's short default still bounds failure scenarios.
out=$(env -u AIVOICEBUS_HEALTH_WAIT deploy/machine-token.sh add lab --apply 2>&1); has "add: the machine gets a token" "lab has its own token" "$out"
[ "$(stat -c %a "$MT")" = 600 ] && pass "its file is mode 600" || fail "machine token mode $(stat -c %a "$MT")"
lacks "and the token is never printed" "$(cat "$MT")" "$out"
for i in 1 2 3 4; do [ "$(code "$MT" "$(url $i)/v1/who")" = 200 ] && pass "node $i accepts it" || fail "node $i rejects the machine token"; done
M=$(AIVOICEBUS_ME=lab/agent AIVOICEBUS_URL="$(url 1)" AIVOICEBUS_TOKEN="$(cat "$MT")" "$NEW" send --to lab/reader --queue "from the machine itself" 2>&1); has "it sends as its own machine" "^sent " "$M"
before=$(cat "$TOKEN_FILE" "$MT" | sha256sum; ls -A "$HOME/.config/aivoicebus")
out=$(AIVOICEBUS_BIN="$NEW" deploy/rotate-token.sh --check 2>&1); rc=$?
[ $rc = 0 ] && has "rotate-token --check: every client machine is on its own token, so a rotation cuts nobody off" "no machine would be cut off" "$out" || fail "rotate-token --check exit $rc: $out"
has "and the report shows lab on its machine token" "^  lab .* machine  *made" "$out"
M=$(AIVOICEBUS_ME=labtwo/agent AIVOICEBUS_URL="$(url 2)" AIVOICEBUS_TOKEN="$(tok)" "$NEW" send --to lab/reader --queue "from a machine on the shared token" 2>&1); has "a machine sends with the shared token" "^sent " "$M"
out=$(AIVOICEBUS_BIN="$NEW" deploy/rotate-token.sh --check 2>&1); rc=$?
[ $rc = 1 ] && has "rotate-token --check refuses, naming the machine on the shared token" "would cut off.*labtwo" "$out" || fail "rotate-token --check exit $rc: $out"
[ "$before" = "$(cat "$TOKEN_FILE" "$MT" | sha256sum; ls -A "$HOME/.config/aivoicebus")" ] && pass "rotate-token --check changes no file" || fail "rotate-token --check changed a file"
M=$(AIVOICEBUS_ME=other/agent AIVOICEBUS_URL="$(url 1)" AIVOICEBUS_TOKEN="$(cat "$MT")" "$NEW" send --to lab/reader --queue "pretending to be another machine" 2>&1); has "it cannot send as another machine" "may only act as lab" "$M"
M=$(AIVOICEBUS_ME=other/agent AIVOICEBUS_URL="$(url 2)" AIVOICEBUS_TOKEN="$(cat "$MT")" "$NEW" inbox --full 2>&1); has "or read another machine's mail" "may only act as lab" "$M"
eventually "its message replicates (nodes talk with the shared token)" 20 bash -c "AIVOICEBUS_ME=lab/reader AIVOICEBUS_URL='$(url 4)' AIVOICEBUS_TOKEN='$(tok)' '$NEW' inbox --all --full | grep -q 'from the machine itself'"
deploy/install.sh --apply --tokens-only n3 >/dev/null 2>&1
[ "$(code "$MT" "$(url 3)/v1/who")" = 200 ] && pass "a re-install keeps the machine token" || fail "machine token lost by a re-install"
out=$(deploy/machine-token.sh list 2>&1); has "list shows it" "lab" "$out"
cp "$MT" "$LAB/old-machine.token"
out=$(deploy/machine-token.sh revoke lab --apply 2>&1); has "revoke: gone from every node" "revoked: no node accepts lab's token" "$out"
for i in 1 2 3 4; do [ "$(code "$LAB/old-machine.token" "$(url $i)/v1/who")" != 200 ] && pass "node $i refuses the revoked token" || fail "node $i still accepts it"; done
[ "$(code "$TOKEN_FILE" "$(url 1)/v1/who")" = 200 ] && pass "the shared token is unaffected" || fail "the shared token broke"
[ ! -e "$MT" ] && pass "the local copy is deleted" || fail "revoked token file left behind"

section "canary rollout: a good release goes to every node"
REL1=$(release_dir new 6.0.1 "$NEW")
out=$(deploy/rollout.sh "$REL1" --unsigned 2>&1); has "a dry run lists the plan" "dry run only" "$out"; [ "$(version_of 1)" = 6.0.0 ] && pass "and changes nothing" || fail "dry run changed node 1"
# shellcheck disable=SC2034 # not read today
before_pid=$(node_pid 2)
out=$(deploy/rollout.sh "$REL1" --unsigned --apply --soak 3 2>&1); rc=$?
[ $rc = 0 ] && pass "rollout exits 0" || { fail "rollout exit $rc"; echo "$out" | tail -25; }
has "the canary soaked" "canary stable" "$out"
for i in 1 2 3 4; do [ "$(version_of $i)" = 6.0.1 ] && pass "node $i runs 6.0.1" || fail "node $i runs $(version_of $i)"; done
[ -x "$LAB/nodes/lab_n1/usr/local/bin/aivoicebus.prev" ] && pass "the previous binary is kept for rollback" || fail "no aivoicebus.prev"

section "canary rollout: a release that will not start is rolled back and stops the rollout"
REL2=$(release_dir broken 6.0.2 "$LAB/bins/broken")
pids=""; for i in 2 3 4; do pids="$pids $(node_pid $i)"; done
out=$(deploy/rollout.sh "$REL2" --unsigned --apply --soak 2 2>&1); rc=$?
[ $rc != 0 ] && pass "rollout exits non-zero" || fail "a broken release 'succeeded'"
has "the canary is rolled back" "ROLLING BACK n1" "$out"; has "and healthy again" "rolled back and healthy" "$out"
has "the rollout says it stopped" "rollout stopped at n1" "$out"
[ "$(version_of 1)" = 6.0.1 ] && pass "the canary runs 6.0.1 again" || fail "the canary runs $(version_of 1)"
now=""; for i in 2 3 4; do now="$now $(node_pid $i)"; done
[ "$pids" = "$now" ] && pass "nodes 2-4 were never touched (same processes)" || fail "other nodes were restarted: $pids -> $now"

section "canary rollout: a release that crash-loops is caught by the soak"
REL3=$(release_dir flapping 6.0.3 "$LAB/bins/flapping")
flap_rollout "$REL3"
[ $rc != 0 ] && pass "rollout exits non-zero" || fail "a flapping release 'succeeded'"
has "the soak noticed the restarts" "restarted [0-9]* -> [0-9]* time" "$out"; has "and rolled the canary back" "rolled back and healthy" "$out"
[ "$(version_of 1)" = 6.0.1 ] && pass "the canary runs 6.0.1 again" || fail "the canary runs $(version_of 1)"

section "canary rollout: a release that starts but is not what it claims is rolled back too"
REL4=$(release_dir mislabelled 6.0.4 "$LAB/bins/real605")   # the manifest says 6.0.4; the binary says 6.0.5
pids=""; for i in 2 3 4; do pids="$pids $(node_pid $i)"; done
out=$(deploy/rollout.sh "$REL4" --unsigned --apply --soak 1 2>&1); rc=$?
[ $rc != 0 ] && pass "rollout exits non-zero" || fail "a mislabelled release 'succeeded'"
has "verification names the mismatch" "version '6.0.5' (want 6.0.4)" "$out"
has "the canary is rolled back" "rolled back and healthy" "$out"
has "the rollout says it stopped" "rollout stopped at n1" "$out"
now=""; for i in 2 3 4; do now="$now $(node_pid $i)"; done
[ "$pids" = "$now" ] && pass "nodes 2-4 were never touched (same processes)" || fail "other nodes were restarted: $pids -> $now"

section "adding a fifth node"
mkdir -p "$LAB/nodes/lab_n5"
before=$(records_of 1)
out=$(AIVOICEBUS_BIN="$NEW" deploy/add-node.sh n5 lab_n5 127.0.0.15 2>&1); has "dry run first" "dry run only" "$out"
grep -q n5 "$LAB/nodes.conf" && fail "dry run edited nodes.conf" || pass "and nodes.conf is untouched"
out=$(AIVOICEBUS_BIN="$NEW" deploy/add-node.sh n5 lab_n5 127.0.0.15 --apply 2>&1); rc=$?
[ $rc = 0 ] && pass "add-node exits 0" || { fail "add-node exit $rc"; echo "$out" | tail -20; }
has "the new node catches up (the log holds a retraction: it is counted by the version vector)" "in step with the others" "$out"
same_as_node1() { [ "$(records_of 5)" = "$(records_of 1)" ]; }
eventually "the new node holds as many records as node 1" 20 same_as_node1
has "and counts the retraction it recovered" "^aivoicebus_retracted_messages 1$" "$(http "$TOKEN_FILE" "$(url 5)/metrics")"
has "the next steps name the network rule" "Network: allow tcp:" "$out"
for i in 1 2 3 4; do grep -q "127.0.0.15" "$LAB/nodes/lab_n$i/etc/aivoicebus/node.env" && pass "node $i lists n5 as a peer" || fail "node $i does not know n5"; done
M=$(AIVOICEBUS_ME=lab/sender AIVOICEBUS_URL="http://127.0.0.15:$PORT" AIVOICEBUS_TOKEN="$(tok)" "$NEW" send --to lab/reader --queue "written on the new node" 2>&1); has "the new node takes writes" "^sent " "$M"
eventually "and its record reaches node 2" 20 bash -c "AIVOICEBUS_ME=lab/reader AIVOICEBUS_URL='$(url 2)' AIVOICEBUS_TOKEN='$(tok)' '$NEW' inbox --all --full | grep -q 'written on the new node'"
out=$(deploy/add-node.sh n5 lab_n6 127.0.0.16 2>&1); [ $? != 0 ] && has "a duplicate name is refused" "already in" "$out" || fail "duplicate node accepted"

section "a mesh that cannot be reached completely is refused, not half-changed"
REL6=$(release_dir v606 6.0.6 "$LAB/bins/real606")
touch "$LAB/nodes/lab_n4/down"
out=$(deploy/rotate-token.sh add --apply 2>&1); rc=$?
[ $rc != 0 ] && has "rotate-token add refuses, naming the node" "cannot reach: n4" "$out" || fail "rotate-token add went ahead with a node down"
[ ! -e "$TOKEN_FILE.next" ] && pass "and made no new token" || fail "a new token was made"
out=$(deploy/machine-token.sh add mx --apply 2>&1); rc=$?
[ $rc != 0 ] && [ ! -e "$HOME/.config/aivoicebus/machine-tokens/mx" ] && has "machine-token add refuses and makes nothing" "cannot reach: n4" "$out" || fail "machine-token add went ahead with a node down"
out=$(deploy/rollout.sh "$REL6" --unsigned --apply 2>&1); rc=$?
[ $rc != 0 ] && has "rollout refuses before touching anything" "cannot reach: n4" "$out" || fail "rollout went ahead with a node down"
[ "$(version_of 1)" = 6.0.1 ] && pass "no node was upgraded" || fail "node 1 runs $(version_of 1)"
out=$(deploy/install.sh --apply --tokens-only n4 2>&1); rc=$?
[ $rc = 3 ] && has "install.sh says it skipped a node and ends with status 3" "NOT DONE: skipped unreachable node(s): n4" "$out" || fail "install.sh exit $rc for an unreachable node"
rm -f "$LAB/nodes/lab_n4/down"

section "the token that gets pushed must be the shared one"
deploy/machine-token.sh add mx --apply >/dev/null 2>&1
MX="$HOME/.config/aivoicebus/machine-tokens/mx"
[ -s "$MX" ] && pass "a machine token exists to misuse" || fail "no machine token"
sum_n1() { sha256sum "$LAB/nodes/lab_n1/etc/aivoicebus/token" | cut -c1-16; }
before=$(sum_n1)
out=$(AIVOICEBUS_TOKEN_FILE="$MX" deploy/install.sh --apply --tokens-only n1 2>&1); rc=$?
[ $rc != 0 ] && has "a machine token in place of the shared token is refused" "same token appears twice" "$out" || fail "a machine token was pushed as the shared token"
head -c 48 /dev/zero | tr '\0' 'z' >"$LAB/stale.token"
out=$(AIVOICEBUS_TOKEN_FILE="$LAB/stale.token" deploy/install.sh --apply --tokens-only n1 2>&1); rc=$?
[ $rc != 0 ] && has "a token the node does not accept is refused" "does not accept" "$out" || fail "a token the node rejects was pushed"
[ "$(sum_n1)" = "$before" ] && pass "node 1's token file is untouched by both" || fail "node 1's token file changed"
out=$(AIVOICEBUS_URL="$(url 1)" AIVOICEBUS_TOKEN="$(cat "$MX")" "$NEW" export --out "$LAB/feed.jsonl" 2>&1); rc=$?
[ $rc != 0 ] && has "a machine token cannot take the whole feed" "machine token" "$out" || fail "a machine token exported the board"
[ ! -e "$LAB/feed.jsonl" ] && pass "and no file was left behind" || fail "export left a file"

section "a revoke that fails half way can be finished"
cp "$LAB/nodes/lab_n3/usr/local/bin/aivoicebus" "$LAB/n3.good"
printf '#!/bin/sh\nexit 1\n' >"$LAB/n3.broken"; install -m 755 "$LAB/n3.broken" "$LAB/nodes/lab_n3/usr/local/bin/aivoicebus"
cp -p "$MX" "$LAB/mx.token"
out=$(deploy/machine-token.sh revoke mx --apply 2>&1); rc=$?
[ $rc != 0 ] && has "revoke reports that it did not finish" "revoke did not finish" "$out" || fail "revoke claimed success with a broken node"
lacks "and does not claim the token is gone" "revoked: no node accepts" "$out"
# shellcheck disable=SC2010 # the test is about a hidden marker name, which a glob would not list
grep -q '^\.revoke-pending-mx$' <<<"$(ls -A "$HOME/.config/aivoicebus/machine-tokens/")" && pass "the token is kept, hidden, until it is finished" || fail "no revoke-pending file"
[ "$(code "$LAB/mx.token" "$(url 1)/v1/who")" != 200 ] && pass "node 1 (done before the failure) refuses it" || fail "node 1 still accepts it"
out=$(deploy/machine-token.sh list 2>&1); has "list says a revoke is unfinished" "revoke unfinished" "$out"
state_before=$(ls -A "$HOME/.config/aivoicebus/machine-tokens/")
out=$(deploy/machine-token.sh revoke mx 2>&1); [ "$state_before" = "$(ls -A "$HOME/.config/aivoicebus/machine-tokens/")" ] && pass "a dry run changes no file names" || fail "a dry run renamed the token file"
install -m 755 "$LAB/n3.good" "$LAB/nodes/lab_n3/usr/local/bin/aivoicebus"   # the node is repaired
out=$(deploy/machine-token.sh revoke mx --apply 2>&1); rc=$?
[ $rc = 0 ] && has "running it again finishes the job" "revoked: no node accepts mx's token any more" "$out" || { fail "revoke did not resume (exit $rc)"; echo "$out" | tail -8; }
for i in 1 2 3 4 5; do [ "$(code "$LAB/mx.token" "$(url $i)/v1/who")" != 200 ] && pass "node $i refuses the revoked token" || fail "node $i still accepts it"; done
# shellcheck disable=SC2010 # as above: hidden marker names
grep -q revoke <<<"$(ls -A "$HOME/.config/aivoicebus/machine-tokens/")" && fail "revoke leftovers" || pass "no leftovers"

section "a deploying machine that is behind takes no machine's token away"
deploy/machine-token.sh add hubx --apply >/dev/null 2>&1
HX="$HOME/.config/aivoicebus/machine-tokens/hubx"
[ -s "$HX" ] && pass "a token made on this machine" || fail "no hubx token"
node_sums() { for i in 1 2 3 4 5; do sha256sum "$LAB/nodes/lab_n$i/etc/aivoicebus/token"; done; }
BEHIND="$LAB/behind"; mkdir -p "$BEHIND" # another admin's folder, from before hubx
before=$(node_sums)
out=$(AIVOICEBUS_MACHINE_TOKENS_DIR="$BEHIND" deploy/install.sh --apply --tokens-only n1 2>&1); rc=$?
[ $rc != 0 ] && has "a rollout that would drop a token is refused, naming node and machine" "n1: hubx (missing)" "$out" || fail "a token was dropped (exit $rc)"
has "every node is asked, not only the one being written" "n5: hubx (missing)" "$out"
lacks "and no token is printed" "$(cat "$HX")" "$out"
out=$(AIVOICEBUS_MACHINE_TOKENS_DIR="$BEHIND" deploy/install.sh --tokens-only n1 2>&1); rc=$?
[ $rc != 0 ] && has "a dry run says so too" "hubx (missing)" "$out" || fail "the dry run passed (exit $rc)"
head -c 48 /dev/zero | tr '\0' 'y' >"$BEHIND/hubx"
out=$(AIVOICEBUS_MACHINE_TOKENS_DIR="$BEHIND" deploy/install.sh --apply --tokens-only n1 2>&1); rc=$?
[ $rc != 0 ] && has "an older token under the same name is refused as well" "hubx (different)" "$out" || fail "a token was replaced (exit $rc)"
rm -f "$BEHIND/hubx"
out=$(AIVOICEBUS_FORCE_TOKEN=1 AIVOICEBUS_MACHINE_TOKENS_DIR="$BEHIND" deploy/install.sh --apply --tokens-only n1 2>&1); rc=$?
[ $rc != 0 ] && has "AIVOICEBUS_FORCE_TOKEN does not drop it" "hubx (missing)" "$out" || fail "FORCE_TOKEN dropped a machine token (exit $rc)"
out=$(AIVOICEBUS_MACHINE_TOKENS_DIR="$BEHIND" deploy/machine-token.sh add hubx --apply 2>&1); rc=$?
[ $rc != 0 ] && [ ! -e "$BEHIND/hubx" ] && has "machine-token add does not replace a token made elsewhere" "hubx (missing)" "$out" || fail "add from a machine behind: exit $rc"
out=$(AIVOICEBUS_MACHINE_TOKENS_DIR="$BEHIND" deploy/machine-token.sh add otherx --apply 2>&1); rc=$?
[ $rc != 0 ] && [ ! -e "$BEHIND/otherx" ] && pass "and makes no token for another machine either" || fail "add from a machine behind made otherx (exit $rc)"
[ "$(node_sums)" = "$before" ] && pass "no node's token file changed through all of that" || fail "a node's token file changed"
out=$(AIVOICEBUS_DROP_TOKENS=hubx AIVOICEBUS_MACHINE_TOKENS_DIR="$BEHIND" deploy/install.sh --apply --tokens-only n1 2>&1); rc=$?
[ $rc = 0 ] && [ "$(code "$HX" "$(url 1)/v1/who")" != 200 ] && pass "named in AIVOICEBUS_DROP_TOKENS it goes" || fail "AIVOICEBUS_DROP_TOKENS did not drop it (exit $rc)"
out=$(deploy/install.sh --apply --tokens-only n1 2>&1); rc=$?
[ $rc = 0 ] && [ "$(code "$HX" "$(url 1)/v1/who")" = 200 ] && pass "the machine that keeps it puts it back" || fail "not restored (exit $rc)"
out=$(deploy/machine-token.sh revoke hubx --apply 2>&1); rc=$?
[ $rc = 0 ] && has "a revoke from the machine that keeps it is not held up" "revoked: no node accepts hubx's token" "$out" || { fail "revoke exit $rc"; echo "$out" | tail -8; }

section "a node that loads its token file as an encrypted credential"
cp "$LAB/nodes.conf" "$LAB/nodes.conf.std"
N4="$LAB/nodes/lab_n4"; CRED="$N4/etc/credstore.encrypted/alt.cred"; UNITS="$N4/etc/systemd/system"
creds() { LAB_ROOT="$N4" systemd-creds "$@"; }
takes() { [ "$(code "$1" "$(url "$2")/v1/who")" = 200 ]; }
cp -p "$N4/etc/aivoicebus/token" "$LAB/n4.token" # put back at the end, whatever this section left in the credential
nodectl 4 stop
mkdir -p "${CRED%/*}"
creds encrypt --name=token "$N4/etc/aivoicebus/token" "$CRED"
rm -f "$N4/etc/aivoicebus/token"
sed 's#^LoadCredential=token:.*#LoadCredentialEncrypted=token:/etc/credstore.encrypted/alt.cred#' "$UNITS/aivoicebus.service" >"$UNITS/aivoicebus-cred.service"
nodectl 4 start aivoicebus-cred
eventually "it serves with the token file from its credential" 15 takes "$TOKEN_FILE" 4
sed 's#^n4:lab_n4:127.0.0.14$#& unit=aivoicebus-cred health=127.0.0.14:7777 tokencred=/etc/credstore.encrypted/alt.cred#' "$LAB/nodes.conf.std" >"$LAB/nodes.conf"

out=$(deploy/install.sh --tokens-only n4 2>&1); has "the plan says the credential is written" "into the encrypted credential /etc/credstore.encrypted/alt.cred" "$out"
out=$(deploy/machine-token.sh add mc --apply 2>&1); rc=$?
MC="$HOME/.config/aivoicebus/machine-tokens/mc"
[ $rc = 0 ] && has "a token is added through every node" "mc has its own token" "$out" || { fail "add with a credential node (exit $rc)"; echo "$out" | tail -12; }
takes "$MC" 4 && pass "the node with the credential takes it" || fail "the credential node refuses the new token"
takes "$MC" 5 && pass "and so does the node after it" || fail "the node after it did not get the token"
[ ! -e "$N4/etc/aivoicebus/token" ] && pass "no plain token file is written there" || fail "a plain token file appeared"
grep -qF "$(cat "$MC")" "$CRED" && fail "the credential holds the token in plain text" || pass "and the credential holds it encrypted"
[ -s "$CRED.prev" ] && pass "the old credential is kept beside it" || fail "no old credential kept"

# the guard reads the credential: a token only that node holds is seen, and only there
{ creds decrypt --name=token "$CRED" -; echo "byhand:$(head -c 48 /dev/zero | tr '\0' 'z')"; } >"$LAB/byhand"
creds encrypt --name=token "$LAB/byhand" "$CRED"
before=$(sha256sum "$CRED")
out=$(deploy/install.sh --apply --tokens-only n1 2>&1); rc=$?
[ $rc != 0 ] && has "a token only that node holds stops a write anywhere" "n4: byhand (missing)" "$out" || fail "a token added by hand was not seen (exit $rc): $out"
lacks "and no other node is named for it" "n1: byhand" "$out"
[ "$(sha256sum "$CRED")" = "$before" ] && pass "and its credential is not touched" || fail "the credential changed"
out=$(AIVOICEBUS_DROP_TOKENS=byhand deploy/install.sh --apply --tokens-only n4 2>&1); rc=$?
[ $rc = 0 ] && pass "named in AIVOICEBUS_DROP_TOKENS it goes" || { fail "drop from the credential (exit $rc)"; echo "$out" | tail -8; }

cp -p "$CRED" "$LAB/cred.good"; echo broken >"$CRED"
out=$(deploy/install.sh --apply --tokens-only n1 2>&1); rc=$?
[ $rc != 0 ] && has "a credential that cannot be read stops the run" "could not check which tokens n4 holds" "$out" || fail "an unreadable credential passed (exit $rc)"
cp -p "$LAB/cred.good" "$CRED"

touch "$N4/break-credential"
before=$(sha256sum "$CRED")
out=$(AIVOICEBUS_HEALTH_WAIT=5 deploy/install.sh --apply --tokens-only n4 2>&1); rc=$?
rm -f "$N4/break-credential"
[ $rc != 0 ] && has "a node that does not come back gets its old credential again" "previous token credential restored" "$out" || fail "a broken credential was left (exit $rc): $out"
[ "$(sha256sum "$CRED")" = "$before" ] && takes "$MC" 4 && pass "and serves with it" || fail "it does not serve with the old credential"

cp "$CRED" "${CRED%/*}/other.cred"
sed 's#alt\.cred#other.cred#' "$LAB/nodes.conf" >"$LAB/other.conf"
before=$(sha256sum "$CRED" "${CRED%/*}/other.cred")
out=$(AIVOICEBUS_NODES_CONF="$LAB/other.conf" deploy/install.sh --apply --tokens-only n4 2>&1); rc=$?
[ $rc = 3 ] && has "a file the unit does not load is not written" "does not load" "$out" || fail "wrong tokencred= (exit $rc): $out"
[ "$(sha256sum "$CRED" "${CRED%/*}/other.cred")" = "$before" ] && pass "and nothing changes" || fail "wrong tokencred= changed the node"
printf 'n4:lab_n4:127.0.0.14 tokencred=/etc/credstore.encrypted/alt.cred\n' >"$LAB/wrong.conf"
out=$(AIVOICEBUS_NODES_CONF="$LAB/wrong.conf" deploy/install.sh --tokens-only 2>&1); rc=$?
[ $rc = 2 ] && has "tokencred= without unit= is refused" "tokencred= and no unit=" "$out" || fail "tokencred= without unit= (exit $rc): $out"
out=$(AIVOICEBUS_BIN="$NEW" deploy/install.sh --apply n4 2>&1); rc=$?
[ $rc = 3 ] && has "a full install still leaves such a node alone" "only --binary-only upgrades it" "$out" || fail "full install on a credential node (exit $rc): $out"

cp -p "$MC" "$LAB/mc.token"
out=$(deploy/machine-token.sh revoke mc --apply 2>&1); rc=$?
[ $rc = 0 ] && has "a revoke finishes with no step by hand" "revoked: no node accepts mc's token" "$out" || { fail "revoke with a credential node (exit $rc)"; echo "$out" | tail -12; }
[ "$(code "$LAB/mc.token" "$(url 4)/v1/who")" = 401 ] && pass "the node with the credential refuses the token" || fail "the credential node still takes it"

# n4 goes back to the usual unit for the sections below
cp -p "$LAB/n4.token" "$N4/etc/aivoicebus/token"
nodectl 4 stop aivoicebus-cred
rm -f "$UNITS/aivoicebus-cred.service"; rm -rf "${CRED%/*}"
cp "$LAB/nodes.conf.std" "$LAB/nodes.conf"
nodectl 4 start
eventually "n4 is back under the usual unit" 15 takes "$TOKEN_FILE" 4

section "a canary's earlier restart does not fail a good release"
prior_release=$(version_of 1)
[ -n "$prior_release" ] || { fail "the canary has no known release before the induced restart"; exit 1; }
kill -KILL "$(serve_pid 1)"
restarted_once() { [ "$(cat "$LAB/nodes/lab_n1/run/nrestarts" 2>/dev/null)" = 1 ]; }
eventually "the supervisor restarted node 1 once" 10 restarted_once
# The supervisor increments its restart count before starting the process. The
# good-release test must start with an authenticated, peer-ready canary again.
canary_ready_for_rollout() {
  restarted_once && ( . deploy/ops.sh
    is_shared_token "$TOKEN_FILE" 127.0.0.11 &&
      AIVOICEBUS_VERIFY_WAIT=1 verify_node 127.0.0.11 "$TOKEN_FILE" "$prior_release"
  ) >/dev/null 2>&1
}
ready=""
for _ in $(seq 1 40); do canary_ready_for_rollout && { ready=1; break; }; sleep 1; done
[ -n "$ready" ] && pass "the restarted canary is on its prior release with peer links and shared auth" || { fail "the restarted canary is not ready for a good rollout"; exit 1; }
out=$(deploy/rollout.sh "$REL6" --unsigned --apply --soak 3 2>&1); rc=$?
[ $rc = 0 ] && pass "the rollout succeeds (the baseline is taken after the install)" || { fail "rollout exit $rc"; echo "$out" | tail -15; }
has "the canary soaked" "canary stable" "$out"
for i in 1 2 3 4 5; do [ "$(version_of $i)" = 6.0.6 ] && pass "node $i runs 6.0.6" || fail "node $i runs $(version_of $i)"; done

section "running the same rollout again changes nothing"
pids=""; for i in 1 2 3 4 5; do pids="$pids $(node_pid $i)"; done
out=$(deploy/rollout.sh "$REL6" --unsigned --apply --soak 2 2>&1); rc=$?
[ $rc = 0 ] && pass "exit 0" || fail "exit $rc"
[ "$(printf '%s' "$out" | grep -c 'already on 6.0.6')" = 5 ] && pass "every node is skipped" || { fail "not every node was skipped"; echo "$out" | tail -12; }
now=""; for i in 1 2 3 4 5; do now="$now $(node_pid $i)"; done
[ "$pids" = "$now" ] && pass "and not one was restarted" || fail "nodes were restarted: $pids -> $now"

section "the soak is a whole number of seconds"
for bad in 30s 0 -5; do
  out=$(deploy/rollout.sh "$REL6" --unsigned --apply --soak "$bad" 2>&1); rc=$?
  [ $rc = 2 ] && has "--soak '$bad' is a usage error" "whole number of seconds" "$out" || fail "--soak '$bad' exit $rc"
done

section "release.sh signs what the binaries are, at their commit, not what the checkout says"
G="$LAB/relrepo"; mkdir -p "$G/scripts"; cp scripts/release.sh scripts/compat-record.sh "$G/scripts/"
printf '%s\n' "# lab fixture: the releases a signed release must have been checked against" 0.6.0 0.6.1 0.6.2 0.7.0 0.8.1 >"$G/scripts/compat-releases.txt"
git -C "$G" init -q && git -C "$G" config user.email lab@lab.invalid && git -C "$G" config user.name lab
echo 1.2.3 >"$G/VERSION"; git -C "$G" add -A && git -C "$G" commit -qm "release 1.2.3"
C1=$(git -C "$G" rev-parse HEAD); S1=$(git -C "$G" rev-parse --short=9 HEAD)
echo 1.3.0 >"$G/VERSION"; git -C "$G" commit -qam "another session bumps VERSION"   # main moved on after the build
stamped() { CGO_ENABLED=0 go build -buildvcs=false -trimpath -ldflags="-s -w -X $PKG.Release=$1 -X $PKG.Commit=$2" -o "$3" . ; }
stamped 1.2.3 "$S1" "$LAB/bins/r123" && stamped 1.3.0 "$S1" "$LAB/bins/r130" && stamped 1.2.3 "$S1-dirty" "$LAB/bins/rdirty" &&
  stamped 1.2.3 0123abcde "$LAB/bins/rforeign" || { echo "build failed"; exit 1; }
relset() { # relset <dir> <binary for linux-amd64> [binary for darwin-amd64]
  mkdir -p "$1"; cp "$2" "$1/aivoicebus-linux-amd64"; cp "$2" "$1/aivoicebus-darwin-arm64"; cp "${3:-$2}" "$1/aivoicebus-darwin-amd64"
}
rel() { "$G/scripts/release.sh" "$@" 2>&1; }
relset "$LAB/s-ok" "$LAB/bins/r123"
has "stamp reads the release and the full commit from the binaries" "^1.2.3 $C1$" "$(rel stamp "$LAB/s-ok")"
"$LAB/bins/r123" release keygen --no-passphrase >/dev/null 2>&1   # a throwaway key in the lab's HOME (plain: nobody is here to type a passphrase)
T1=$(git -C "$G" rev-parse "$C1^{tree}")
SHA1=$(scripts/compat-record.sh sha "$LAB/s-ok/aivoicebus-linux-amd64")
# mkrec <file> [key=value overrides...]: a record that passes for s-ok, with some fields changed
mkrec() {
  local f=$1; shift
  { echo "commit=$C1"; echo "tree=$T1"; echo "binary_sha256=$SHA1"; echo "result=pass"; echo "checks=120"; echo "scenarios=10"
    echo "old=0.6.0 0.6.1 0.6.2 0.7.0 0.8.1"; } >"$f"
  local kv k
  for kv in "$@"; do k=${kv%%=*}; sed "s/^$k=.*/$kv/" "$f" >"$f.n" && mv "$f.n" "$f"; done
}
refused() { # refused <what> <pattern> <dir>
  out=$(rel sign "$3"); [ $? != 0 ] && has "$1" "$2" "$out" || fail "$1: signed anyway"
  [ ! -e "$3/manifest.json" ] && pass "and nothing is signed" || fail "a manifest was written: $1"
}
echo 0.8.1 >"$G/scripts/compat-releases.txt" # a signer's edited checkout must not weaken the gate: the list is read from the signed commit
refused "sign refuses a release the mixed-version gate has not passed" "mixed-version gate has not passed" "$LAB/s-ok"
mkrec "$LAB/s-ok/compat-pass.txt" result=fail;                refused "a record that says fail does not count" "does not say result=pass" "$LAB/s-ok"
mkrec "$LAB/s-ok/compat-pass.txt" commit="$(git -C "$G" rev-parse HEAD)"; refused "a pass for another commit does not count" "is for commit" "$LAB/s-ok"
mkrec "$LAB/s-ok/compat-pass.txt" tree=0123456789012345678901234567890123456789; refused "a pass for another tree does not count" "is for tree" "$LAB/s-ok"
mkrec "$LAB/s-ok/compat-pass.txt" binary_sha256=0000000000000000000000000000000000000000000000000000000000000000; refused "a pass for another binary does not count" "tested a binary" "$LAB/s-ok"
mkrec "$LAB/s-ok/compat-pass.txt" "old=0.8.1";                refused "a run against only the newest old release does not count" "did not include release 0.6.0" "$LAB/s-ok"
mkrec "$LAB/s-ok/compat-pass.txt" checks=9;                   refused "a run with too few checks does not count" "the record has '9' checks" "$LAB/s-ok"
mkrec "$LAB/s-ok/compat-pass.txt" scenarios=3;                refused "a truncated run does not count" "has '3' scenarios" "$LAB/s-ok"
for bad in 0 false " " "short" "$(printf '\001\002\003\004\005\006\007\010\011\012\013\014')"; do
  out=$(AIVOICEBUS_SKIP_COMPAT="$bad" rel sign "$LAB/s-ok"); [ $? != 0 ] && has "override '$(printf '%s' "$bad" | tr -d '[:cntrl:]')' is not a reason" "is a reason, at least 10" "$out" || fail "override '$bad' signed"
done
[ ! -e "$LAB/s-ok/manifest.json" ] && pass "and nothing is signed" || fail "a manifest was written for a non-reason override"
relset "$LAB/s-skip" "$LAB/bins/r123"
# (the lab's throwaway key is not the compiled-in one, so `release verify` ends sign with an error
# after the manifest is written; like the other sign checks here, look at what it did, not its exit code)
out=$(AIVOICEBUS_SKIP_COMPAT="  the gate host is down; rolling back a bad release  " rel sign "$LAB/s-skip")
has "the documented override signs" "packed and signed release 1.2.3" "$out"
has "and warns loudly, with the reason" "WARNING: signing release 1.2.3 WITHOUT a compat.sh pass for commit $S1" "$out"
has "the reason is printed, trimmed" "reason given (AIVOICEBUS_SKIP_COMPAT): the gate host is down; rolling back" "$out"
has "the waiver is written into the release dir" "commit=$C1 waived compat gate .*: the gate host is down" "$(cat "$LAB/s-skip/OVERRIDES" 2>/dev/null)"
echo "lab notes" >"$LAB/notes.md"
out=$(NOTES="$LAB/notes.md" rel github "$LAB/s-skip")
has "github puts the waiver at the top of the release notes" "^\*\*Mixed-version gate WAIVED:\*\* .*the gate host is down" "$(head -1 "$LAB/gh.notes" 2>/dev/null)"
has "above the notes themselves" "lab notes" "$(cat "$LAB/gh.notes" 2>/dev/null)"
has "the waiver file is attached to the release" "/s-skip/OVERRIDES$" "$(cat "$LAB/gh.args" 2>/dev/null)"
rm -f "$LAB/gh.args" "$LAB/gh.notes"
relset "$LAB/s-nogate" "$LAB/bins/r123"; cp "$LAB/s-skip/manifest.json" "$LAB/s-skip/manifest.sig" "$LAB/s-nogate/"
out=$(NOTES="$LAB/notes.md" rel github "$LAB/s-nogate"); [ $? != 0 ] && has "github refuses a release dir with neither a record nor a waiver" "no passing compat record and no recorded waiver" "$out" || fail "github released without a gate"
[ ! -e "$LAB/gh.args" ] && pass "and gh was never called" || fail "gh was called for an ungated release"
mkrec "$LAB/s-ok/compat-pass.txt"
scripts/compat-record.sh check "$LAB/s-ok/compat-pass.txt" "$C1" "$T1" "$SHA1" 0.6.0 0.8.1 >/dev/null 2>&1 && pass "a record for the binaries' code passes the check" || fail "a good record was refused"
# the writer: compat.sh's begin and finish, in a scratch repo (a stub for a compat run)
F="$LAB/finrepo"; mkdir -p "$F"; git -C "$F" init -q && git -C "$F" config user.email lab@lab.invalid && git -C "$F" config user.name lab
echo x >"$F/f"; git -C "$F" add -A && git -C "$F" commit -qm one; printf 'bin' >"$LAB/finbin"
cr() { (cd "$F" && "$OLDPWD/scripts/compat-record.sh" "$@" 2>&1); }
echo stale >"$LAB/fin.rec"; cr begin "$LAB/fin.rec"
[ ! -e "$LAB/fin.rec" ] && pass "begin removes a stale record" || fail "a stale record survived begin"
echo dirty >>"$F/f"
out=$(cr finish "$LAB/fin.rec" 0 60 10 "$LAB/finbin" 0.8.1); [ $? != 0 ] && [ ! -e "$LAB/fin.rec" ] && has "a dirty tree never produces a record" "uncommitted changes" "$out" || fail "a record for a dirty tree: $out"
git -C "$F" checkout -q f
out=$(cr finish "$LAB/fin.rec" 2 60 10 "$LAB/finbin" 0.8.1); [ $? != 0 ] && [ ! -e "$LAB/fin.rec" ] && has "a run with failures writes none" "2 failing checks" "$out" || fail "a record for a failed run: $out"
out=$(cr finish "$LAB/fin.rec" 0 60 10 "$LAB/finbin" 0.7.0 0.8.1); rc=$?
[ $rc = 0 ] && has "a clean full pass writes the record" "^commit=$(git -C "$F" rev-parse HEAD)$" "$(cat "$LAB/fin.rec")" || fail "no record for a clean pass: $out"
has "with the tree" "^tree=$(git -C "$F" rev-parse 'HEAD^{tree}')$" "$(cat "$LAB/fin.rec")"
has "the binary's sha256" "^binary_sha256=$(scripts/compat-record.sh sha "$LAB/finbin")$" "$(cat "$LAB/fin.rec")"
has "and the releases it ran against" "^old=0.7.0 0.8.1$" "$(cat "$LAB/fin.rec")"
rm -rf "$F/.git"
out=$(cr finish "$LAB/fin2.rec" 0 60 10 "$LAB/finbin" 0.8.1); [ $? != 0 ] && has "without .git the commit and tree must be passed" "pass COMPAT_COMMIT and COMPAT_TREE" "$out" || fail "a record without git: $out"
out=$(cd "$F" && COMPAT_COMMIT="$C1" "$OLDPWD/scripts/compat-record.sh" finish "$LAB/fin2.rec" 0 60 10 "$LAB/finbin" 0.8.1 2>&1); [ $? != 0 ] && [ ! -e "$LAB/fin2.rec" ] && pass "a commit alone is not enough" || fail "COMPAT_COMMIT without a tree: $out"
out=$(cd "$F" && COMPAT_COMMIT="$C1" COMPAT_TREE="$T1" "$OLDPWD/scripts/compat-record.sh" finish "$LAB/fin2.rec" 0 60 10 "$LAB/finbin" 0.8.1 2>&1); [ $? = 0 ] && has "COMPAT_COMMIT with COMPAT_TREE records both" "^tree=$T1$" "$(cat "$LAB/fin2.rec")" || fail "no record with both: $out"
# compat.sh itself removes the stale record first (relative to where it is run) and writes nothing when it dies early
mkdir -p "$LAB/cwd"; echo stale >"$LAB/cwd/stale.rec"
out=$(cd "$LAB/cwd" && "$REPO/scripts/compat.sh" --new "$LAB/bins/r123" --record stale.rec --dir "$LAB/nodir" --old 0.9.9 2>&1); rc=$?
[ $rc != 0 ] && [ ! -e "$LAB/cwd/stale.rec" ] && [ ! -e "$REPO/stale.rec" ] && pass "compat.sh removes a stale record (relative to the caller's directory) and a failed run writes none" || fail "compat.sh left a record or failed oddly (rc $rc): $out"
out=$(rel sign "$LAB/s-ok")
has "sign says the checkout's VERSION is not what it signs" "VERSION says 1.3.0; signing what the binaries are: 1.2.3" "$out"
has "the manifest says the binaries' release" '"version": "1.2.3"' "$(cat "$LAB/s-ok/manifest.json" 2>/dev/null)"
has "and their commit" "\"commit\": \"$S1\"" "$(cat "$LAB/s-ok/manifest.json" 2>/dev/null)"
echo "lab notes" >"$LAB/notes.md"
out=$(NOTES="$LAB/notes.md" rel github "$LAB/s-ok")
has "github names the release after the binaries" "^v1.2.3$" "$(cat "$LAB/gh.args" 2>/dev/null)"
has "and attaches the pass record" "/compat-pass.txt$" "$(cat "$LAB/gh.args" 2>/dev/null)"
has "and says in the notes that the gate passed" "^Mixed-version gate: passed" "$(head -1 "$LAB/gh.notes" 2>/dev/null)"
[ ! -e "$LAB/s-ok/OVERRIDES" ] && pass "no waiver is left in a gated release dir" || fail "OVERRIDES in a gated release"
has "and creates it at their full commit" "^$C1$" "$(sed -n '/^--target$/{n;p}' "$LAB/gh.args" 2>/dev/null)"
lacks "never at main" "^main$" "$(cat "$LAB/gh.args" 2>/dev/null)"
rm -f "$LAB/gh.args" "$LAB/gh.notes"
relset "$LAB/s-mixed" "$LAB/bins/r123" "$LAB/bins/new"
out=$(rel sign "$LAB/s-mixed"); [ $? != 0 ] && has "binaries built apart are refused" "were not built together" "$out" || fail "mixed binaries signed"
[ ! -e "$LAB/s-mixed/manifest.json" ] && pass "and nothing is signed" || fail "a manifest was written for mixed binaries"
relset "$LAB/s-ver" "$LAB/bins/r130"
out=$(rel sign "$LAB/s-ver"); [ $? != 0 ] && has "a release number VERSION at the commit does not say is refused" "VERSION at their commit $S1 says 1.2.3" "$out" || fail "1.3.0 stamped on a 1.2.3 commit was signed"
relset "$LAB/s-dirty" "$LAB/bins/rdirty"
out=$(rel sign "$LAB/s-dirty"); [ $? != 0 ] && has "a dirty build is refused" "not a clean commit" "$out" || fail "a dirty build was signed"
relset "$LAB/s-dirty2" "$LAB/bins/r123" "$LAB/bins/rdirty"   # only the darwin-amd64 slot was built from a modified tree
out=$(rel sign "$LAB/s-dirty2"); [ $? != 0 ] && has "a dirty binary in a slot that cannot run here is refused too" "darwin-amd64 was built from a modified tree" "$out" || fail "a dirty non-host binary was signed"
[ ! -e "$LAB/s-dirty2/manifest.json" ] && pass "and nothing is signed" || fail "a manifest was written with a dirty binary in it"
relset "$LAB/s-foreign" "$LAB/bins/rforeign"
out=$(rel sign "$LAB/s-foreign"); [ $? != 0 ] && has "a commit this checkout lacks is refused (fetch first)" "is not in this checkout" "$out" || fail "an unknown commit went to github"
relset "$LAB/s-mis" "$LAB/bins/r123"   # 1.2.3 binaries under a manifest packed as 1.3.0: the incident
"$LAB/bins/r123" release pack --dir "$LAB/s-mis" --version 1.3.0 >/dev/null 2>&1
out=$(NOTES="$LAB/notes.md" rel github "$LAB/s-mis"); [ $? != 0 ] && has "a manifest that disagrees with the binaries is refused" "the manifest says release '1.3.0'" "$out" || fail "a mislabelled manifest went to github"
[ ! -e "$LAB/gh.args" ] && pass "and gh was never called for a refused release" || fail "gh was called: $(cat "$LAB/gh.args")"

section "release.sh: the first release has no older one to test against, and attach signs a draft, never a published release"
G2="$LAB/relrepo2"; mkdir -p "$G2/scripts"; cp scripts/release.sh scripts/compat-record.sh "$G2/scripts/"
printf '%s\n' "# no older release exists yet" >"$G2/scripts/compat-releases.txt"
git -C "$G2" init -q && git -C "$G2" config user.email lab@lab.invalid && git -C "$G2" config user.name lab
echo 1.2.3 >"$G2/VERSION"; git -C "$G2" add -A && git -C "$G2" commit -qm "the first release"
S2=$(git -C "$G2" rev-parse --short=9 HEAD)
stamped 1.2.3 "$S2" "$LAB/bins/first" || { echo "build failed"; exit 1; }
rel2() { "$G2/scripts/release.sh" "$@" 2>&1; }
relset "$LAB/s-first" "$LAB/bins/first"
out=$(rel2 sign "$LAB/s-first")
has "a first release signs with no compat record" "mixed-version gate not applicable: no release older than 1.2.3" "$out"
has "and is packed" "packed and signed release 1.2.3" "$out"
[ ! -e "$LAB/s-first/OVERRIDES" ] && pass "without any waiver on file" || fail "a waiver was written for a release that needed none"
rm -f "$LAB/gh.args" "$LAB/gh.notes" "$LAB/gh.calls"
out=$(NOTES="$LAB/notes.md" rel2 github "$LAB/s-first")
has "github says the gate is not applicable, not passed" "^Mixed-version gate: not applicable .no older release.\." "$(head -1 "$LAB/gh.notes" 2>/dev/null)"
rm -f "$LAB/gh.args" "$LAB/gh.notes" "$LAB/gh.calls"

rel sums "$LAB/s-ok" >/dev/null
has "sums writes one line per binary" "^3$" "$(wc -l <"$LAB/s-ok/SHA256SUMS" | tr -d ' ')"
has "sorted by name, in the shape sha256sum prints" "  aivoicebus-darwin-amd64$" "$(sed -n 1p "$LAB/s-ok/SHA256SUMS")"
has "and it is the same file every time" "^$(cat "$LAB/s-ok/SHA256SUMS" | sha256sum | cut -d' ' -f1)$" "$(rel sums "$LAB/s-ok" >/dev/null; sha256sum <"$LAB/s-ok/SHA256SUMS" | cut -d' ' -f1)"
printf 'aivoicebus-darwin-amd64\naivoicebus-darwin-arm64\naivoicebus-linux-amd64\nSHA256SUMS\n' >"$LAB/gh.assets"
cp "$LAB/s-ok/SHA256SUMS" "$LAB/gh.sums"
attach() { NOTES="$LAB/notes.md" rel attach "$@"; }
uploaded() { grep -c '^release upload ' "$LAB/gh.calls" 2>/dev/null || true; }
rm -f "$LAB/gh.isdraft" "$LAB/gh.calls"
out=$(attach "$LAB/s-ok"); [ $? != 0 ] && has "attach refuses when CI has built no release" "no release v1.2.3 .* push the tag" "$out" || fail "attach without a draft succeeded"
[ "$(uploaded)" = 0 ] && pass "and uploaded nothing" || fail "uploaded without a draft"
echo false >"$LAB/gh.isdraft"; rm -f "$LAB/gh.calls"
out=$(attach "$LAB/s-ok" --publish); [ $? != 0 ] && has "attach never touches a published release, even with --publish" "is not a draft" "$out" || fail "attach edited a published release"
[ "$(uploaded)" = 0 ] && ! grep -q 'draft=false' "$LAB/gh.calls" && pass "and uploaded and published nothing" || fail "gh was used on a published release: $(cat "$LAB/gh.calls")"
echo true >"$LAB/gh.isdraft"
out=$(attach "$LAB/s-ok" --bogus); [ $? != 0 ] && has "an unknown option is refused" "unknown option --bogus" "$out" || fail "attach took --bogus"
printf 'aivoicebus-darwin-amd64\naivoicebus-linux-amd64\n' >"$LAB/gh.assets"; rm -f "$LAB/gh.calls"
out=$(attach "$LAB/s-ok"); [ $? != 0 ] && has "a draft missing a binary you signed is refused" "the draft has no asset aivoicebus-darwin-arm64" "$out" || fail "attach with a missing asset succeeded"
[ "$(uploaded)" = 0 ] && pass "and uploaded nothing" || fail "uploaded with a missing asset"
printf 'aivoicebus-darwin-amd64\naivoicebus-darwin-arm64\naivoicebus-linux-amd64\n' >"$LAB/gh.assets"
echo "0000000000000000000000000000000000000000000000000000000000000000  aivoicebus-linux-amd64" >"$LAB/gh.sums"; rm -f "$LAB/gh.calls"
out=$(attach "$LAB/s-ok"); [ $? != 0 ] && has "binaries that differ from the ones CI built are refused" "you signed something other than what CI built" "$out" || fail "attach accepted different binaries"
[ "$(uploaded)" = 0 ] && pass "and uploaded nothing" || fail "uploaded different binaries"
cp "$LAB/s-ok/SHA256SUMS" "$LAB/gh.sums"; rm -f "$LAB/gh.calls"
out=$(attach "$LAB/s-ok")
has "attach to a matching draft uploads the signature" "^release upload v1.2.3 --repo .*/manifest.json .*/manifest.sig" "$(cat "$LAB/gh.calls" 2>/dev/null)"
has "and the compat record" "/compat-pass.txt" "$(grep '^release upload' "$LAB/gh.calls" 2>/dev/null)"
has "and says the release is still a draft" "still a DRAFT" "$out"
! grep -q 'draft=false' "$LAB/gh.calls" && pass "and does not publish it" || fail "attach published without --publish"
rm -f "$LAB/gh.calls"
out=$(attach "$LAB/s-ok" --publish)
has "--publish takes it out of draft" "^release edit v1.2.3 --repo .* --draft=false" "$(cat "$LAB/gh.calls" 2>/dev/null)"
rm -f "$LAB/gh.args" "$LAB/gh.notes" "$LAB/gh.calls" "$LAB/gh.isdraft" "$LAB/gh.assets" "$LAB/gh.sums"

section "the release lock: one release operation at a time"
lock() { deploy/release-lock.sh "$@" 2>&1; }
LOCKF="$LAB/nodes/lab_n1/etc/aivoicebus/release.lock"
has "status says it is free" "release lock: free" "$(lock status)"
has "alice takes it" "taken by alice" "$(lock take alice "rollout 9.9.9")"
[ -s "$LOCKF" ] && pass "the lock lives on the first node of nodes.conf" || fail "no lock file on n1"
out=$(lock status); rc=$?; [ $rc = 3 ] && has "status names the holder and what for" "held by alice .*for 'rollout 9.9.9'" "$out" || fail "status exit $rc: $out"
out=$(lock take bob); rc=$?; [ $rc = 3 ] && has "bob is refused and told who holds it" "held by alice" "$out" || fail "bob took a held lock (exit $rc)"
out=$(lock release bob); rc=$?; [ $rc = 3 ] && pass "bob cannot release alice's lock" || fail "bob released alice's lock (exit $rc)"
REL8=$(release_dir v608 6.0.8 "$LAB/bins/real608")
out=$(deploy/publish-release.sh "$REL8" --apply 2>&1); rc=$?
[ $rc != 0 ] && has "publish-release refuses while it is held" "held by alice" "$out" || fail "publish-release went ahead under alice's lock (exit $rc)"
[ ! -e "$LAB/nodes/lab_n1/srv/aivoicebus-release/manifest.json" ] && pass "and uploaded nothing" || fail "publish uploaded under someone else's lock"
out=$(deploy/rollout.sh "$REL8" --unsigned --apply --soak 1 2>&1); rc=$?
[ $rc != 0 ] && has "rollout refuses while it is held" "held by alice" "$out" || fail "rollout went ahead under alice's lock (exit $rc)"
[ "$(version_of 1)" = 6.0.6 ] && pass "and touched no node" || fail "node 1 runs $(version_of 1)"
out=$(deploy/publish-release.sh "$REL8" --apply --force-lock 2>&1); rc=$?
[ $rc = 0 ] && has "--force-lock takes it over, saying from whom" "TAKEN OVER .*alice" "$out" || fail "publish --force-lock exit $rc"
[ -s "$LAB/nodes/lab_n1/srv/aivoicebus-release/manifest.json" ] && pass "and publishes" || fail "nothing published"
has "and the lock is given back when it ends" "release lock: free" "$(lock status)"

out=$(AIVOICEBUS_LOCK_STALE=0 deploy/release-lock.sh status 2>&1); rc=$?
[ $rc = 2 ] && has "a stale limit under 60 seconds is refused (it would switch the lock off)" "at least 60" "$out" || fail "AIVOICEBUS_LOCK_STALE=0 exit $rc"
touch "$LAB/nodes/lab_n1/down"
out=$(deploy/publish-release.sh "$REL8" --apply 2>&1); rc=$?
[ $rc != 0 ] && has "with the lock node unreachable, publish refuses and says so" "cannot reach n1 (lab_n1), where the release lock lives" "$out" || fail "publish went ahead with the lock node down (exit $rc)"
has "and names the way out" "--force goes on without a lock" "$out"
out=$(deploy/publish-release.sh "$REL8" --apply --force-lock 2>&1); rc=$?
[ $rc = 3 ] && has "--force-lock goes on without a lock, loudly" "WARNING: going on WITHOUT the release lock" "$out" || fail "publish --force-lock exit $rc"
has "and skips the unreachable node, saying it is not done" "not published to: n1" "$out"
rm -f "$LAB/nodes/lab_n1/down"
mkdir -p "$LAB/nodes/lab_n9"; echo "n9:lab_n9:127.0.0.19" >"$LAB/nodes9.conf"
out=$(AIVOICEBUS_NODES_CONF="$LAB/nodes9.conf" deploy/release-lock.sh take carol 2>&1); rc=$?
[ $rc = 4 ] && has "a lock node without /etc/aivoicebus says that, not 'another take in progress'" "has no /etc/aivoicebus" "$out" || fail "no-/etc/aivoicebus exit $rc: $out"
lacks "(and not the misleading message)" "another take" "$out"
has "the lock is still free on node 1" "release lock: free" "$(lock status)"

section "two rollouts at once: the second refuses; a killed one leaves its lock"
deploy/rollout.sh "$REL8" --unsigned --apply --soak 30 >"$LAB/ro-a.log" 2>&1 &
A=$!
eventually "the first rollout reaches the canary's soak" 40 grep -q soaking "$LAB/ro-a.log"
lock_when() { sed -n 's/^when=//p' "$LOCKF"; }
W0=$(lock_when)
when_moved() { [ "$(lock_when)" -gt "$W0" ]; }
eventually "the running rollout renews its lock (a long rollout must not lose it)" 15 when_moved
pids=""; for i in 2 3 4 5; do pids="$pids $(node_pid $i)"; done
out=$(deploy/rollout.sh "$REL8" --unsigned --apply --soak 1 2>&1); rc=$?
[ $rc != 0 ] && has "a second rollout refuses, naming the first" "held by .*:$A (from .*) for 'rollout 6.0.8'" "$out" || fail "a second rollout ran beside the first (exit $rc)"
kill -KILL "$A"; wait "$A" 2>/dev/null
out=$(lock status); rc=$?
[ $rc = 3 ] && has "a rollout killed with -9 leaves its lock, and status shows whose" "held by .*:$A .*for 'rollout 6.0.8'" "$out" || fail "status after a crash (exit $rc): $out"
out=$(deploy/rollout.sh "$REL8" --unsigned --apply --soak 1 2>&1); rc=$?
[ $rc != 0 ] && has "and it still holds off the next rollout" "held by" "$out" || fail "a rollout ran over a dead run's fresh lock"
now=""; for i in 2 3 4 5; do now="$now $(node_pid $i)"; done
[ "$pids" = "$now" ] && pass "nodes 2-5 were never touched" || fail "other nodes were restarted: $pids -> $now"

section "a stale lock is replaced, and the resumed rollout soaks its canary again"
[ "$(version_of 1)" = 6.0.8 ] && pass "the killed rollout had upgraded the canary" || fail "the canary runs $(version_of 1)"
sed -i 's/^when=.*/when=1/' "$LOCKF"   # the dead run last renewed it long ago
out=$(deploy/rollout.sh "$REL8" --unsigned --apply --soak 3 2>&1); rc=$?
[ $rc = 0 ] && pass "the next rollout runs" || { fail "rollout exit $rc"; echo "$out" | tail -15; }
has "it says it replaced a stale lock" "replaced a stale lock" "$out"
has "the canary is already on the release" "already on 6.0.8 with its peers connected: not installed again" "$out"
soak_line=$(printf '%s\n' "$out" | grep -n 'canary stable' | head -1 | cut -d: -f1); n2_line=$(printf '%s\n' "$out" | grep -n '^== n2' | head -1 | cut -d: -f1)
[ -n "$soak_line" ] && [ -n "$n2_line" ] && [ "$soak_line" -lt "$n2_line" ] && pass "and is soaked before any other node is touched" || fail "no soak before n2 (soak line ${soak_line:-none}, n2 line ${n2_line:-none})"
for i in 1 2 3 4 5; do [ "$(version_of $i)" = 6.0.8 ] && pass "node $i runs 6.0.8" || fail "node $i runs $(version_of $i)"; done
has "the lock is free again" "release lock: free" "$(lock status)"

section "a resumed rollout whose canary crash-loops stops before the other nodes"
AIVOICEBUS_BIN="$LAB/bins/flapping" deploy/install.sh --apply n1 >/dev/null 2>&1   # an interrupted run left n1 on it
eventually "n1 is on the flapping release with its peers linked" 30 on_release 1 6.0.3
pids=""; for i in 2 3 4 5; do pids="$pids $(node_pid $i)"; done
# the unit kept beside n1's is from some earlier install: a run that does not install the canary must not put it back
U1="$LAB/nodes/lab_n1/etc/systemd/system/aivoicebus.service"
{ cat "$U1"; echo '# an older unit'; } >"$U1.prev"
flap_rollout "$REL3"
[ $rc != 0 ] && pass "rollout exits non-zero" || fail "a crash-looping canary 'passed'"
if grep -q '^# an older unit' "$U1"; then fail "the forced rollback put an older unit back"; else pass "and leaves the unit this run did not write"; fi
has "the soak saw the restarts" "restarted [0-9]* -> [0-9]* time" "$out"
now=""; for i in 2 3 4 5; do now="$now $(node_pid $i)"; done
[ "$pids" = "$now" ] && pass "nodes 2-5 were never touched" || fail "other nodes were restarted: $pids -> $now"
has "the resumed canary is rolled back to its previous binary" "ROLLING BACK n1" "$out"
n1_runs() { [ "$(version_of 1)" = "$1" ]; }
eventually "and node 1 ends on the old release, not the bad one" 15 n1_runs 6.0.8

section "a resumed canary with no previous binary to go back to says so loudly"
AIVOICEBUS_BIN="$LAB/bins/flapping" deploy/install.sh --apply n1 >/dev/null 2>&1
eventually "n1 is on the flapping release with its peers linked" 30 on_release 1 6.0.3
rm -f "$LAB/nodes/lab_n1/usr/local/bin/aivoicebus.prev"
pids=""; for i in 2 3 4 5; do pids="$pids $(node_pid $i)"; done
flap_rollout "$REL3"
[ $rc != 0 ] && has "rollout exits non-zero and names the problem" "CANNOT ROLL BACK n1" "$out" || fail "rollout 'succeeded' or stayed quiet (exit $rc)"
has "saying the node is still on the bad release" "STILL ON release 6.0.3" "$out"
now=""; for i in 2 3 4 5; do now="$now $(node_pid $i)"; done
[ "$pids" = "$now" ] && pass "nodes 2-5 were never touched" || fail "other nodes were restarted: $pids -> $now"
AIVOICEBUS_BIN="$LAB/bins/real608" deploy/install.sh --apply n1 >/dev/null 2>&1

section "the watcher stops a rollout when a node stops accepting the observer token"
REL9=$(release_dir v609 6.0.9 "$LAB/bins/real609")
deploy/rollout.sh "$REL9" --unsigned --apply --soak 20 >"$LAB/ro-w.log" 2>&1 &
WR=$!
eventually "the rollout reaches the canary's soak" 40 grep -q soaking "$LAB/ro-w.log"
cp "$LAB/nodes/lab_n3/etc/aivoicebus/node.env" "$LAB/n3.env"
sed -i 's/^OBSERVER_ARGS=.*/OBSERVER_ARGS=/' "$LAB/nodes/lab_n3/etc/aivoicebus/node.env"; nodectl 3 restart
pids=""; for i in 2 4 5; do pids="$pids $(node_pid $i)"; done
wait "$WR"; rc=$?; out=$(cat "$LAB/ro-w.log")
[ $rc != 0 ] && pass "the rollout stops" || fail "the rollout went on (exit $rc)"
has "the watcher names the node and the token" "n3 accepted the watch token and now rejects it (HTTP 401)" "$out"
has "the canary being soaked is rolled back" "ROLLING BACK n1" "$out"; lacks "before its soak ends" "canary stable" "$out"
[ "$(version_of 1)" = 6.0.8 ] && pass "the canary runs 6.0.8 again" || fail "the canary runs $(version_of 1)"
now=""; for i in 2 4 5; do now="$now $(node_pid $i)"; done
[ "$pids" = "$now" ] && pass "nodes 2, 4 and 5 were never touched" || fail "other nodes were restarted: $pids -> $now"
has "and the lock is given back" "release lock: free" "$(lock status)"
# n3 still has no observer token. The rollout's final look shares the watcher's state: a node that had
# accepted the token (acc.<node>) and now refuses it is a trip even in a single --once look.
ST2=$(mktemp -d "$LAB/st.XXXXXX"); : >"$ST2/acc.n3"
out=$(deploy/watch.sh --once --expect 6.9.9 --state "$ST2" 2>&1); rc=$?
[ $rc = 3 ] && has "watch --once with the rollout's state catches token loss on a node" "n3 accepted the watch token" "$out" || fail "watch --once with state exit $rc: $out"
# A node that refused at first (or was down) is tracked as soon as it answers, and trips if it then refuses.
ST3=$(mktemp -d "$LAB/st.XXXXXX")
deploy/watch.sh --pid $$ --expect 6.9.9 --trip "$ST3/trip" --state "$ST3" >"$ST3/log" 2>&1 &
WP=$!
sleep 3
[ ! -s "$ST3/trip" ] && pass "a node that never accepted the token is not a trip" || fail "tripped on a node that never accepted: $(cat "$ST3/trip")"
cp "$LAB/n3.env" "$LAB/nodes/lab_n3/etc/aivoicebus/node.env"; nodectl 3 restart
obs_ok() { [ "$(code "$OBS" "$(url 3)/v1/health")" = 200 ]; }
eventually "n3 accepts the observer token again" 15 obs_ok
tracked() { [ -e "$ST3/acc.n3" ]; }
eventually "and the watcher tracks it from the pass it first answered" 10 tracked
sed -i 's/^OBSERVER_ARGS=.*/OBSERVER_ARGS=/' "$LAB/nodes/lab_n3/etc/aivoicebus/node.env"; nodectl 3 restart
tripped() { [ -s "$ST3/trip" ]; }
eventually "so losing the token afterwards trips" 20 tripped
has "naming the node" "n3 accepted the watch token" "$(cat "$ST3/trip" 2>/dev/null)"
kill "$WP" 2>/dev/null; wait "$WP" 2>/dev/null
cp "$LAB/n3.env" "$LAB/nodes/lab_n3/etc/aivoicebus/node.env"; nodectl 3 restart
eventually "n3 accepts the observer token again" 15 obs_ok

section "a watcher that dies stops the rollout instead of leaving it unwatched"
deploy/rollout.sh "$REL9" --unsigned --apply --soak 20 >"$LAB/ro-d.log" 2>&1 &
DR=$!
eventually "the rollout reaches the canary's soak" 40 grep -q soaking "$LAB/ro-d.log"
pkill -KILL -f "deploy/watch.sh --pid $DR"
pids=""; for i in 2 3 4 5; do pids="$pids $(node_pid $i)"; done
wait "$DR"; rc=$?; out=$(cat "$LAB/ro-d.log")
[ $rc != 0 ] && has "the rollout stops and says why" "the watcher process died" "$out" || fail "the rollout went on unwatched (exit $rc)"
has "the node being installed is rolled back" "ROLLING BACK n1" "$out"
eventually "node 1 is back on 6.0.8" 15 n1_runs 6.0.8
now=""; for i in 2 3 4 5; do now="$now $(node_pid $i)"; done
[ "$pids" = "$now" ] && pass "nodes 2-5 were never touched" || fail "other nodes were restarted: $pids -> $now"
has "and the lock is given back" "release lock: free" "$(lock status)"

section "the operator scripts need nothing newer than bash 3.2 (a Mac's /bin/bash)"
out=$(scripts/lint.sh bash3 2>&1); rc=$?
[ $rc = 0 ] && has "no bash 4 construct in deploy/ or release.sh (watch.sh had an associative array)" "no bash 4 constructs" "$out" || fail "lint bash3: $out"

# Last: a quarantined record replicates to every node and stays, so nothing after this can pass verify_node.
section "a quarantined record stops a rollout: the watcher and verify_node"
deploy/rollout.sh "$REL9" --unsigned --apply --soak 25 >"$LAB/ro-q.log" 2>&1 &
QR=$!
eventually "the rollout reaches the canary's soak" 40 grep -q soaking "$LAB/ro-q.log"
nodectl 4 stop   # n4's log gets a record no client writes; it is quarantined when n4 reads it back
printf '{"origin":"labbad","seq":1,"msg":{"id":"bad0000001","from":"lab/x","to":"lab/y","thread":"","body":"x","at":"2026-01-01T00:00:00Z","prio":"loud"}}\n' >>"$LAB/nodes/lab_n4/var/lib/aivoicebus/log.jsonl"
nodectl 4 start
wait "$QR"; rc=$?; out=$(cat "$LAB/ro-q.log")
[ $rc != 0 ] && pass "the rollout stops" || fail "the rollout went on (exit $rc)"
has "the watcher saw the canary's placeholder" "n1 (on 6.0.9) reports quarantined=1" "$out"
has "the canary is rolled back" "rolled back and healthy" "$out"
[ "$(version_of 1)" = 6.0.8 ] && pass "the canary runs 6.0.8 again" || fail "the canary runs $(version_of 1)"
[ "$(health_field 2 quarantined)" = 1 ] && pass "node 2 holds the placeholder too" || fail "node 2 quarantined=$(health_field 2 quarantined)"
# The placeholder is permanent. It must not block the token tools (a leak response) or the next rollout.
ok "verify_node still passes a node that holds one (rotate-token and machine-token use it)" bash -c ". deploy/ops.sh; verify_node 127.0.0.12 '$TOKEN_FILE' 6.0.8"
out=$(deploy/machine-token.sh add mq --apply 2>&1); rc=$?
[ $rc = 0 ] && has "a machine token can still be made" "mq has its own token" "$out" || { fail "machine-token add exit $rc"; echo "$out" | tail -5; }
out=$(deploy/machine-token.sh revoke mq --apply 2>&1); [ $? = 0 ] && pass "and revoked (the leak response works)" || fail "revoke exit: $out"
out=$(deploy/watch.sh --once --expect 6.0.8 2>&1); rc=$?
[ $rc = 3 ] && has "watch.sh --once with no baseline counts from 0, and trips on it" "reports quarantined=1" "$out" || fail "watch --once exit $rc: $out"
has "and passes a release no node runs" "nothing wrong" "$(deploy/watch.sh --once --expect 6.9.9 2>&1)"
REL10=$(release_dir v610 6.1.0 "$LAB/bins/real610")
out=$(deploy/rollout.sh "$REL10" --unsigned --apply --soak 3 2>&1); rc=$?
[ $rc = 0 ] && pass "a rollout after the quarantine succeeds: only an increase stops one" || { fail "rollout exit $rc"; echo "$out" | tail -12; }
for i in 1 2 3 4 5; do [ "$(version_of $i)" = 6.1.0 ] && pass "node $i runs 6.1.0" || fail "node $i runs $(version_of $i)"; done

section "a node taken out of the mesh: the signed node list retires it, and machines stop asking it"
# A copy of nodes.conf as deploy/remove-node.sh --apply leaves it: n4's line becomes a "# removed" line.
grep -qx "n4:lab_n4:127.0.0.14" "$LAB/nodes.conf" && pass "n4 is in nodes.conf" || fail "n4 is not in nodes.conf as the lab wrote it"
sed 's/^n4:lab_n4:127.0.0.14$/# removed 2026-10-21T21:36:32Z n4:lab_n4:127.0.0.14/' "$LAB/nodes.conf" >"$LAB/retire.conf"
RPUB=$("$NEW" release keygen --no-passphrase --out "$LAB/retire.key" 2>&1 | sed -n 's/^public key .*: //p')
out=$("$NEW" release nodes --conf "$LAB/retire.conf" --dir "$LAB/retire-list" --key "$LAB/retire.key" 2>&1); has "release nodes retires the removed node" "it retires 1 node(s) .*: n4;" "$out"
out=$(AIVOICEBUS_NODES_CONF="$LAB/retire.conf" deploy/publish-nodes.sh "$LAB/retire-list" --apply 2>&1); has "publish-nodes.sh puts the list on the nodes left" "^done" "$out"
# a machine set up while n4 was in the mesh: AIVOICEBUS_URL names all four, and it trusts the key that signed the list
rmach() { HOME="$LAB/retire-home" AIVOICEBUS_ME=labr/agent AIVOICEBUS_URL="$1" AIVOICEBUS_TOKEN="$(tok)" "$NEW" "${@:2}"; }
mkdir -p "$LAB/retire-home"
RFP=$(rmach "$ALLURLS" trust-key add "$RPUB" </dev/null 2>/dev/null | sed -n 's/^fingerprint: //p') # it shows the fingerprint, then wants it typed
rmach "$ALLURLS" trust-key add "$RPUB" --fingerprint "$RFP" >/dev/null 2>&1 && pass "the machine trusts the lab's signing key" || fail "trust-key add"
out=$(rmach "$ALLURLS" nodes --refresh 2>&1); has "it learns the list" "node list updated" "$out"
has "and no longer uses n4" "127.0.0.14:$PORT .*configured, retired from the mesh (n4, .*: not used" "$out"
out=$(rmach "$ALLURLS" mesh 2>&1); has "mesh says why it does not check n4" "not checked: http://127.0.0.14:$PORT is configured here, but retired" "$out"
lacks "and has no row for it" "^n4 " "$out"
nodectl 4 stop
out=$(rmach "$ALLURLS" status --json 2>&1 | tr -d ' \n')
has "with n4 stopped, status counts no node down" '"down":\[\]' "$out"
has "and names it as retired" '"retired":\["127.0.0.14:'"$PORT"'"\]' "$out"
out=$(rmach "$(url 4)" status 2>&1); has "a machine that names only n4 still uses it, and status says what to do" "still uses 127.0.0.14:$PORT, which the signed node list retired: .*join --url" "$out"
nodectl 4 start
eventually "n4 is back" 15 curl -fsS "http://127.0.0.14:$PORT/healthz"
rm -f "$LAB"/nodes/lab_n*/srv/aivoicebus-release/nodes.json "$LAB"/nodes/lab_n*/srv/aivoicebus-release/nodes.sig

section "a thread's shared space: sealed, versioned, replicated, kept across a restart and a lost disk"
# Late in the lab: its machines send with the shared token, which the token checks above would
# (rightly) count as machines a rotation cuts off.
# Two machines (their own HOME, so their own keys) on different nodes, and one outside the thread.
mkdir -p "$LAB/sh-a" "$LAB/sh-b" "$LAB/sh-c"
sa() { HOME="$LAB/sh-a" AIVOICEBUS_ME=labsa/agent.s1 AIVOICEBUS_URL="$(url 1)" AIVOICEBUS_TOKEN="$(tok)" "$NEW" "$@"; }
sb() { HOME="$LAB/sh-b" AIVOICEBUS_ME=labsb/agent.s2 AIVOICEBUS_URL="$(url "${SBN:-3}")" AIVOICEBUS_TOKEN="$(tok)" "$NEW" "$@"; }
sc() { HOME="$LAB/sh-c" AIVOICEBUS_ME=labsc/agent.s3 AIVOICEBUS_URL="$(url 1)" AIVOICEBUS_TOKEN="$(tok)" "$NEW" "$@"; }
M=$(sa send --to labsb/agent.s2 --queue "a thread to share in" 2>&1); ST=$(awk '/^sent /{print $2; exit}' <<<"$M")
has "the thread starts on node 1" "^sent " "$M"
sb_sees_thread() { sb thread "$ST" 2>&1 | grep -q 'a thread to share in'; }
eventually "node 3 has it" 20 sb_sees_thread
has "the other machine answers on node 3" "^sent " "$(sb reply --re "$ST" "go ahead" 2>&1)"
sa_sees_reply() { sa thread "$ST" 2>&1 | grep -q 'go ahead'; }
eventually "its answer reaches node 1" 20 sa_sees_reply
MARK="LABSHARE-$RANDOM$RANDOM"
{ echo "$MARK"; head -c $((5 * 1024 * 1024)) /dev/urandom | od -An -tx1 | tr -d ' \n'; echo; } >"$LAB/share.big" # about 10 MiB of text: three chunks
out=$(sa share put "$ST" "$LAB/share.big" 2>&1)
has "a 10 MiB file is shared as version 1 on node 1" "as version 1 in thread $ST" "$out"
has "sealed for both machines" "sealed for labsa, labsb" "$out"
sb_reads() { sb share get "$ST" share.big --out "$LAB/share.got" --force && cmp -s "$LAB/share.big" "$LAB/share.got"; }
eventually "the other machine reads it through node 3, byte for byte" 40 sb_reads
plain=$(grep -rl "$MARK" "$LAB"/nodes/*/var/lib/aivoicebus 2>/dev/null | wc -l | tr -d ' ')
[ "$plain" = 0 ] && pass "no node holds a byte of it in plaintext" || fail "$plain node file(s) hold the plaintext"
echo "the second version" >"$LAB/share.big2"
has "a second version, written on node 3" "as version 2" "$(sb share put "$ST" "$LAB/share.big2" --name share.big 2>&1)"
sa_v2() { [ "$(sa share get "$ST" share.big 2>/dev/null)" = "the second version" ]; }
eventually "node 1 serves version 2" 30 sa_v2
sa_v1() { sa share get "$ST" share.big --version 1 --out "$LAB/share.v1" --force && cmp -s "$LAB/share.big" "$LAB/share.v1"; }
ok "and version 1 still" sa_v1
has "notes start on node 1" "version 1" "$(printf 'plan: one\n' | sa share notes "$ST" --edit --base 0 2>&1)"
sb_notes1() { sb share notes "$ST" 2>/dev/null | grep -q 'plan: one'; }
eventually "node 3 has the notes" 30 sb_notes1
has "the other machine edits version 1 on node 3" "version 2" "$(printf 'plan: one\nplan: two\n' | sb share notes "$ST" --edit --base 1 2>&1)"
sa_notes2() { sa share notes "$ST" 2>/dev/null | grep -q 'plan: two'; }
eventually "node 1 has notes version 2" 30 sa_notes2
out=$(printf 'plan: one, edited\n' | sa share notes "$ST" --edit --base 1 2>&1)
has "a stale edit of version 1 is refused, naming version 2 and the next step" "at version 2.*--base 2" "$out"
out=$(sc share get "$ST" share.big 2>&1)
has "a machine outside the thread cannot read it" "not part of thread" "$out"
nodectl 3 restart
eventually "node 3 is back after a restart" 15 curl -fsS "http://127.0.0.13:$PORT/healthz"
sb_reads_v2() { [ "$(sb share get "$ST" share.big 2>/dev/null)" = "the second version" ] && sb share get "$ST" share.big --version 1 --out "$LAB/share.got" --force && cmp -s "$LAB/share.big" "$LAB/share.got"; }
eventually "and still serves both versions" 20 sb_reads_v2
nodectl 2 stop
rm -rf "$LAB/nodes/lab_n2/var/lib/aivoicebus"/*
nodectl 2 start
eventually "node 2 is back with an empty disk" 15 curl -fsS "http://127.0.0.12:$PORT/healthz"
sb2_reads() { SBN=2 sb share get "$ST" share.big --version 1 --out "$LAB/share.n2" --force && cmp -s "$LAB/share.big" "$LAB/share.n2"; }
eventually "node 2 takes the space back from its peers" 40 sb2_reads

section "signed messages only: is the mesh ready, and the switch"
unsigned() { code "$TOKEN_FILE" "$(url "$1")/v1/send" -X POST -d "{\"from\":\"labold/agent\",\"to\":\"lab/reader\",\"body\":\"unsigned, like a client older than 0.7.0 ($2)\"}"; }
[ "$(unsigned 2 one)" = 200 ] && pass "a node takes an unsigned message by default" || fail "unsigned send refused"
out=$(AIVOICEBUS_URL="$ALLURLS" AIVOICEBUS_TOKEN="$(tok)" "$NEW" mesh --signed-check 2>&1); rc=$?
[ $rc = 1 ] && has "mesh --signed-check is NOT READY, naming the sender" "labold/agent" "$out" || fail "signed-check exit $rc: $out"
has "and says why" "NOT READY: .* sender(s) sent messages without a valid signature" "$out"
out=$(AIVOICEBUS_NODE_REQUIRE_SIGNED=yes deploy/install.sh --apply --peers-only n1 2>&1); [ $? = 2 ] && pass "install.sh refuses a value other than 1 or 0" || fail "install.sh took AIVOICEBUS_NODE_REQUIRE_SIGNED=yes: $out"
out=$(AIVOICEBUS_NODE_REQUIRE_SIGNED=1 deploy/install.sh --apply --peers-only n1 2>&1); rc=$?
[ $rc = 0 ] && grep -qx 'AIVOICEBUS_REQUIRE_SIGNED=1' "$LAB/nodes/lab_n1/etc/aivoicebus/node.env" && pass "the switch: AIVOICEBUS_NODE_REQUIRE_SIGNED=1 install.sh --peers-only writes it to node.env" || fail "switch exit $rc: $out"
[ "$(unsigned 1 two)" = 403 ] && pass "the node then refuses an unsigned message" || fail "n1 still takes unsigned messages"
M=$(AIVOICEBUS_ME=lab/sender AIVOICEBUS_URL="$(url 1)" AIVOICEBUS_TOKEN="$(tok)" "$NEW" send --to lab/reader --queue "signed, after the switch" 2>&1); has "and still takes a signed one" "^sent " "$M"
deploy/install.sh --apply --peers-only n1 >/dev/null 2>&1
[ "$(unsigned 1 three)" = 403 ] && pass "a later install without the variable keeps the switch" || fail "a re-install dropped --require-signed"
has "mesh --signed-check says which node already refuses them" "already refuses unsigned ones" "$(AIVOICEBUS_URL="$(url 1)" AIVOICEBUS_TOKEN="$(tok)" "$NEW" mesh --signed-check 2>&1)"
AIVOICEBUS_NODE_REQUIRE_SIGNED=0 deploy/install.sh --apply --peers-only n1 >/dev/null 2>&1
[ "$(unsigned 1 four)" = 200 ] && pass "AIVOICEBUS_NODE_REQUIRE_SIGNED=0 switches it off again" || fail "n1 still refuses unsigned messages"


section "scoped lease retention: canonical args, preservation and paired unit rollback"
retention_mode() { grep -Fq "aivoicebus_lease_retention_mode{mode=\"$1\"} 1" <<<"$(http "$TOKEN_FILE" "$(url 1)/metrics")"; }
ok "retention is Off with no configured args" retention_mode off
out=$(AIVOICEBUS_NODE_LEASE_RETENTION_ARGS='--lease-retention observe' AIVOICEBUS_BIN="$NEW" deploy/install.sh --apply n1 2>&1); rc=$?
[ $rc = 0 ] && ok "canonical observe args reach the actual CLI" retention_mode observe || fail "observe install failed: $out"
out=$(AIVOICEBUS_NODE_LEASE_RETENTION_ARGS='--lease-retention on --lease-retention-hosts lab-builder' AIVOICEBUS_BIN="$NEW" deploy/install.sh --apply n1 2>&1); rc=$?
[ $rc = 0 ] && ok "canonical On args reach the actual CLI" retention_mode on || fail "On install failed: $out"
deploy/install.sh --apply --tokens-only n1 >/dev/null 2>&1
ok "a subsequent install preserves the enabled configuration" retention_mode on
cp "$LAB/nodes/lab_n1/etc/aivoicebus/node.env" "$LAB/retention.env"
retention_files() { sha256sum "$LAB/nodes/lab_n1/etc/aivoicebus/token" "$LAB/nodes/lab_n1/etc/aivoicebus/observer-token" "$LAB/nodes/lab_n1/etc/systemd/system/aivoicebus.service"; }
retention_before=$(retention_files)
for bad in 'LEASE_RETENTION_ARGS=--lease-retention on --addr 0.0.0.0:22' 'LEASE_RETENTION_ARGS=$(touch /tmp/retention-injection)' 'LEASE_RETENTION_ARGS=--lease-retention observe'; do
  cp "$LAB/retention.env" "$LAB/nodes/lab_n1/etc/aivoicebus/node.env"
  printf '%s\n' "$bad" >>"$LAB/nodes/lab_n1/etc/aivoicebus/node.env"
  env_before=$(sha256sum "$LAB/nodes/lab_n1/etc/aivoicebus/node.env")
  out=$(deploy/install.sh --apply --tokens-only n1 2>&1); rc=$?
  [ $rc != 0 ] && [ "$(retention_files)" = "$retention_before" ] && [ "$(sha256sum "$LAB/nodes/lab_n1/etc/aivoicebus/node.env")" = "$env_before" ] && pass "invalid/injected/duplicate retained args refuse before credential or unit writes" || fail "bad retained args mutated installation: $out"
done
cp "$LAB/retention.env" "$LAB/nodes/lab_n1/etc/aivoicebus/node.env"
cp "$LAB/nodes/lab_n1/etc/systemd/system/aivoicebus.service" "$LAB/retention.new-unit"
cp "$LAB/nodes/lab_n1/usr/local/bin/aivoicebus" "$LAB/retention.new-bin"
out=$(AIVOICEBUS_BIN="$OLD" deploy/install.sh --apply --binary-only n1 2>&1); rc=$?
[ $rc = 0 ] && ok "binary-only restoration retains the On startup flags" retention_mode on || fail "indexed restoration failed: $out"
[ "$(retention_files)" = "$retention_before" ] && cmp -s "$LAB/retention.env" "$LAB/nodes/lab_n1/etc/aivoicebus/node.env" && pass "indexed restoration preserves unit, environment and credentials" || fail "indexed restoration changed configuration"
out=$(AIVOICEBUS_BIN="$NEW" deploy/install.sh --apply --binary-only n1 2>&1); rc=$?
[ $rc = 0 ] && ok "binary-only forward again retains On startup flags" retention_mode on || fail "indexed forward failed: $out"
[ "$(retention_files)" = "$retention_before" ] && cmp -s "$LAB/retention.env" "$LAB/nodes/lab_n1/etc/aivoicebus/node.env" && pass "indexed forward preserves unit, environment and credentials" || fail "indexed forward changed configuration"
# The paired old unit never expands the new variable. Retained node.env bytes can
# therefore survive restoration without feeding unsupported flags to an old CLI.
sed 's/ \$LEASE_RETENTION_ARGS//' "$LAB/retention.new-unit" >"$LAB/retention.old-unit"
install -m 755 "$OLD" "$LAB/nodes/lab_n1/usr/local/bin/aivoicebus"
install -m 644 "$LAB/retention.old-unit" "$LAB/nodes/lab_n1/etc/systemd/system/aivoicebus.service"
nodectl 1 daemon-reload; nodectl 1 restart
eventually "paired old-unit restoration suppresses new args despite retained On value" 15 retention_mode off
cmp -s "$LAB/retention.env" "$LAB/nodes/lab_n1/etc/aivoicebus/node.env" && pass "paired restoration preserves the exact environment file" || fail "paired restoration rewrote node.env"
install -m 755 "$LAB/retention.new-bin" "$LAB/nodes/lab_n1/usr/local/bin/aivoicebus"
install -m 644 "$LAB/retention.new-unit" "$LAB/nodes/lab_n1/etc/systemd/system/aivoicebus.service"
nodectl 1 daemon-reload; nodectl 1 restart
eventually "restored new unit again expands the preserved On value" 15 retention_mode on
AIVOICEBUS_NODE_LEASE_RETENTION_ARGS='' AIVOICEBUS_BIN="$NEW" deploy/install.sh --apply n1 >/dev/null 2>&1
ok "explicit empty args return to Off" retention_mode off

section "an install takes nothing from a node: its observer token, its own-address firewall, the way it is run"
# The binary a node already runs, so these installs change no version for the sections after them.
runs() { cp "$LAB/nodes/lab_n$1/usr/local/bin/aivoicebus" "$LAB/bins/runs-n$1" && echo "$LAB/bins/runs-n$1"; }
N2="$LAB/nodes/lab_n2"
obs_kept() { [ -s "$N2/etc/aivoicebus/observer-token" ] && [ -f "$N2/etc/systemd/system/aivoicebus.service.d/observer.conf" ] && grep -q '^OBSERVER_ARGS=--observer' "$N2/etc/aivoicebus/node.env"; }
obs_answers() { [ "$(code "$OBS" "$(url 2)/v1/health")" = "$1" ]; }
B=$(runs 2)
out=$(AIVOICEBUS_OBSERVER_TOKEN_FILE="$LAB/no-observer" AIVOICEBUS_BIN="$B" deploy/install.sh --apply n2 2>&1); rc=$?
[ $rc = 0 ] && obs_kept && pass "an install from a machine without the observer token keeps the node's" || fail "observer setup lost (exit $rc): $out"
eventually "and the node still takes it" 15 obs_answers 200
out=$(AIVOICEBUS_NODE_OBSERVER=no deploy/install.sh --apply n2 2>&1); [ $? = 2 ] && pass "install.sh refuses another value of AIVOICEBUS_NODE_OBSERVER" || fail "install.sh took AIVOICEBUS_NODE_OBSERVER=no: $out"
out=$(AIVOICEBUS_NODE_OBSERVER=0 AIVOICEBUS_BIN="$B" deploy/install.sh --apply n2 2>&1); rc=$?
[ $rc = 0 ] && [ ! -e "$N2/etc/aivoicebus/observer-token" ] && [ ! -e "$N2/etc/systemd/system/aivoicebus.service.d/observer.conf" ] && pass "AIVOICEBUS_NODE_OBSERVER=0 removes it" || fail "observer removal (exit $rc): $out"
eventually "and the node refuses it" 15 obs_answers 401
deploy/install.sh --apply --tokens-only n2 >/dev/null 2>&1
[ ! -e "$N2/etc/aivoicebus/observer-token" ] && pass "a tokens-only run does not put it back" || fail "tokens-only installed the observer token"
AIVOICEBUS_BIN="$B" deploy/install.sh --apply n2 >/dev/null 2>&1
eventually "a full install from the machine that has it puts it back" 15 obs_answers 200

touch "$N2/drop-self"
out=$(AIVOICEBUS_BIN="$B" deploy/install.sh --apply n2 2>&1); rc=$?
[ $rc = 0 ] && has "a node whose firewall drops its own address is still found healthy" "cannot reach its own address" "$out" || fail "own-address drop read as a failure (exit $rc): $out"
out=$(AIVOICEBUS_BIN="$LAB/bins/broken" deploy/install.sh --apply n2 2>&1); rc=$?
[ $rc != 0 ] && has "and a release that does not come up there is still reported" "NOT healthy" "$out" || fail "broken release passed behind the firewall (exit $rc): $out"
AIVOICEBUS_BIN="$B" deploy/install.sh --apply n2 >/dev/null 2>&1
DROPREL=$(release_dir dropped 6.2.0 "$LAB/bins/broken")
out=$(deploy/rollout.sh "$DROPREL" --unsigned --apply --canary n2 --soak 1 2>&1); rc=$?
[ $rc != 0 ] && has "a rollout rolls such a node back and sees that it is up again" "rolled back and healthy" "$out" || fail "rollback behind the firewall (exit $rc): $out"
rm -f "$N2/drop-self"

# n4 run another way: its unit is stopped and something else serves its address.
B=$(runs 4)
nodectl 4 stop
"$B" serve --node n4 --addr "127.0.0.14:$PORT" --data "$LAB/run-another-way" --token-file "$TOKEN_FILE" >"$LAB/run-another-way.log" 2>&1 &
OTHER=$!
eventually "something else serves n4's address" 15 curl -fsS "http://127.0.0.14:$PORT/healthz"
n4_files() { sha256sum "$LAB/nodes/lab_n4/etc/aivoicebus/node.env" "$LAB/nodes/lab_n4/etc/aivoicebus/token" "$LAB/nodes/lab_n4/usr/local/bin/aivoicebus" "$LAB/nodes/lab_n4/etc/systemd/system/aivoicebus.service"; }
before=$(n4_files)
out=$(AIVOICEBUS_BIN="$B" deploy/install.sh --apply n4 2>&1); rc=$?
[ $rc = 3 ] && has "install.sh leaves a node run another way alone, and says so" "run another way" "$out" || fail "install.sh on a node run another way (exit $rc): $out"
[ "$(n4_files)" = "$before" ] && pass "and changes nothing on it" || fail "install.sh changed a node run another way"
kill "$OTHER" 2>/dev/null; wait "$OTHER" 2>/dev/null
nodectl 4 start
eventually "n4 is back under its unit" 15 curl -fsS "http://127.0.0.14:$PORT/healthz"

out=$(deploy/rollout.sh "$REL10" --unsigned --skip nobody 2>&1); [ $? != 0 ] && has "rollout.sh --skip refuses a node that is not there" "no node named nobody" "$out" || fail "--skip nobody: $out"
v1=$(version_of 1)
out=$(deploy/rollout.sh "$REL10" --unsigned --apply --skip n1 --soak 1 2>&1); rc=$?
[ $rc = 0 ] && has "rollout.sh --skip leaves a node out and names it" "n1: left as it is" "$out" || fail "rollout --skip (exit $rc): $out"
[ "$(version_of 1)" = "$v1" ] && lacks "and never installs on it" "== n1" "$out" || fail "the skipped node changed: $v1 -> $(version_of 1)"

section "binary-only upgrades: unit, settings and token files stay; a node run its own way"
REL63=$(release_dir v630 6.3.0 "$LAB/bins/real630"); B63="$LAB/bins/real630"
out=$(deploy/machine-token.sh add mz --apply 2>&1); has "a machine token for the deploying machine" "mz has its own token" "$out"
MZ="$HOME/.config/aivoicebus/machine-tokens/mz"
out=$(deploy/machine-token.sh add mr --apply 2>&1); has "and one to revoke while a node is run its own way" "mr has its own token" "$out"
cp -p "$HOME/.config/aivoicebus/machine-tokens/mr" "$LAB/mr.token"
# n4 becomes a node run its own way: another unit, another binary path, listening on another port,
# with a proxy in front of it on the address the mesh uses.
cp "$LAB/nodes.conf" "$LAB/nodes.conf.std"
N4="$LAB/nodes/lab_n4"; ALTBIN="$N4/usr/local/lib/aivoicebus-alt/aivoicebus"
B4=$(runs 4)
nodectl 4 stop
mkdir -p "$(dirname "$ALTBIN")"; cp "$B4" "$ALTBIN"
printf '[Service]\nExecStart=/usr/local/lib/aivoicebus-alt/aivoicebus serve --node n4 --addr 127.0.0.14:17780 --data /var/lib/aivoicebus --token-file %%d/token --peers http://127.0.0.11:7777,http://127.0.0.12:7777,http://127.0.0.13:7777,http://127.0.0.15:7777 --release-dir /srv/aivoicebus-release --observer-token-file /run/credentials/aivoicebus.service/observer\nStateDirectoryMode=0700\n' >"$N4/etc/systemd/system/aivoicebus-alt.service"
nodectl 4 start aivoicebus-alt
"$LAB/bins/forward" 127.0.0.14:7777 127.0.0.14:17780 >"$LAB/forward.log" 2>&1 &
FWD=$!
eventually "the node run its own way answers through its proxy" 15 curl -fsS "$(url 4)/healthz"
sed 's#^n4:lab_n4:127.0.0.14$#n4:lab_n4:127.0.0.14 unit=aivoicebus-alt bin=/usr/local/lib/aivoicebus-alt/aivoicebus health=127.0.0.14:17780#' "$LAB/nodes.conf.std" >"$LAB/nodes.conf"
# what a binary-only upgrade must not write: every file under /etc on the node
etc_of() { (cd "$LAB/nodes/lab_n$1" && find etc -type f | sort | xargs sha256sum); }
all_etc() { for i in 1 2 3 4 5; do etc_of "$i"; done; }
altsum() { sha256sum "$ALTBIN" | cut -c1-16; }

before=$(etc_of 4; altsum)
out=$(AIVOICEBUS_BIN="$B63" deploy/install.sh --apply n4 2>&1); rc=$?
[ $rc = 3 ] && has "a full install leaves a node with options alone" "only --binary-only upgrades it" "$out" || fail "full install on a node with options (exit $rc): $out"
[ "$(etc_of 4; altsum)" = "$before" ] && pass "and changes nothing on it" || fail "a full install changed a node with options"
out=$(deploy/rollout.sh "$REL63" --unsigned 2>&1)
has "the plan gives that node the binary only" "n4: install the binary only" "$out"
has "and the others a full install" "n1: install, verify" "$out"

out=$(AIVOICEBUS_TOKEN_FILE="$MZ" AIVOICEBUS_BIN="$B63" deploy/install.sh --apply n2 2>&1); rc=$?
[ $rc != 0 ] && has "a full install from a machine on its own token is refused" "same token appears twice" "$out" || fail "a full install went ahead with a machine token (exit $rc)"
# that machine keeps no other machine's token either, while the nodes hold several: a write would be
# refused, a binary-only upgrade writes none
NOTOKENS="$LAB/no-machine-tokens"; mkdir -p "$NOTOKENS"
out=$(AIVOICEBUS_MACHINE_TOKENS_DIR="$NOTOKENS" deploy/install.sh --tokens-only n2 2>&1); rc=$?
[ $rc != 0 ] && has "from there a token write would be refused" "n2: mr (missing)" "$out" || fail "a machine keeping no tokens was not refused (exit $rc): $out"
before=$(all_etc); std4=$(sha256sum "$N4/usr/local/bin/aivoicebus")
out=$(AIVOICEBUS_MACHINE_TOKENS_DIR="$NOTOKENS" AIVOICEBUS_TOKEN_FILE="$MZ" deploy/rollout.sh "$REL63" --unsigned --apply --binary-only --canary n4 --soak 2 2>&1); rc=$?
[ $rc = 0 ] && pass "a binary-only rollout from that machine succeeds" || { fail "binary-only rollout exit $rc"; echo "$out" | tail -25; }
for i in 1 2 3 4 5; do [ "$(version_of $i)" = 6.3.0 ] && pass "node $i runs 6.3.0" || fail "node $i runs $(version_of $i)"; done
[ "$(all_etc)" = "$before" ] && pass "no unit, settings or token file changed on any node" || fail "a binary-only rollout changed files under /etc"
cmp -s "$ALTBIN" "$B63" && [ -x "$ALTBIN.prev" ] && pass "the node run its own way got the binary at its own path, the old one beside it" || fail "the binary at the other path"
[ "$(sha256sum "$N4/usr/local/bin/aivoicebus")" = "$std4" ] && pass "and nothing at the usual path" || fail "the usual path was written too"

BR=$(release_dir broken631 6.3.1 "$LAB/bins/broken")
good=$(altsum)
out=$(AIVOICEBUS_MACHINE_TOKENS_DIR="$NOTOKENS" AIVOICEBUS_TOKEN_FILE="$MZ" deploy/rollout.sh "$BR" --unsigned --apply --binary-only --canary n4 --soak 1 2>&1); rc=$?
[ $rc != 0 ] && has "a release that will not start is rolled back on that node" "rolled back and healthy" "$out" || { fail "broken binary-only rollout (exit $rc)"; echo "$out" | tail -20; }
[ "$(altsum)" = "$good" ] && [ "$(version_of 4)" = 6.3.0 ] && pass "it runs the release it had" || fail "after the rollback it runs $(version_of 4)"
[ "$(all_etc)" = "$before" ] && pass "and a binary-only rollback writes no unit either" || fail "the rollback changed files under /etc"

touch "$LAB/nodes/lab_n2/drop-self"
out=$(AIVOICEBUS_BIN="$B63" deploy/install.sh --apply --binary-only n2 2>&1); rc=$?
[ $rc = 0 ] && has "binary-only finds a node that drops its own address healthy by its socket" "cannot reach its own address" "$out" || fail "own-address drop, binary-only (exit $rc): $out"
rm -f "$LAB/nodes/lab_n2/drop-self"
out=$(AIVOICEBUS_NODE_REQUIRE_SIGNED=1 AIVOICEBUS_BIN="$B63" deploy/install.sh --apply --binary-only n2 2>&1); rc=$?
[ $rc = 2 ] && has "binary-only refuses to be asked for a settings change" "leaves node.env" "$out" || fail "a settings change with --binary-only (exit $rc): $out"
printf 'n2:lab_n2:127.0.0.12 bin=/usr/local/lib/aivoicebus-alt/aivoicebus\n' >"$LAB/wrong.conf"
before=$(etc_of 2; sha256sum "$LAB/nodes/lab_n2/usr/local/bin/aivoicebus")
out=$(AIVOICEBUS_NODES_CONF="$LAB/wrong.conf" AIVOICEBUS_BIN="$B63" deploy/install.sh --apply --binary-only n2 2>&1); rc=$?
[ $rc = 3 ] && has "a unit that does not start the named binary is left alone" "does not start" "$out" || fail "wrong bin= (exit $rc): $out"
[ "$(etc_of 2; sha256sum "$LAB/nodes/lab_n2/usr/local/bin/aivoicebus")" = "$before" ] && pass "and changes nothing" || fail "wrong bin= changed the node"
printf 'n2:lab_n2:127.0.0.12 unit=a;b\n' >"$LAB/wrong.conf"
out=$(AIVOICEBUS_NODES_CONF="$LAB/wrong.conf" deploy/install.sh --binary-only 2>&1); rc=$?
[ $rc = 2 ] && has "an option with anything but plain characters is refused" "is not unit=NAME" "$out" || fail "bad option (exit $rc): $out"

touch "$LAB/nodes/lab_n3/down"
out=$(deploy/publish-release.sh "$REL63" --apply 2>&1); rc=$?
[ $rc = 3 ] && has "publish-release.sh says which node it could not reach, and fails" "not published to: n3" "$out" || fail "publish with a node down (exit $rc): $out"
rm -f "$LAB/nodes/lab_n3/down"
rm -f "$LAB"/nodes/*/srv/aivoicebus-release/aivoicebus-linux-amd64 "$LAB"/nodes/*/srv/aivoicebus-release/manifest.json "$LAB"/nodes/*/srv/aivoicebus-release/manifest.sig

# these scripts write no token file on such a node: a revoke goes past it, and is not done while it takes the token
out=$(deploy/machine-token.sh revoke mr --apply 2>&1); rc=$?
[ $rc != 0 ] && has "revoke is not done while the node run its own way takes the token" "Still accepting the token of mr, or not answering: n4\." "$out" || fail "revoke with a node run its own way (exit $rc): $out"
lacks "and does not call that node unhealthy" "did not come back healthy" "$out"
[ "$(code "$LAB/mr.token" "$(url 5)/v1/who")" = 401 ] && pass "the node after it refuses the token" || fail "node 5 still takes the revoked token"
sed -i '/^mr:/d' "$N4/etc/aivoicebus/token"; nodectl 4 stop aivoicebus-alt; nodectl 4 start aivoicebus-alt # by hand
refused4() { [ "$(code "$LAB/mr.token" "$(url 4)/v1/who")" = 401 ]; }
eventually "taken out by hand there, it refuses the token" 15 refused4
out=$(deploy/machine-token.sh revoke mr --apply 2>&1); rc=$?
[ $rc = 0 ] && has "running the revoke again finishes it" "no node accepts mr's token" "$out" || fail "revoke did not finish (exit $rc): $out"
out=$(deploy/machine-token.sh add ms --apply 2>&1); rc=$?
[ $rc != 0 ] && has "add stops at that node" "n4 was left as it is" "$out" || fail "add past a node run its own way (exit $rc): $out"
lacks "without calling it unhealthy" "did not come back healthy" "$out"
out=$(deploy/machine-token.sh revoke ms --apply 2>&1); rc=$?
[ $rc = 0 ] && pass "and the half-added token can be revoked" || fail "revoke of the half-added token (exit $rc): $out"

# n4 goes back to the usual unit for the sections below
kill "$FWD" 2>/dev/null; wait "$FWD" 2>/dev/null
nodectl 4 stop aivoicebus-alt
rm -f "$N4/etc/systemd/system/aivoicebus-alt.service"; rm -rf "$(dirname "$ALTBIN")"
cp "$LAB/nodes.conf.std" "$LAB/nodes.conf"
nodectl 4 start
AIVOICEBUS_BIN="$B63" deploy/install.sh --apply n4 >/dev/null 2>&1
eventually "n4 is back under the usual unit" 15 on_release 4 6.3.0
out=$(deploy/machine-token.sh revoke mz --apply 2>&1); has "the deploying machine's token is revoked again" "no node accepts mz's token" "$out"

section "removing a node, checked while the shared token is still in use"
rmn() { AIVOICEBUS_HOST=labdeploy AIVOICEBUS_VERIFY_BIN="$NEW" deploy/remove-node.sh "$@" 2>&1; }
out=$(rmn n5); rc=$?
[ $rc = 0 ] && has "the dry run reads the shared spaces with the shared token" "and [1-9][0-9]* shared-space record(s)" "$out" || { fail "remove-node dry run exit $rc"; echo "$out" | tail -8; }

# ---- last, because nothing above works afterwards: the shared token goes away for good
section "the nodes' own token: every node shows its peers the replication token"
CONFD="$HOME/.config/aivoicebus"
NT="$CONFD/node-token"; RETIRED="$CONFD/shared-token-retired"; MDIR="$CONFD/machine-tokens"
N1FILE="$LAB/nodes/lab_n1/etc/aivoicebus/token"
NN=$(grep -c . "$LAB/nodes.conf"); ALLN=""; NODE_NAMES=""
for i in $(seq 1 "$NN"); do ALLN="$ALLN,$(url "$i")"; NODE_NAMES="$NODE_NAMES,n$i,lab_n$i"; done
ALLN="${ALLN#,}"; NODE_NAMES="${NODE_NAMES#,}"
nt() { AIVOICEBUS_HOST=labdeploy AIVOICEBUS_BIN="$NEW" AIVOICEBUS_LINK_WAIT=60 deploy/node-token.sh "$@" 2>&1; }
# every node: all its peer links on the replication token, and <n> shared tokens accepted
links_all() {
  nt status | awk -v want="$1" -v nn="$NN" '/peer links on it: /{ split($0, a, "peer links on it: "); split(a[2], b, ";"); split(b[1], c, "/"); if (c[1] == c[2] && c[2] > 0 && $NF == want) ok++ } END { exit !(ok == nn) }'
}
out=$(nt add); has "a dry run says what it would do" "dry run only" "$out"; [ ! -e "$NT" ] && pass "and makes no token" || fail "the dry run made a replication token"
out=$(nt status); has "status before: the nodes reach each other with the shared token" "no replication token yet" "$out"
out=$(nt add --apply); rc=$?
[ $rc = 0 ] && has "add: every node shows its peers the replication token" "added. Every node shows its peers the replication token" "$out" || { fail "node-token add exit $rc"; echo "$out" | tail -30; }
[ "$(stat -c %a "$NT")" = 600 ] && pass "the replication token's file is mode 600" || fail "node-token mode $(stat -c %a "$NT")"
lacks "and the token is never printed" "$(cat "$NT")" "$out"
grep -q "^+node:$(cat "$NT")\$" "$N1FILE" && grep -q "^$(tok)\$" "$N1FILE" && pass "a node's token file holds the +node line beside the shared token" || fail "node 1's token file lacks the +node line or the shared token"
eventually "every peer link of every node is on the replication token, the shared token still accepted" 60 links_all 1
[ "$(code "$NT" "$(url 1)/v1/sync?vv=%7B%7D")" = 200 ] && [ "$(code "$NT" "$(url 2)/v1/health")" = 200 ] && pass "the replication token reads the feed and health" || fail "the replication token is refused the feed or health"
has "and /v1/token says what it is" '"replication":true' "$(http "$NT" "$(url 3)/v1/token")"
[ "$(code "$NT" "$(url 1)/v1/inbox?me=lab/reader")" = 403 ] && [ "$(code "$NT" "$(url 2)/v1/who")" = 403 ] && [ "$(code "$NT" "$(url 3)/v1/thread?id=$RID")" = 403 ] && pass "it reads no inbox, roster view or thread" || fail "the replication token read mail"
[ "$(code "$NT" "$(url 4)/v1/send" -X POST -d '{"from":"lab/sender","to":"lab/reader","body":"with the nodes token"}')" = 403 ] && pass "and cannot send" || fail "the replication token sent a message"

section "retiring the shared token: refused until every machine has its own token"
out=$(nt retire-shared elsewhere --apply); rc=$?
[ $rc != 0 ] && has "retire-shared is for the machine it runs on" "not 'elsewhere'" "$out" || fail "retire-shared took another machine's name (exit $rc)"
out=$(nt retire-shared labdeploy --apply); rc=$?
[ $rc != 0 ] && has "it refuses until this machine has a machine token" "has no machine token yet" "$out" || fail "retire-shared went ahead without a machine token here (exit $rc)"
deploy/machine-token.sh add labdeploy --apply >/dev/null 2>&1
out=$(nt retire-shared labdeploy --apply); rc=$?
[ $rc = 1 ] && has "it refuses while a machine still uses the shared token, naming it" "retiring the shared token now would cut off" "$out" || { fail "retire-shared exit $rc with machines on the shared token"; echo "$out" | tail -20; }
[ ! -e "$RETIRED" ] && grep -q "^$(tok)\$" "$N1FILE" && pass "and nothing was changed" || fail "a refused retire changed something"
# Every machine that still blocks gets its own token (one roll-out for all: install.sh gives the
# nodes every file of machine-tokens/), and is heard from with it.
report() { AIVOICEBUS_URL="$ALLN" AIVOICEBUS_TOKEN_FILE="$MDIR/labdeploy" "$NEW" token report --retire --deploy labdeploy --nodes "$NODE_NAMES" 2>&1; }
BLOCKERS=$(report | awk '/<-/{print $1}')
[ -n "$BLOCKERS" ] && pass "the report lists the machines to move: $(echo $BLOCKERS)" || fail "no machine blocks, yet the retire was refused"
last=""
for h in $BLOCKERS; do [ -e "$MDIR/$h" ] || ( . deploy/ops.sh; gen_token "$MDIR/$h" ); last=$h; done
out=$(deploy/machine-token.sh add "$last" --apply 2>&1); has "their machine tokens reach every node" "has its own token" "$out"
for h in $BLOCKERS; do AIVOICEBUS_ME="$h/agent" AIVOICEBUS_URL="$(url 1)" AIVOICEBUS_TOKEN="$(cat "$MDIR/$h")" "$NEW" send --to labdeploy/reader --queue "$h moved to its own token" >/dev/null 2>&1; done
# A transient peer disconnect must keep retirement blocked, even after every
# machine has moved. Wait until the report confirms both conditions instead of
# treating a still-healing link as a product failure.
report_ready() { local result; result=$(report) || return; grep -q 'retire the shared token now? YES' <<<"$result"; }
eventually "the report now says the shared token can go" 90 report_ready
out=$(nt retire-shared labdeploy); has "the dry run passes every check and says what it would do" "dry run only" "$out"
[ ! -e "$RETIRED" ] && grep -q "^$(tok)\$" "$N1FILE" && pass "and changes nothing" || fail "the dry run changed something"

section "retiring the shared token: no node accepts one, and the mesh still replicates"
cp "$TOKEN_FILE" "$LAB/retired-shared.token"
out=$(nt retire-shared labdeploy --apply); rc=$?
[ $rc = 0 ] && has "retire-shared: done" "retired. No node accepts a shared token" "$out" || { fail "retire-shared exit $rc"; echo "$out" | tail -30; }
lacks "no token is printed" "$(cat "$NT")" "$out"
for i in $(seq 1 "$NN"); do [ "$(code "$LAB/retired-shared.token" "$(url "$i")/v1/who")" = 401 ] && pass "node $i refuses the retired shared token" || fail "node $i still accepts the shared token"; done
if grep -v '^$' "$N1FILE" | grep -qv '^[^:]*:'; then fail "node 1's token file still holds a bare (shared) token"; else pass "a node's token file holds no unrestricted token"; fi
cmp -s "$TOKEN_FILE" "$MDIR/labdeploy" && pass "this machine's token is now its own machine token" || fail "this machine's token file was not switched"
has "health says the node accepts no shared token" '"shared_tokens":0' "$(http "$TOKEN_FILE" "$(url 2)/v1/health")"
eventually "every peer link is up, on the replication token, with no shared token anywhere" 60 links_all 0
M=$(AIVOICEBUS_ME=labdeploy/agent AIVOICEBUS_URL="$(url 1)" AIVOICEBUS_TOKEN="$(tok)" "$NEW" send --to labdeploy/reader --queue "written with no shared token anywhere" 2>&1); has "a machine sends with its own token" "^sent " "$M"
eventually "and the record replicates to the last node" 20 bash -c "AIVOICEBUS_ME=labdeploy/reader AIVOICEBUS_URL='$(url "$NN")' AIVOICEBUS_TOKEN='$(tok)' '$NEW' inbox --all | grep -q 'no shared token anywhere'"
nodectl 3 restart
eventually "a restarted node comes back with only the replication token to show" 60 links_all 0
out=$(AIVOICEBUS_URL="$ALLN" AIVOICEBUS_TOKEN="$(tok)" "$NEW" token report 2>&1); has "token report no longer talks of rotating a shared token" "nothing to rotate: no node accepts a shared token" "$out"

section "the other scripts on a mesh with no shared token"
out=$(deploy/rotate-token.sh add --apply 2>&1); rc=$?
[ $rc != 0 ] && has "rotate-token refuses: there is no shared token to rotate" "is retired" "$out" || fail "rotate-token add went ahead (exit $rc)"
[ ! -e "$TOKEN_FILE.next" ] && pass "and made no token" || fail "rotate-token made a new shared token"
out=$(deploy/make-client-bundle.sh 2>&1); rc=$?
[ $rc != 0 ] && has "a client bundle without a host is refused (it would carry this machine's own token)" "a bundle is made for one machine" "$out" || fail "make-client-bundle went ahead (exit $rc)"
out=$(deploy/machine-token.sh add labnew --apply 2>&1); has "a new machine still gets its own token" "labnew has its own token" "$out"
[ "$(code "$MDIR/labnew" "$(url "$NN")/v1/who")" = 200 ] && pass "and every node takes it" || fail "the new machine token is refused"
if grep -v '^$' "$N1FILE" | grep -qv '^[^:]*:'; then fail "that roll-out gave the nodes a shared token again"; else pass "and that roll-out gave no node a shared token"; fi
cp "$NT" "$LAB/node.token"; head -c 48 /dev/zero | tr '\0' 'y' >"$NT"
before=$(sha256sum "$N1FILE")
out=$(deploy/install.sh --apply --tokens-only n1 2>&1); rc=$?
[ $rc != 0 ] && has "a replication token the node does not take is not pushed" "does not take the replication token" "$out" || fail "a stale replication token was pushed (exit $rc)"
[ "$before" = "$(sha256sum "$N1FILE")" ] && pass "and the node's token file is untouched" || fail "node 1's token file changed"
cp "$LAB/node.token" "$NT"
out=$(AIVOICEBUS_URL="$ALLN" AIVOICEBUS_TOKEN="$(tok)" "$NEW" export --out "$LAB/noshared.jsonl" 2>&1); rc=$?
[ $rc != 0 ] && has "a machine token still cannot take the whole log, and the client says which token can" "observer token" "$out" || fail "a machine token exported the board (exit $rc)"
out=$(AIVOICEBUS_URL="$ALLN" AIVOICEBUS_TOKEN="$(cat "$OBS")" "$NEW" export --out "$LAB/noshared.jsonl" 2>&1)
grep -q 'no shared token anywhere' "$LAB/noshared.jsonl" 2>/dev/null && pass "a backup reads the log with the observer token" || fail "export with the observer token: $out"

section "rotating the replication token with no gap"
out=$(nt rotate --apply); rc=$?
[ $rc = 0 ] && has "rotate: every node takes the new and the old" "rotated. Every node shows its peers the new replication token" "$out" || { fail "node-token rotate exit $rc"; echo "$out" | tail -20; }
[ "$(grep -c . "$NT")" = 2 ] && [ "$(sed -n 2p "$NT")" = "$(cat "$LAB/node.token")" ] && pass "the new token comes first, the old one second" || fail "node-token holds $(grep -c . "$NT") line(s)"
M=$(AIVOICEBUS_ME=labdeploy/agent AIVOICEBUS_URL="$(url 2)" AIVOICEBUS_TOKEN="$(tok)" "$NEW" send --to labdeploy/reader --queue "written while the replication token rotates" 2>&1); has "a send during the rotation works" "^sent " "$M"
eventually "and replicates" 20 bash -c "AIVOICEBUS_ME=labdeploy/reader AIVOICEBUS_URL='$(url 4)' AIVOICEBUS_TOKEN='$(tok)' '$NEW' inbox --all | grep -q 'replication token rotates'"
out=$(nt drop-old --apply); rc=$?
[ $rc = 0 ] && has "drop-old: only the new one is left" "dropped. Every node takes the new replication token only" "$out" || { fail "node-token drop-old exit $rc"; echo "$out" | tail -20; }
for i in $(seq 1 "$NN"); do [ "$(code "$LAB/node.token" "$(url "$i")/v1/health")" = 401 ] && pass "node $i refuses the old replication token" || fail "node $i still accepts the old replication token"; done
eventually "every peer link is on the new replication token" 60 links_all 0

# Last, because it shrinks the mesh: n5 leaves the normal way, n4 is left holding a shared file only it
# has, and n3 dies and is taken out with --gone. The shared token is gone by now, so this machine
# (labdeploy) asks with its own token, and reads the shared spaces' feed with the replication token.
section "removing a node: the mirror of adding one"
# one release everywhere, so that `mesh` has nothing to say that the removal did not cause
out=$(AIVOICEBUS_BIN="$NEW" deploy/install.sh --apply 2>&1) && pass "every node runs one release again" || { fail "install before the removal"; echo "$out" | tail -15; }
in_conf() { grep -q "^$1:" "$LAB/nodes.conf"; }
out=$(rmn n1); [ $? != 0 ] && has "the first node is refused (it keeps the release lock)" "keeps the release lock" "$out" || fail "remove-node took the first node"
printf 'n1:lab_n1:127.0.0.11\nn2:lab_n2:127.0.0.12\n' >"$LAB/two.conf"
out=$(AIVOICEBUS_NODES_CONF="$LAB/two.conf" rmn n2); [ $? != 0 ] && has "a removal that would leave one node is refused" "a mesh needs at least 2" "$out" || fail "remove-node left a one-node mesh"
out=$(rmn n5 --stop); [ $? != 0 ] && has "--stop refuses a node that is still listed" "is still in" "$out" || fail "--stop went ahead on a listed node"
out=$(rmn n5 --gone); [ $? != 0 ] && has "--gone refuses a node that answers" "it is not gone" "$out" || fail "--gone took a node that answers"
M=$(AIVOICEBUS_ME=labdeploy/sender AIVOICEBUS_WRITE_QUORUM=1 AIVOICEBUS_URL="$(url 5)" AIVOICEBUS_TOKEN="$(tok)" "$NEW" send --to labdeploy/reader "written on n5 alone, just before it leaves" 2>&1)
has "a message is written on n5 alone" "^sent " "$M"
out=$(rmn n5); rc=$?
[ $rc = 0 ] && has "the dry run passes its checks" "dry run only" "$out" || { fail "remove-node dry run exit $rc"; echo "$out" | tail -8; }
in_conf n5 && pass "and leaves nodes.conf alone" || fail "the dry run edited nodes.conf"
out=$(rmn n5 --apply); rc=$?
[ $rc = 0 ] && pass "remove-node --apply exits 0" || { fail "remove-node exit $rc"; echo "$out" | tail -25; }
has "it waits until the others hold what n5 holds" "   they do" "$out"
has "a probe goes through the remaining nodes" "probe: selftest passed" "$out"
has "aivoicebus mesh finds nothing wrong with them" "aivoicebus mesh: nothing wrong" "$out"
has "the next steps name the signed node list" "aivoicebus release nodes --conf" "$out"
in_conf n5 && fail "n5 is still in nodes.conf" || pass "n5 is out of nodes.conf"
has "a '# removed' line keeps its alias and address" "^# removed [0-9TZ:-]* n5:lab_n5:127.0.0.15$" "$(cat "$LAB/nodes.conf")"
for i in 1 2 3 4; do grep -q "127.0.0.15" "$LAB/nodes/lab_n$i/etc/aivoicebus/node.env" && fail "node $i still lists n5 as a peer" || pass "node $i no longer lists n5"; done
has "the message n5 alone took is on node 4" "written on n5 alone" "$(AIVOICEBUS_ME=labdeploy/reader AIVOICEBUS_URL="$(url 4)" AIVOICEBUS_TOKEN="$(tok)" "$NEW" inbox --all 2>&1)"
ok "n5 keeps running until --stop" curl -fsS "$(url 5)/healthz"
mkdir -p "$LAB/nodes/lab_n2/srv/aivoicebus-release"
printf '{"serial":7,"nodes":[{"name":"n1","url":"%s"},{"name":"n5","url":"%s"}]}\n' "$(url 1)" "$(url 5)" >"$LAB/nodes/lab_n2/srv/aivoicebus-release/nodes.json"
out=$(rmn n5 --stop); [ $? != 0 ] && has "--stop refuses while a published node list names it" "served by n2 (serial 7) still names n5" "$out" || fail "--stop went ahead with n5 still published"
# the next list is written the way the binary writes one (indented), and retires n5: that is no reason to refuse
printf '{\n  "serial": 8,\n  "nodes": [\n    {\n      "name": "n1",\n      "url": "%s"\n    }\n  ],\n  "retired": [\n    {\n      "name": "n5",\n      "url": "%s"\n    }\n  ]\n}\n' "$(url 1)" "$(url 5)" >"$LAB/nodes/lab_n2/srv/aivoicebus-release/nodes.json"
M=$(AIVOICEBUS_ME=labdeploy/sender AIVOICEBUS_WRITE_QUORUM=1 AIVOICEBUS_URL="$(url 5)" AIVOICEBUS_TOKEN="$(tok)" "$NEW" send --to labdeploy/reader "written on n5 alone, after it left" 2>&1)
out=$(rmn n5 --stop); rc=$?
[ $rc = 0 ] && has "--stop then passes its checks (a list that retires n5 does not hold it back)" "dry run only" "$out" || { fail "--stop dry run exit $rc"; echo "$out" | tail -8; }
has "and counts the write n5 took after it left" "note: n5 took [0-9]* record(s) of its own" "$out"
out=$(rmn n5 --stop --apply); rc=$?
[ $rc = 0 ] && has "--stop --apply stops it" "no longer answers" "$out" || { fail "--stop --apply exit $rc"; echo "$out" | tail -8; }
ok "n5 no longer answers" bash -c "! curl -fsS --max-time 2 '$(url 5)/healthz'"
has "its line is marked stopped" "^# removed [0-9TZ:-]* n5:lab_n5:127.0.0.15 stopped " "$(cat "$LAB/nodes.conf")"
eventually "aivoicebus mesh finds nothing wrong with the four left" 20 bash -c "AIVOICEBUS_URL='$(url 1),$(url 2),$(url 3),$(url 4)' AIVOICEBUS_TOKEN='$(tok)' '$NEW' mesh"
out=$(rmn n4 --apply); rc=$?
[ $rc = 0 ] && has "n4 leaves too" "n4 is out of the mesh" "$out" || { fail "remove-node n4 exit $rc"; echo "$out" | tail -20; }
M=$(AIVOICEBUS_ME=labdeploy/sender AIVOICEBUS_URL="$(url 4)" AIVOICEBUS_TOKEN="$(tok)" "$NEW" send --to labdeploy/reader --queue "a thread to share in, begun on n4 after it left" 2>&1); LT=$(awk '/^sent /{print $2; exit}' <<<"$M")
printf 'put on n4 after it left\n' >"$LAB/late.txt"
has "a shared file is put on n4 alone after it left" "as version" "$(AIVOICEBUS_ME=labdeploy/sender AIVOICEBUS_URL="$(url 4)" AIVOICEBUS_TOKEN="$(tok)" "$NEW" share put "$LT" "$LAB/late.txt" 2>&1)"
out=$(rmn n4 --stop); [ $? != 0 ] && has "--stop refuses: a shared file goes to one node, and only n4 has it" "no remaining node holds, in thread(s) $LT" "$out" || fail "--stop would lose a shared file"
ok "and n4 still runs" curl -fsS "$(url 4)/healthz"
head -c 48 /dev/zero | tr '\0' 'z' >"$LAB/wrong-node.token"
out=$(AIVOICEBUS_NODE_TOKEN_FILE="$LAB/wrong-node.token" rmn n4 --stop --apply); [ $? != 0 ] && has "--stop refuses when the leaving node's shared spaces cannot be read" "its shared spaces cannot be compared" "$out" || fail "--stop went ahead without reading n4's shared spaces"
ok "and n4 still runs after that refusal" curl -fsS "$(url 4)/healthz"
nodectl 3 stop
out=$(rmn n3 --apply); [ $? != 0 ] && has "a node that does not answer cannot leave the normal way" "If it is dead for good" "$out" || fail "remove-node went ahead without reading n3"
out=$(rmn n3 --gone --apply); rc=$?
[ $rc = 0 ] && has "--gone takes a dead node out" "n3 is out of the mesh" "$out" || { fail "--gone exit $rc"; echo "$out" | tail -20; }
has "and marks it gone" "^# removed [0-9TZ:-]* n3:lab_n3:127.0.0.13 gone$" "$(cat "$LAB/nodes.conf")"
eventually "aivoicebus mesh finds nothing wrong with the two left" 20 bash -c "AIVOICEBUS_URL='$(url 1),$(url 2)' AIVOICEBUS_TOKEN='$(tok)' '$NEW' mesh"

echo
if [ "$FAILED" = 0 ]; then echo "lab passed"; else echo "LAB FAILED"; fi
exit "$FAILED"
