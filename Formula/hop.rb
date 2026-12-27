# Written by scripts/packages.sh for each release.
class Hop < Formula
  desc "Machines for coding agents: run commands, jobs and agents on your servers"
  homepage "https://github.com/TheAlphaOnes/hop"
  version "0.5.0"
  license "Apache-2.0"

  on_macos do
    on_arm do
      url "https://github.com/TheAlphaOnes/hop/releases/download/v0.5.0/hop-darwin-arm64"
      sha256 "d27a28dcc580109455d79e1dd1f9021eee1ff2ab7b29a0dfe085cfe3b2cd5465"
    end
    on_intel do
      url "https://github.com/TheAlphaOnes/hop/releases/download/v0.5.0/hop-darwin-amd64"
      sha256 "139d8a6fb19107536fca3e9ae9b45ac875d8cf8b83d4577dd95d5af3631fa15e"
    end
  end

  on_linux do
    on_arm do
      url "https://github.com/TheAlphaOnes/hop/releases/download/v0.5.0/hop-linux-arm64"
      sha256 "5d19187089e8e945b9b81ec5721ebaccaf568a09c6520f997585449976d89903"
    end
    on_intel do
      url "https://github.com/TheAlphaOnes/hop/releases/download/v0.5.0/hop-linux-amd64"
      sha256 "ec9d1530ca2305917f1b14e15759ac5f324ffa2d0a50c37ea942bd3d83bd8056"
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
