#!/bin/sh
# Tests hop on this system against a machine that is there already:
#   scripts/test-system.sh <hop program> <code>...
# .github/workflows/systems.yml does so in virtual machines.
set -eu
hop=$1
shift
dir=$(mktemp -d)
trap 'rm -rf "$dir"' EXIT
uname -a
"$hop" --version
dd if=/dev/urandom of="$dir/big" bs=65536 count=48 2>/dev/null
for code; do
  hop() { "$hop" --home "$dir/home" "$@"; }
  hop add "$code" --name box
  hop status
  [ "$(hop run box "echo hi")" = hi ]
  got=0
  hop run box "exit 7" || got=$?
  [ $got -eq 7 ]
  hop exec box -- cat <"$dir/big" | cmp - "$dir/big"
  job=$(hop start @linux "echo first; sleep 1; echo last")
  [ "$(hop logs -f box "$job")" = "first
last" ]
  hop copy "$dir/big" box:big
  hop copy box:big "$dir/back"
  cmp "$dir/big" "$dir/back"
  hop remove box
  rm "$dir/back"
  echo "ok"
done
