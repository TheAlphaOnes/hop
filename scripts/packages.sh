#!/bin/sh
# Writes the files with which Homebrew and Scoop install a release, from its checksums:
#   scripts/packages.sh v0.5.0 SHA256SUMS
set -eu
version=${1#v}
sums=$(cat "$2")
cd "$(dirname "$0")/.."
from=https://github.com/TheAlphaOnes/hop/releases/download/v$version
about="Machines for coding agents: run commands, jobs and agents on your servers"
sum() {
  got=$(echo "$sums" | awk -v name="$1" '$2 == name { print $1 }')
  [ ${#got} -eq 64 ] || { echo "no checksum for $1" >&2; exit 1; }
  echo "$got"
}
# Each one alone, because sh goes on when the one in a text below fails.
mac_arm=$(sum hop-darwin-arm64) mac_intel=$(sum hop-darwin-amd64)
linux_arm=$(sum hop-linux-arm64) linux_intel=$(sum hop-linux-amd64)
win_arm=$(sum hop-windows-arm64.exe) win_intel=$(sum hop-windows-amd64.exe) win_32=$(sum hop-windows-386.exe)

mkdir -p Formula bucket
cat >Formula/hop.rb <<END
# Written by scripts/packages.sh for each release.
class Hop < Formula
  desc "$about"
  homepage "https://github.com/TheAlphaOnes/hop"
  version "$version"
  license "Apache-2.0"

  on_macos do
    on_arm do
      url "$from/hop-darwin-arm64"
      sha256 "$mac_arm"
    end
    on_intel do
      url "$from/hop-darwin-amd64"
      sha256 "$mac_intel"
    end
  end

  on_linux do
    on_arm do
      url "$from/hop-linux-arm64"
      sha256 "$linux_arm"
    end
    on_intel do
      url "$from/hop-linux-amd64"
      sha256 "$linux_intel"
    end
  end

  def install
    bin.install Dir["hop-*"].first => "hop"
    chmod 0555, bin/"hop" # a download has no right to run
    bin.install_symlink "hop" => "git-remote-hop" # for hop:// addresses
    generate_completions_from_executable(bin/"hop", "completion")
  end

  test do
    assert_match version.to_s, shell_output("#{bin}/hop --version")
  end
end
END
cat >bucket/hop.json <<END
{
    "version": "$version",
    "description": "$about",
    "homepage": "https://github.com/TheAlphaOnes/hop",
    "license": "Apache-2.0",
    "architecture": {
        "64bit": {
            "url": "$from/hop-windows-amd64.exe#/hop.exe",
            "hash": "$win_intel"
        },
        "32bit": {
            "url": "$from/hop-windows-386.exe#/hop.exe",
            "hash": "$win_32"
        },
        "arm64": {
            "url": "$from/hop-windows-arm64.exe#/hop.exe",
            "hash": "$win_arm"
        }
    },
    "bin": "hop.exe"
}
END
