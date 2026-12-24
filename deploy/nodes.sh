# shellcheck shell=bash
# Sourced by the deploy scripts (bash). Reads deploy/nodes.conf into NODES, one
# "name:alias:ip" entry per node, and offers node_urls. AIVOICEBUS_NODES_CONF points
# it at another list (the lab, a staging mesh).
#
# A node line may end in options, for a node that is run its own way (another unit name or
# binary path, health served on another address):
#   name:alias:ip unit=NAME bin=/PATH health=IPv4:PORT tokencred=/PATH
# NODES holds name:alias:ip alone; the options are asked for with node_opt and node_custom.
# Such a node is upgraded only binary-only (deploy/install.sh --binary-only): no script writes
# its unit or its settings. Its token file is written only when its line has tokencred=: the file
# its unit loads as the encrypted systemd credential "token" (LoadCredentialEncrypted=token:PATH).
# tokencred= needs unit=, the unit that is restarted.
NODES=()
NODE_OPTS=()
while IFS= read -r _line || [ -n "$_line" ]; do
  _node=""; _opts=""
  read -r _node _opts <<<"$_line" || true
  case "$_node" in '' | '#'*) continue ;; esac
  read -r -a _list <<<"$_opts" || true
  for _o in ${_list[@]+"${_list[@]}"}; do
    _ok=0 # the values travel inside remote shell commands: plain characters only
    case "$_o" in
      unit=*) [[ "${_o#*=}" =~ ^[A-Za-z0-9_@][A-Za-z0-9_.@-]*$ ]] && _ok=1 ;;
      bin=* | tokencred=*) [[ "${_o#*=}" =~ ^(/[A-Za-z0-9_][A-Za-z0-9_.-]*)+$ ]] && _ok=1 ;;
      health=*) [[ "${_o#*=}" =~ ^([0-9]{1,3}\.){3}[0-9]{1,3}:[0-9]{1,5}$ ]] && _ok=1 ;;
    esac
    [ "$_ok" = 1 ] || { echo "nodes.conf: '$_o' on the line of ${_node%%:*} is not unit=NAME, bin=/PATH, health=IPv4:PORT or tokencred=/PATH" >&2; exit 2; }
  done
  case " $_opts " in
    *" tokencred="*) case " $_opts " in *" unit="*) ;; *) echo "nodes.conf: the line of ${_node%%:*} has tokencred= and no unit=" >&2; exit 2 ;; esac ;;
  esac
  NODES+=("$_node")
  NODE_OPTS+=("$_opts")
done <"${AIVOICEBUS_NODES_CONF:-$(dirname "${BASH_SOURCE[0]}")/nodes.conf}"
unset _line _node _opts _list _o _ok

# node_opt <name> <key> <default>: an option of that node's line.
node_opt() {
  local i=0 n o
  for n in "${NODES[@]}"; do
    if [ "${n%%:*}" = "$1" ]; then
      for o in ${NODE_OPTS[$i]}; do # checked above: no spaces, no globs
        case "$o" in "$2="*) printf '%s\n' "${o#*=}"; return 0 ;; esac
      done
      break
    fi
    i=$((i + 1))
  done
  printf '%s\n' "$3"
}

# node_custom <name>: the node is run its own way (its line has options).
node_custom() {
  [ -n "$(node_opt "$1" unit "")$(node_opt "$1" bin "")$(node_opt "$1" health "")$(node_opt "$1" tokencred "")" ]
}

# node_urls prints the comma-separated client URL list, e.g. http://ip1:7777,http://ip2:7777
node_urls() {
  local n ip
  for n in "${NODES[@]}"; do
    IFS=: read -r _ _ ip <<<"$n"
    printf 'http://%s:%s\n' "$ip" "${PORT:-7777}"
  done | paste -sd, -
}
