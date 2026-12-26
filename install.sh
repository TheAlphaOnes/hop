#!/bin/sh
# Installs hop from its latest release, after checking its checksum:
#   curl -fsSL https://raw.githubusercontent.com/TheAlphaOnes/hop/master/install.sh | sh
#
#   HOP_VERSION=v0.4.0   another version than the latest
#   HOP_INSTALL=/dir     another folder than the usual one
set -eu

fail() {
  echo "hop: $*" >&2
  exit 1
}

# All of it is in a function, so that half a download runs nothing.
main() {
  system=$(uname -s | tr '[:upper:]' '[:lower:]')
  [ "$(uname -o 2>/dev/null || true)" != Android ] || system=android
  arch=$(uname -m)
  case $system in
    sunos) system=illumos ;;
    linux | darwin | android | freebsd | openbsd | netbsd | dragonfly) ;;
    *) fail "there is no download for $system; on Windows, take hop-windows-*.exe from https://github.com/TheAlphaOnes/hop/releases" ;;
  esac
  case $arch in
    x86_64 | amd64 | i86pc) arch=amd64 ;;
    aarch64 | arm64) arch=arm64 ;;
    armv6* | armv7* | armv8l) arch=arm ;;
    i386 | i686) arch=386 ;;
    loongarch64) arch=loong64 ;;
    mips64) arch=mips64le ;;
  esac
  name=hop-$system-$arch

  if [ -n "${HOP_INSTALL:-}" ]; then
    folder=$HOP_INSTALL
  elif [ "$system" = android ]; then
    folder=$PREFIX/bin
  elif [ "$(id -u)" = 0 ]; then
    folder=/usr/local/bin
  else
    folder=$HOME/.local/bin
  fi
  from=https://github.com/TheAlphaOnes/hop/releases/latest/download
  [ -z "${HOP_VERSION:-}" ] || from=https://github.com/TheAlphaOnes/hop/releases/download/$HOP_VERSION
  from=${HOP_DOWNLOAD:-$from} # for the test of this script

  if command -v curl >/dev/null; then
    get() { curl -fsSL -o "$2" "$1"; }
  elif command -v wget >/dev/null; then
    get() { wget -qO "$2" "$1"; }
  else
    fail "this needs curl or wget"
  fi
  if command -v sha256sum >/dev/null; then
    sum() { sha256sum "$1"; }
  elif command -v shasum >/dev/null; then
    sum() { shasum -a 256 "$1"; }
  else
    fail "this needs sha256sum or shasum, to check the download"
  fi

  mkdir -p "$folder"
  new=$(mktemp -d "$folder/.hop.XXXXXX") # beside its place, so that mv is one step
  trap 'rm -rf "$new"' EXIT
  get "$from/SHA256SUMS" "$new/sums" || fail "can't download $from/SHA256SUMS"
  want=$(awk -v name="$name" '$2 == name { print $1 }' "$new/sums")
  [ -n "$want" ] || fail "there is no download for $system/$arch; build it with: go install github.com/TheAlphaOnes/hop@latest"
  get "$from/$name" "$new/hop" || fail "can't download $from/$name"
  got=$(sum "$new/hop" | cut -d ' ' -f 1)
  [ "$got" = "$want" ] || fail "the checksum of the download is wrong; nothing was installed"
  chmod 755 "$new/hop"
  version=$("$new/hop" --version) || fail "the program does not run on this system"
  mv -f "$new/hop" "$folder/hop"

  echo "Installed $version in $folder"
  case ":$PATH:" in
    *":$folder:"*) ;;
    *) printf 'It is not in your PATH yet. Add this to your shell profile:\n\n  export PATH="%s:$PATH"\n\n' "$folder" ;;
  esac
  echo "On the machine to control:  hop share --direct"
  echo "Then here or elsewhere:     hop add <code>"
}

main
