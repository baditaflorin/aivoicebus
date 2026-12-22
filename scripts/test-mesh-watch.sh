#!/usr/bin/env bash
# deploy/mesh-watch.sh against a stand-in curl: what it says, how often, and after a failed post.
set -euo pipefail
cd "$(dirname "$0")/.."
T="$(mktemp -d)"
trap 'rm -rf "$T"' EXIT
mkdir "$T/bin" "$T/up"
cat >"$T/bin/curl" <<'EOF'
#!/usr/bin/env bash
# A probe answers when the host has a file in $T/up; a post is appended to $T/said unless $T/post-fails.
url="${*: -1}" body=""
while [ $# -gt 0 ]; do [ "$1" = --data-binary ] && body="$2"; shift; done
if [ -n "$body" ]; then [ -e "$T/post-fails" ] && exit 22; echo "$body" >>"$T/said"; exit 0; fi
host="${url#http://}"; [ -e "$T/up/${host%%/*}" ]
EOF
chmod +x "$T/bin/curl"
export T

run() { # run AT_SECONDS
  : >"$T/said"
  PATH="$T/bin:$PATH" MESH_WATCH_NODES="a=http://a b=http://b c=http://c" MESH_WATCH_ALERT="http://alerts/t" \
    MESH_WATCH_STATE="$T/state" MESH_WATCH_NOW="$1" bash deploy/mesh-watch.sh >/dev/null 2>&1
}
said() { grep -c "" "$T/said" || true; }
expect() { # expect COUNT PATTERN WHAT
  [ "$(said)" = "$1" ] || { echo "FAIL: $3: said $(said) thing(s): $(cat "$T/said")" >&2; exit 1; }
  [ -z "$2" ] || grep -q "$2" "$T/said" || { echo "FAIL: $3: no '$2' in: $(cat "$T/said")" >&2; exit 1; }
}

touch "$T/up/a" "$T/up/b" "$T/up/c"
run 1000; expect 0 "" "all up"
rm "$T/up/c"
run 1100; expect 0 "" "one just went down"
run 4699; expect 0 "" "down for less than an hour"
run 4700; expect 1 "node c .*60 min" "down for an hour"
run 5000; expect 0 "" "said once"
touch "$T/up/c"
run 5100; expect 1 "node c answers again" "recovery"
rm "$T/up/b" "$T/up/c"
run 6000; expect 0 "" "below the minimum once"
run 6300; expect 1 "only 1 of 3" "below the minimum twice"
run 6600; expect 0 "" "below the minimum said once"
touch "$T/up/b"
run 6900; expect 1 "2 of 3 nodes answer again" "back above the minimum"
touch "$T/post-fails"
run 9700; expect 0 "" "the post fails"
rm "$T/post-fails"
run 9800; expect 1 "node c " "and is tried again"
echo "mesh watch: ok"
