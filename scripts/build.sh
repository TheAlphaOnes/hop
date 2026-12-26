#!/bin/sh
# Builds hop for each system into dist/. The same source and the same Go give
# the same bytes, so anybody can check a release:
#   scripts/build.sh && (cd dist && shasum -a 256 -c SHA256SUMS)
set -eu
cd "$(dirname "$0")/.."
rm -rf dist
mkdir dist
systems="
  linux/amd64 linux/arm64 linux/arm linux/386 linux/riscv64 linux/ppc64le linux/s390x linux/loong64 linux/mips64le
  darwin/amd64 darwin/arm64
  windows/amd64 windows/arm64 windows/386
  android/arm64
  freebsd/amd64 freebsd/arm64 openbsd/amd64 openbsd/arm64 netbsd/amd64 dragonfly/amd64 illumos/amd64"
for system in $systems; do
  name="hop-$(echo $system | tr / -)"
  case $system in windows/*) name="$name.exe" ;; esac
  CGO_ENABLED=0 GOARM=6 GOOS=${system%/*} GOARCH=${system#*/} \
    go build -trimpath -buildvcs=false -ldflags "-s -w -buildid=" -o "dist/$name" .
done
cd dist
if command -v sha256sum >/dev/null; then sha256sum hop-*; else shasum -a 256 hop-*; fi >SHA256SUMS
