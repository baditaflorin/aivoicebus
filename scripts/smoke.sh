#!/usr/bin/env bash
# End-to-end smoke test of a BUILT aivoicebus binary. Starts a throwaway node on
# loopback, drives the CLI through every command, and prints a transcript with
# ids and times normalised, so two builds can be compared with diff:
#
#   scripts/smoke.sh ./aivoicebus-old > old.txt
#   scripts/smoke.sh ./aivoicebus-new > new.txt && diff -u old.txt new.txt
#
# Touches nothing outside a temp dir (HOME is redirected). Needs bash and curl.
set -euo pipefail
BIN=$(cd "$(dirname "${1:?usage: smoke.sh <aivoicebus binary>}")" && pwd)/$(basename "$1")
T=$(mktemp -d)
PID=""
PID2=""
PID3=""
SMOKE_PID=""
cleanup() {
  local pid
  for pid in "$SMOKE_PID" "$PID3" "$PID2" "$PID"; do
    [ -z "$pid" ] || { kill "$pid" 2>/dev/null || true; wait "$pid" 2>/dev/null || true; }
  done
  rm -rf "$T"
}
trap cleanup EXIT
export HOME="$T/home"; mkdir -p "$HOME"
unset AIVOICEBUS_AGENT AIVOICEBUS_ME AIVOICEBUS_HOST AIVOICEBUS_TOKEN_FILE CLAUDE_ENV_FILE AIVOICEBUS_LABELS # a session's pinned repo would turn on the collision radar

TOKEN="smoke-token-$(od -An -N16 -tx1 /dev/urandom | tr -d ' \n')"
printf '%s' "$TOKEN" >"$T/token"

# The port next to a busy node can already belong to an outbound connection or
# another CI job. Retry bind collisions, and never drive an unrelated listener
# which happens to answer /healthz: verify our token and the expected node name.
smoke_port() { echo $((20000 + RANDOM % 20000)); }
smoke_start_node() { # NODE DATA LOG [extra serve arguments]
  local node=$1 data=$2 log=$3 attempt reply _
  shift 3
  for attempt in $(seq 1 10); do
    SMOKE_PORT=$(smoke_port "$attempt")
    "$BIN" serve --addr "127.0.0.1:$SMOKE_PORT" --data "$data" --token-file "$T/token" --node "$node" "$@" >"$log" 2>&1 &
    SMOKE_PID=$!
    for _ in $(seq 1 100); do
      kill -0 "$SMOKE_PID" 2>/dev/null || break
      reply=$(curl -fsS --max-time 1 -H "Authorization: Bearer $TOKEN" "http://127.0.0.1:$SMOKE_PORT/v1/health" 2>/dev/null) || reply=""
      if [[ $reply == *"\"node\":\"$node\""* ]] && kill -0 "$SMOKE_PID" 2>/dev/null; then return 0; fi
      sleep 0.1
    done
    kill "$SMOKE_PID" 2>/dev/null || true
    wait "$SMOKE_PID" 2>/dev/null || true
    SMOKE_PID=""
    if grep -q 'address already in use' "$log"; then continue; fi
    echo "smoke: node $node failed to start on port $SMOKE_PORT:" >&2
    cat "$log" >&2
    return 1
  done
  echo "smoke: node $node could not bind after 10 attempts:" >&2
  cat "$log" >&2
  return 1
}

smoke_start_node smoke "$T/data" "$T/serve.log"
PID=$SMOKE_PID; PORT=$SMOKE_PORT; SMOKE_PID=""
export AIVOICEBUS_URL="http://127.0.0.1:$PORT" AIVOICEBUS_TOKEN="$TOKEN"
cd "$T" # a non-git directory: the labels in the transcript must not depend on where this runs

norm() {
  sed -E -e "s#$BIN#<BIN>#g" -e "s#$T#<TMP>#g" -e 's/127\.0\.0\.1:[0-9]+/127.0.0.1:<PORT>/g' \
    -e 's/[0-9a-f]{10}/<ID>/g' \
    -e 's/^(- )?<ID>  ([^ ]+)  (now|[0-9]+[mhd] ago)  -> /\1<ID>  \2  <AGE>  -> /' \
    -e 's/[0-9]{2}-[0-9]{2} [0-9]{2}:[0-9]{2}/<TIME>/g' \
    -e 's/ at [0-9]{2}:[0-9]{2} UTC/ at <TIME> UTC/g' \
    -e 's/(^|[^0-9:<])[0-9]{2}:[0-9]{2}(:[0-9]{2})?([^0-9]|$)/\1<TIME>\3/g' \
    -e 's/([A-Z][a-z]{2} [0-9]{1,2} |[0-9]{4} [A-Z][a-z]{2} [0-9]{1,2} )<TIME> [A-Z]{2,5}/<TIME>/g' \
    -e 's/\(commit [^,]+, [a-z0-9]+\/[a-z0-9]+\)/(commit <C>, <PLATFORM>)/' \
    -e 's/aivoicebus [0-9]+\.[0-9]+\.[0-9]+ \(commit/aivoicebus <VER> (commit/' \
    -e 's/release [0-9]+\.[0-9]+\.[0-9]+/release <VER>/g'
}
# step <args...>: run the binary, print command, normalised output and exit code
step() {
  echo "\$ aivoicebus $*" | norm
  local out rc
  set +e; out=$("$BIN" "$@" 2>&1 </dev/null); rc=$?; set -e
  [ -z "$out" ] || printf '%s\n' "$out" | norm
  echo "[exit $rc]"
}
as() { export AIVOICEBUS_ME=$1; }

echo "# no args / unknown command / bad flag"
step
step frobnicate
step send --bogus
step send -h

echo "# identity"
as imac/claude
step whoami

echo "# send, reply, thread"
out=$("$BIN" send --to air/codex "hello there"); echo "\$ aivoicebus send --to air/codex hello there"; echo "$out" | norm
ID=$(echo "$out" | awk '{print $2}')
echo "\$ echo 'from stdin' | aivoicebus send --to air/codex -"
echo 'from stdin' | "$BIN" send --to air/codex - | norm
step send --to air/codex
step send "no target"

echo "# inbox as the recipient"
as air/codex
step hook --tool codex
step inbox
step inbox --ack
step inbox
step inbox --all
step inbox --all --full # whole bodies under their headers: what `inbox` printed before the one-line form
# The random ids choose the first page: normalize its body and continue using its actual cursor.
echo '$ aivoicebus inbox --all --limit 1'
page=$("$BIN" inbox --all --limit 1)
printf '%s\n' "$page" | norm | sed -E 's/(hello there|from stdin)$/<PAGE_BODY>/'
echo '[exit 0]'
PAGE_ID=$(printf '%s\n' "$page" | sed -n 's/.* --after \([0-9a-f]\{10\}\)].*/\1/p')
[ -n "$PAGE_ID" ]
step inbox --all --limit 1 --after "$PAGE_ID" | sed -E 's/(hello there|from stdin)$/<PAGE_BODY>/'
step send --to imac/claude --re "$ID" "answer"
step thread "$ID"
step thread

echo "# a session nobody has seen is refused, --queue keeps it; a body that needs nothing goes as fyi; a question as fyi is warned"
as imac/claude
step send --to air/codex.zz99 --dry-run "the PR is ready"
step send --to air/codex.zz99 --dry-run --queue "the PR is ready"
step send --to air/codex --dry-run "FYI the build is green, no action needed"
step send --to air/codex --dry-run --prio fyi "who owns the gateway?"

echo "# acks, who, whole-host and whole-tool targets"
as imac/claude
step inbox --ack
as other/agent
step send --to imac "to the whole host"
as imac/claude
step inbox
step news --repo
step ack "$ID"
step who | sed -E 's/ +/ /g'

echo "# labels and selectors"
declare_as() { export AIVOICEBUS_LABELS=$2; as "$1"; "$BIN" inbox >/dev/null 2>&1; }
declare_as imac/claude "repo=alpha,tool=claude"
step whoami --labels
declare_as air/codex "repo=beta,tool=codex"
as other/agent; export AIVOICEBUS_LABELS=""
step send --to @repo=alpha "for the alpha repo"
step send --queue --to "@repo=alpha,tool=codex" "alpha codex only" # nobody matches: --queue, or send refuses
step send --to "@bad key=x" "oops"
as imac/claude; export AIVOICEBUS_LABELS="repo=alpha,tool=claude"; step inbox --ack
as air/codex; export AIVOICEBUS_LABELS="repo=beta,tool=codex"; step inbox
step who @repo=alpha
step who @repo=nobody
unset AIVOICEBUS_LABELS

echo "# priority and ttl"
as other/agent
step send --to air/codex --prio urgent "build is broken"
step send --to air/codex --prio fyi --ttl 2h "lunch at noon"
step send --to air/codex "plain question"
step send --to air/codex --prio loud "nope"
step send --to air/codex --ttl 10s "too short"
as air/codex
step hook --tool codex
echo "\$ aivoicebus inbox --all | tail -9"; "$BIN" inbox --all | norm | tail -9

echo "# retract: undo a send (the text is hidden, a tombstone stays; the last message sent is the default)"
as imac/claude
out=$("$BIN" send --to air/codex "sent to the wrong session" 2>&1); echo "\$ aivoicebus send --to air/codex sent to the wrong session"; echo "$out" | norm
RID=$(echo "$out" | awk '$1=="sent"{print $2}')
# The built node runs the release in VERSION, which a test keeps at or after the one that
# introduced retractions, so no node is named as still delivering the message.
retract_step() { step "$@" | sed -E 's/[0-9]{4}-<TIME>/<DATE>/'; }
retract_step retract --dry-run
retract_step retract
retract_step retract "$RID"
retract_step retract --leak "$RID"
as imac/mcp.zzzz # another session of the same machine: with no id it takes nothing back, and names what the machine sent last
retract_step retract
as air/codex
step inbox
echo "\$ aivoicebus inbox --all | tail -2"; "$BIN" inbox --all | norm | tail -2
step thread "$RID"

echo "# leases: run holds a key while its command goes on and frees it after; a held key refuses a second run; globs list"
as imac/claude
step lease run deploy:prod:api --ttl 10m --note "shipping 1.2.3" --settle 0s -- sh -c 'echo "deploying under $AIVOICEBUS_LEASES"; exit 3'
step lease list
step lease take deploy:prod:api --ttl 10m --note "shipping 1.2.3" --settle 0s
step lease take load:prod/scan-a --settle 0s
as air/codex
step lease run deploy:prod:api --settle 0s -- sh -c 'echo "never runs"'
step lease run deploy:prod:api --settle 0s --override-hold short -- true
step lease run deploy:prod:api --settle 0s --override-hold "Florin agreed: the hold is stale" -- sh -c 'echo "ran anyway"'
step lease list 'deploy:*'
step lease list 'load:*' 'hub:*'
step lease list 'nothing:*'
step audit | grep -E 'lease override|^\$|^\[exit' | sed -E 's/[0-9]{4}-[0-9]{2}-[0-9]{2}T<TIME>Z/<UTC>/'   # norm took the clock; the date would go stale
as imac/claude
step inbox --ack
step lease release deploy:prod:api
step lease release load:prod/scan-a
step lease list

echo "# the hook is silent when there is nothing to say, and honours the opt-out file"
as air/codex
step hook --tool codex
( cd "$T" && touch .aivoicebus-off && as other/agent && step send --to air/codex "while opted out" >/dev/null; as air/codex; step hook --tool codex )
rm -f "$T/.aivoicebus-off"
step hook --tool codex

echo "# version and usage"
step version
echo "\$ aivoicebus usage | head -4"; "$BIN" usage >"$T/usage.txt"; head -4 "$T/usage.txt" # not a pipe into head: usage --full is a few pages and dies of SIGPIPE under pipefail when head leaves first
echo "\$ aivoicebus usage --full | head -4"; "$BIN" usage --full >"$T/usage-full.txt"; head -4 "$T/usage-full.txt"

echo "# setup and doctor, in a scratch HOME"
step setup --dry-run --url "$AIVOICEBUS_URL"
step setup --yes --url "$AIVOICEBUS_URL"
step doctor --offline
mkdir -p "$HOME/.local/bin"; cp "$BIN" "$HOME/.local/bin/aivoicebus"
cp "$T/token" "$HOME/.config/aivoicebus/token"; chmod 600 "$HOME/.config/aivoicebus/token"
step doctor --offline
step setup
step doctor
step uninstall --dry-run
step trust-key list

echo "# hand a credential to the agents (piped here; at a terminal it asks with nothing shown)"
echo "\$ printf '<token>' | aivoicebus secret save demo --no-check --host api.example.test"
printf '%s' "$TOKEN" | "$BIN" secret save demo --no-check --host api.example.test 2>&1 | norm
step secret list | sed -E 's/[0-9]{4}-<TIME>/<DATE>/'   # norm turned the month-day and time into <TIME>; the year would go stale
step secret curl demo -- https://evil.example.com/x
step secret curl demo -- -v https://api.example.test/x
step secret rm demo
step secret list

echo "# worker: runs nothing until a sender is allowed; a dry run; one pass; the answer"
as smoke-a/claude.a1
step task smoke-b "what is 6*7"
as smoke-b/worker
step worker --once --exec cat
step worker allow add all
step worker allow add smoke-a
step worker allow list
step worker --dry-run --exec cat
step worker --once --settle 0s --exec cat
step worker --once --settle 0s --exec cat
as smoke-a/claude.a1
step inbox --ack

echo "# not configured"
( unset AIVOICEBUS_URL; export HOME="$T/empty"; mkdir -p "$HOME"; step who )
echo "# wrong token"
( export AIVOICEBUS_TOKEN=wrong-token-0123456789-0123456789; step who )
echo "# hook with the mesh down"
( export AIVOICEBUS_URL=http://127.0.0.1:1; step hook --tool claude )
echo "# a long broadcast is one line at a session start, the whole text one command away; a short direct message is untouched"
as other/agent
BODY="the build VM disk emergency is over: the disk was grown to 512 GB"
for _ in 1 2 3 4 5 6 7 8 9 10; do BODY="$BODY
removed the node_modules of the idle run directories, nothing else changed."; done
echo "\$ echo '<the build VM disk emergency, 11 lines>' | aivoicebus send --force --to all -"
out=$(printf '%s\n' "$BODY" | "$BIN" send --force --to all -); echo "$out" | norm
BID=$(echo "$out" | awk '$1=="sent"{print $2}')
step send --to air/codex "can you look at the build?"
as air/codex
step hook --tool claude
step thread "$BID"
echo "# amend: a correction replaces the original; a session that had not read it gets only the new text, one that had gets it marked as replacing what it read"
as imac/claude.m1
out=$("$BIN" send --to air/amend --queue --prio urgent "deploy to prod at noon" 2>&1); echo "\$ aivoicebus send --to air/amend --queue --prio urgent deploy to prod at noon"; echo "$out" | norm
AMID=$(echo "$out" | awk '$1=="sent"{print $2}')
as air/amend.r1
step inbox --ack
as imac/claude.m1
step amend --dry-run "$AMID" "deploy to prod at 13:00, not noon"
step amend "$AMID" "deploy to prod at 13:00, not noon"
step amend "$AMID" "deploy to prod at 14:00 (the latest correction replaces the correction)"
as air/amend.r1
step inbox --ack
as air/amend.r2
step hook --tool codex
as imac/claude.m1
step thread "$AMID"
as air/amend.r1
step amend "$AMID" "I did not send this"
echo "# an approval is the person's signed decision: an agent's bare approve is refused and the person is pointed at their terminal; a pipe link's key and an approver signature stay out of a message"
as smoke-w/worker
echo "\$ aivoicebus send --to smoke-p/human '[approval needed] the worker on smoke-w would run this task: ...'"
out=$("$BIN" send --to smoke-p/human --queue --prio urgent "[approval needed] the worker on smoke-w would run this task from smoke-a/claude.a1 with write access:
write the notes file

A person approves in a terminal, with the approver passphrase: aivoicebus approve <this id>"); echo "$out" | norm
AID=$(echo "$out" | awk '$1=="sent"{print $2}')
as smoke-a/claude.a1
step reply --re "$AID" approve
step reply --re "$AID" "Approved, go ahead"
step reply --re "$AID" "which repository is this?"
as smoke-p/shell
step answer
step approve "$AID"
as smoke-a/claude.a1
KEY=$(printf 'a%.0s' $(seq 1 64))
SIG="[approver-sig v1 $(printf 'B%.0s' $(seq 1 40))]"
echo "\$ aivoicebus send --to smoke-b/worker 'LINK (5 minutes): https://pipe.example.test/#smokeid1~<64 hex characters>'"
set +e; out=$("$BIN" send --to smoke-b/worker "LINK (5 minutes): https://pipe.example.test/#smokeid1~$KEY" 2>&1 </dev/null); rc=$?; set -e
echo "$out" | norm; echo "[exit $rc]"
echo "\$ aivoicebus send --to smoke-b/worker 'done, signed: [approver-sig v1 <base64>]'"
set +e; out=$("$BIN" send --to smoke-b/worker "done, signed: $SIG" 2>&1 </dev/null); rc=$?; set -e
echo "$out" | norm; echo "[exit $rc]"
echo "# the test lane: a test message reaches only a session that opted in and asked for it, never a hook or a plain read; selftest checks the nodes hide it; pause --only stops one session"
as lap/claude.t1
step send --test --to lap/claude.t2 "calc 17*23"
as lap/claude.t2
step inbox --test
AIVOICEBUS_TEST=1 "$BIN" inbox >/dev/null 2>&1 # opts in: the session declares test=on with its reads (quietly: the broadcast above waits here too)
as lap/claude.t1
out=$("$BIN" send --test --to lap/claude.t2 "calc 17*23" 2>&1); echo "\$ aivoicebus send --test --to lap/claude.t2 \"calc 17*23\""; echo "$out" | norm
TID=$(echo "$out" | awk '$1=="sent"{print $2}')
as lap/claude.t2
step hook --tool claude
step inbox
step thread "$TID"
( export AIVOICEBUS_TEST=1; step inbox --test; step thread --test "$TID" )
as lap/claude.t1
step pause --only lap
step pause --only lap/claude.t2 --test --for 30m "too long for a test"
echo "\$ aivoicebus selftest"; "$BIN" selftest 2>&1 </dev/null | sed -E 's/ +[0-9]+ms/ <MS>/; s/^selftest passed \([0-9]+ms\)/selftest passed (<MS>)/' | norm
echo "# owner records: a machine records that it answers for a subject; a send to owner:SUBJECT reaches the session there that has the role; an unpinned record is never used for an urgent message; nobody live goes to the person"
onorm() { sed -E -e 's/([0-9]+[hms])+ ago/<AGE> ago/g' -e 's/expires in [0-9]+h/expires in <N>h/g' -e 's/ ([0-9]+[hms])+ +[0-9]+h +(signed)/ <AGE> <N>h \2/' -e 's/until .* \(lease/until <WHEN> (lease/'; }
as own-a/claude.pve1
AIVOICEBUS_LABELS="role=pve" "$BIN" inbox >/dev/null 2>&1 # a session that claims the role is live on own-a
as own-a/claude.fce3
step owner set 0mcp:vm701 --role pve --person ana | onorm
step owner set '0mcp:*' --person ana | onorm
step owner set 'bad subject' | onorm
as own-b/claude.b1
step owner get 0mcp:vm701 | onorm
step owner get 0mcp:vm999 | onorm
step owner get service:nothing | onorm
step owner list | onorm
out=$("$BIN" send --to owner:0mcp:vm701 "who tunes the pool?" 2>&1); echo "\$ aivoicebus send --to owner:0mcp:vm701 who tunes the pool?"; echo "$out" | norm | onorm
step send --to owner:0mcp:vm701 --prio urgent "stop the pool" | onorm
step owner trust 'own-a/claude.*'
step send --dry-run --to owner:0mcp:vm701 --prio urgent "stop the pool" | onorm
step task owner:0mcp:vm999 --person "restart vm999" | onorm
step lease take owner:0mcp:vm701
as own-a/claude.pve1
echo "\$ aivoicebus inbox --full | grep -A1 'own-b/claude.b1 ->'"; "$BIN" inbox --full 2>&1 | norm | grep -A1 'own-b/claude.b1 ->' # the session that has the role got it
step lease list
as own-a/claude.fce3
step owner rm 0mcp:vm701 | onorm
step owner rm 0mcp:vm701 | onorm
echo "# deadlines: --reply-by says what became of a message instead of taking silence for consent (read and no reply: exit 0; nobody read it: exit 8); --until turns an offer nobody takes into 'not doing it'"
as imac/claude.d1
stepd() { step "$@" 2>&1 | sed -E 's/\(in [0-9hms.]+\)/(in <SPAN>)/'; }
stepd send --to air/dl.r1 --queue --dry-run "deploying at 15:40Z; reply if you are mid-change" --reply-by 15m --escalate machine,person
( sleep 1; AIVOICEBUS_ME=air/dl.r1 "$BIN" inbox --ack >/dev/null 2>&1 ) &
RD=$!
stepd send --to air/dl.r1 --queue "deploying at 15:40Z; reply if you are mid-change" --reply-by 3s
wait "$RD"
stepd send --to air/dl.r2 --queue "force-pushing branch x, tell me now" --reply-by 2s
stepd send --to air/dl.r2 --queue --reply-by 25h "too far away"
echo "\$ aivoicebus task air/dl.r3 --queue \"take the 5pm backup\" --until 1m --detach"
out=$("$BIN" task air/dl.r3 --queue "take the 5pm backup" --until 1m --detach 2>&1 </dev/null); echo "$out" | sed -E 's/\(in [0-9hms.]+\)/(in <SPAN>)/' | norm
OFFER=$(echo "$out" | awk '$1=="sent"{print $2}')
stepd status "$OFFER"
echo "# a session that ends: --or-successor lets the nodes hand a message to the session that replaces it once it has been gone for 15 minutes (reply does by default); it applies to one exact session only"
as lap/claude.o2
"$BIN" inbox >/dev/null 2>&1 # declares the session, so it is live to the sends below (quietly: the broadcasts above wait here too)
as lap/claude.o1
step send --to lap/claude.o2 --or-successor --dry-run "the answer you asked for"
step send --to lap --or-successor "to a machine"
step send --to lap/claude.o2 --or-successor --file /dev/null "x"
out=$("$BIN" send --to lap/claude.o2 --or-successor "the answer you asked for" 2>&1); echo "\$ aivoicebus send --to lap/claude.o2 --or-successor the answer you asked for"; echo "$out" | norm
OID=$(echo "$out" | awk '$1=="sent"{print $2}')
as lap/claude.o2
step reply --re "$OID" --dry-run "got it"
step reply --re "$OID" --or-successor=false --dry-run "got it"
echo "# two messages with one id: a node refuses the second (the sender draws a new id and sends again); the same message again is still the first"
as idt/claude.a1
post_id() { # FROM BODY: one POST /v1/send under a hand-chosen id; the status and the refusal word, which the CLI turns into a second try
  echo "\$ POST /v1/send from=$1 body=\"$2\"" | norm
  curl -sS -o /dev/null -D - -X POST -H "Authorization: Bearer $TOKEN" -d "{\"id\":\"00aa11bb22\",\"from\":\"$1\",\"to\":\"idt/claude.b2\",\"body\":\"$2\"}" "$AIVOICEBUS_URL/v1/send" |
    tr -d '\r' | grep -iE '^(HTTP/|x-aivoicebus-refused:)' | sed -E 's#^HTTP/[0-9.]+ #status #'
}
post_id idt/claude.a1 "first words"
post_id idt/claude.c3 "other words"
post_id idt/claude.a1 "first words"
step thread 00aa11bb22
echo "# targets that reach nobody: a selector none of whose sessions is live is refused like a stale session; claude.q4 with no machine goes to the one live session of that name; a session that has read nothing for 2h is warned about (a second node whose roster was saved hours ago)"
ago_iso() { # SECONDS: that long ago in UTC, by GNU date or BSD date
  local now s
  now=$(date +%s); s=$((now - $1))
  date -u -d "@$s" +%Y-%m-%dT%H:%M:%SZ 2>/dev/null || date -u -r "$s" +%Y-%m-%dT%H:%M:%SZ
}
(umask 077; mkdir -p "$T/quiet")
# One timestamp for the sessions seen "just now": equal times are listed by name, two date calls can straddle a second.
just=$(ago_iso 1)
printf '{"lap/claude.q1":{"at":"%s","labels":{"repo":"quiet"},"labels_at":"%s"},"air/codex.q2":{"at":"%s","labels":{"repo":"quiet"}},"lap/claude.q3":{"at":"%s","labels":{"repo":"other"}},"air/claude.q3":{"at":"%s"},"lap/claude.q4":{"at":"%s"}}' \
  "$(ago_iso 7200)" "$(ago_iso 7200)" "$(ago_iso 18000)" "$just" "$just" "$just" >"$T/quiet/presence.json"
smoke_start_node quiet "$T/quiet" "$T/serve2.log"
PID2=$SMOKE_PID; PORT2=$SMOKE_PORT; SMOKE_PID=""
MAIN_URL=$AIVOICEBUS_URL
export AIVOICEBUS_URL="http://127.0.0.1:$PORT2"
as imac/claude.qx
step send --to @repo=quiet "hold the deploy: a checkpoint is running"
step send --to @repo=quiet --queue "hold the deploy: a checkpoint is running"
step send --to claude.q4 --dry-run "is the gateway up?"
step send --to claude.q4 "is the gateway up?"
step send --to claude.q3 "x"
step send --to codex.q2 "x"
step send --to claude.zz99 "x"
as lap/claude.q1
step send --to lap/claude.q3 "step 4 of 9 done" # its sends move its last-seen, not its last read
as imac/claude.qx
step send --to lap/claude.q1 "pause before the deploy"
step send --to lap/claude.q1 --read-within 3h "pause before the deploy, please"
kill "$PID2" 2>/dev/null || true; wait "$PID2" 2>/dev/null || true
PID2=""
export AIVOICEBUS_URL=$MAIN_URL
echo "# what a machine has: each client works out a few facts about its own machine (yes/no, alias names, versions, never a file's contents) and declares them with its labels, so who --has answers without a task to every machine; a machine that said nothing is unknown, never a no"
mkdir -p "$T/keyhome/.config/aivoicebus" "$T/keyhome/.fleet-guard"
printf 'not-for-anyone\n' >"$T/keyhome/.config/aivoicebus/release-signing.key"
printf '0.3.13\n' >"$T/keyhome/.fleet-guard/VERSION"
( unset AIVOICEBUS_ME; export HOME="$T/keyhome" AIVOICEBUS_HOST=keymac AIVOICEBUS_AGENT=claude.k1 AIVOICEBUS_FACT_SSH=off AIVOICEBUS_LABELS="host=keymac,team=facts"
  "$BIN" inbox >/dev/null 2>&1 ) # keymac works its facts out (the host is pinned so the transcript does not name this machine)
as plain/codex.p1
AIVOICEBUS_LABELS="has=none,team=facts" "$BIN" inbox >/dev/null 2>&1 # says it has nothing
as old/claude.o1
AIVOICEBUS_LABELS="team=facts" "$BIN" inbox >/dev/null 2>&1 # a client that says nothing
as asker/claude.q1
step who --has signing-key @team=facts
step who --has 'fleet-guard:0.3.*' @team=facts
step who --has ssh:0own_bastion @team=facts
step who --has token
echo "\$ GET /v1/roster | grep -c not-for-anyone   # the key file was looked at, never read: its contents reached no node"
curl -sS -H "Authorization: Bearer $TOKEN" "$AIVOICEBUS_URL/v1/roster?all=1" | grep -c not-for-anyone || true
echo "# a machine behind the release the nodes hold: one line for the person at session start, at most once a day, and in status; no task goes out (fleet update sends nothing, --apply included); auto-update stays off until the person turns it on in their own terminal, and an agent's session is refused"
mkdir -p "$T/rel"; printf '{"schema":1,"version":"99.0.0","files":{}}' >"$T/rel/manifest.json" # a node that holds a newer release (announced, never installed here)
smoke_start_node smoke3 "$T/data3" "$T/serve3.log" --release-dir "$T/rel"
PID3=$SMOKE_PID; PORT3=$SMOKE_PORT; SMOKE_PID=""
MAIN_URL=$AIVOICEBUS_URL
export AIVOICEBUS_URL="http://127.0.0.1:$PORT3"
vnorm() { norm | sed -E -e 's/runs [0-9]+\.[0-9]+\.[0-9]+/runs <VER>/g' -e 's/[0-9]+\.[0-9]+\.[0-9]+ here; nodes run [0-9]+\.[0-9]+\.[0-9]+/<VER> here; nodes run <VER>/' -e 's/\(this is [0-9]+\.[0-9]+\.[0-9]+\)/(this is <VER>)/' -e 's/; 99\.0\.0 is available/; <VER> is available/'; }
as skew/claude.s1
echo "\$ aivoicebus hook --tool claude"; "$BIN" hook --tool claude </dev/null 2>&1 | vnorm
echo "\$ aivoicebus hook --tool claude   (again the same day: nothing)"; "$BIN" hook --tool claude </dev/null 2>&1 | vnorm
echo "\$ aivoicebus status | grep release"; "$BIN" status </dev/null 2>&1 | grep release | vnorm
step update --auto status
export AIVOICEBUS_AGENT=claude.s1
step update --auto on
unset AIVOICEBUS_AGENT
step update --auto run
step update --auto tick
step update --auto off
step update --auto on --force
step fleet update --apply
kill "$PID3" 2>/dev/null || true; wait "$PID3" 2>/dev/null || true
PID3=""
export AIVOICEBUS_URL=$MAIN_URL
echo "# a task to a machine is offered to one session there at a time; decline passes it on at once and tells the sender why; the last decline tells the person, and a new session is offered it"
for s in ofr/claude.a1 ofr/claude.b2; do as "$s"; "$BIN" inbox >/dev/null 2>&1; done # two sessions are about on ofr
stepo() { step "$@" | sed -E 's/\([0-9hms.]+ ago\)/(<AGO>)/'; } # how long ago a read was depends on how fast the host is
as imac/claude.of
out=$("$BIN" task ofr "rotate the staging certificate" 2>&1); echo "\$ aivoicebus task ofr rotate the staging certificate"; echo "$out" | norm
OT=$(echo "$out" | awk '$1=="sent"{print $2}')
as ofr/claude.a1
step queue
as ofr/claude.b2
step queue
as ofr/claude.a1
step decline "$OT" "busy with the parser"
step decline "$OT" "again"
as ofr/claude.b2
step queue
step decline "$OT" "no access to staging"
as imac/claude.of
step decline "$OT"
stepo status "$OT"
as ofr/claude.c3
step hook --tool claude
step claim "$OT" --settle 0s
as imac/claude.of
stepo status "$OT"
echo "# a task for an install carries its own check: a machine that has it closes it, shown to no session; one list of what machines should have is compared by each, one line, nothing installed"
as imac/claude.of
out=$("$BIN" task des --install aivoicebus 0.1.0 2>&1); echo "\$ aivoicebus task des --install aivoicebus 0.1.0"; echo "$out" | norm
DT=$(echo "$out" | awk '$1=="sent"{print $2}')
step task des "upgrade gh to 2.50.0" --dry-run
step desired set aivoicebus 999.0.0 --why "the next one"
step desired set hook:claude-question
step desired set 'file:~/no such'
as des/claude.d1
step queue
step hook --tool claude
as des/claude.d2
step hook --tool claude # the same day: what is missing was said
step inbox
step desired
as imac/claude.of
step thread "$DT"
echo "# asking a group what the bus knows: a held lease answers a question about its key and nothing is sent; a notice (an fyi to a group) does not end a wait"
as hold/zed.h1
"$BIN" inbox --ack >/dev/null 2>&1 # declares the session, and clears the earlier broadcasts
step lease take deploy:smoke:api --note "shipping" --settle 0s
as ask/claude.q9
step send --to '*/zed' --kind question --about deploy:smoke:api "is anyone deploying?"
step send --to '*/zed' --kind question --about migrate:smoke --dry-run "is anyone migrating?"
step send --to '*/zed' --prio fyi "the new build host is ready"
as hold/zed.h1
step wait --for 1500ms --every 1s
step wait --notices --for 5s
kill "$PID" 2>/dev/null || true; wait "$PID" 2>/dev/null || true; PID="" # the node is stopped before the EXIT trap removes its data: one still flushing on SIGTERM made that rm fail ("Directory not empty") and the script exit 1
