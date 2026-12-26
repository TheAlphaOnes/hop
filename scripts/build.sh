#!/bin/sh
# Builds hop for each system into dist/. The same source and the same Go give
# the same bytes, so anybody can check a release:
#   scripts/build.sh && (cd dist && shasum -a 256 -c SHA256SUMS)
set -eu
cd "$(dirname "$0")/.."
rm -rf dist
mkdir dist
for system in linux/amd64 linux/arm64 darwin/amd64 darwin/arm64 windows/amd64 windows/arm64; do
  name="hop-$(echo $system | tr / -)"
  case $system in windows/*) name="$name.exe" ;; esac
  CGO_ENABLED=0 GOOS=${system%/*} GOARCH=${system#*/} \
    go build -trimpath -buildvcs=false -ldflags "-s -w -buildid=" -o "dist/$name" .
done
cd dist
if command -v sha256sum >/dev/null; then sha256sum hop-*; else shasum -a 256 hop-*; fi >SHA256SUMS
