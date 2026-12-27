#!/bin/sh
# The container image as the machine: one code, then no questions.
set -eu
cd "$(dirname "$0")/.."
dir=$(mktemp -d)
box=hop-test-$$
clean() {
  code=$?
  [ $code -eq 0 ] || docker logs "$box" >&2 || true
  docker rm -f "$box" >/dev/null 2>&1 || true
  docker rmi "$box" >/dev/null 2>&1 || true
  rm -rf "$dir"
  exit $code
}
trap clean EXIT
CGO_ENABLED=0 go build -o "$dir/hop" .
mkdir "$dir/image"
cp "$dir/hop" "$dir/image/hop-linux-$(go env GOARCH)"
docker build -q -f Dockerfile -t "$box" "$dir/image" >/dev/null
docker run -d --init --name "$box" -p 127.0.0.1:4670:4670 "$box" >/dev/null
here() { "$dir/hop" --home "$dir/home" "$@"; }
expect() {
  want=$1
  shift
  got=$(here "$@" 2>&1) || { echo "hop $*: $got" >&2; exit 1; }
  case $got in *"$want"*) echo "ok: hop $*" ;; *) echo "hop $*: want $want, got: $got" >&2; exit 1 ;; esac
}

for try in 1 2 3 4 5; do
  docker exec "$box" hop share --direct --address 127.0.0.1 --name box >"$dir/share" 2>&1 && break
  sleep 1
done
cat "$dir/share" | sed 's/hop_[A-Za-z0-9_-]*/hop_.../'
here add "$(grep -o 'hop_[A-Za-z0-9_-]*' "$dir/share")"
expect "mode: full" info box
expect "uid=0" run box id
expect "Debian" run --dir /etc box "cat os-release"
expect "IS_SANDBOX=1" run box env # or Claude Code refuses to work as root
job=$(here start box "touch /opt/started; while [ ! -e /opt/go ]; do sleep 0.1; done; echo finished")
expect "" run box "touch /opt/go"
expect "finished" logs -f box "$job"

# The pairing is for good, also after a restart.
docker restart "$box" >/dev/null
for try in 1 2 3 4 5; do here info box >/dev/null 2>&1 && break; sleep 1; done
expect "uid=0" run box id
