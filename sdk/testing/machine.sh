#!/bin/sh
# Runs a command with a private SSH server on this computer and a paired machine
# called "box". Changes nothing outside of a temporary folder.
#
#   sdk/testing/machine.sh npm test
#
# The command gets:
#   HOP_BIN     the hop program (if set already, that one is used)
#   HOP_HOME    --home of the agent's side. "box" is paired there
#   HOP_TARGET  --home of the machine. For the owner: hop --home "$HOP_TARGET" mode host
#   HOP_FOLDER  the shared folder of the machine
# "box" has a login for claude, which is a small script here.
#   HOP_SSHD_PID, HOP_PORT
set -eu
root=$(cd "$(dirname "$0")/../.." && pwd)
dir=$(mktemp -d "${TMPDIR:-/tmp}/hop-sdk.XXXXXX")
dir=$(cd "$dir" && pwd -P)
pid=
clean() {
  code=$?
  trap - EXIT
  [ -x "$HOP_BIN" ] && "$HOP_BIN" --home "$dir/target" kill >/dev/null 2>&1
  [ -n "$pid" ] && kill "$pid" 2>/dev/null
  [ $code -ne 0 ] && [ -f "$dir/sshd.log" ] && grep -v "BSM audit" "$dir/sshd.log" | tail -5 >&2
  rm -rf "$dir"
  exit $code
}
if [ -z "${HOP_BIN:-}" ]; then
  HOP_BIN="$dir/hop"
  (cd "$root" && go build -o "$HOP_BIN" .)
fi
trap clean EXIT
trap 'exit 130' INT TERM

ssh-keygen -q -t ed25519 -N "" -f "$dir/hostkey"
: >"$dir/authorized_keys"
for try in 1 2 3 4 5; do
  port=$((20000 + ($$ * 7 + try * 1009) % 40000))
  cat >"$dir/sshd_config" <<CONF
ListenAddress 127.0.0.1
Port $port
HostKey $dir/hostkey
AuthorizedKeysFile $dir/authorized_keys
PidFile none
StrictModes no
PasswordAuthentication no
KbdInteractiveAuthentication no
MaxStartups 100
CONF
  /usr/sbin/sshd -D -e -f "$dir/sshd_config" 2>"$dir/sshd.log" &
  pid=$!
  n=0
  while kill -0 $pid 2>/dev/null && [ $n -lt 50 ]; do
    grep -q "Server listening" "$dir/sshd.log" && break 2
    n=$((n + 1))
    sleep 0.1
  done
  kill $pid 2>/dev/null || true
  pid=
done
[ -n "$pid" ] || { echo "sshd did not start" >&2; exit 1; }

code=$("$HOP_BIN" --home "$dir/target" share --ssh --address 127.0.0.1 --port "$port" --name box \
  --dir "$dir/folder" --authorized-keys "$dir/authorized_keys" | grep -o 'hop_[A-Za-z0-9_-]*')
"$HOP_BIN" --home "$dir/agent" add "$code" >/dev/null

# An agent that only tells how it was started, and whether it sees the key.
mkdir "$dir/agents"
cat >"$dir/agents/claude" <<'AGENT'
#!/bin/sh
echo "$@"
if env | grep -q REALKEY; then echo "key visible"; else echo "key hidden"; fi
AGENT
chmod +x "$dir/agents/claude"
echo REALKEY | PATH="$dir/agents:$PATH" "$HOP_BIN" --home "$dir/target" login claude --url http://127.0.0.1:1 >/dev/null

export HOP_BIN HOP_HOME="$dir/agent" HOP_TARGET="$dir/target" HOP_FOLDER="$dir/folder" HOP_PORT="$port" HOP_SSHD_PID="$pid"
"$@"
