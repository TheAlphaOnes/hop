# Written by scripts/packages.sh for each release.
class Hop < Formula
  desc "Machines for coding agents: run commands, jobs and agents on your servers"
  homepage "https://github.com/TheAlphaOnes/hop"
  version "0.6.1"
  license "Apache-2.0"

  on_macos do
    on_arm do
      url "https://github.com/TheAlphaOnes/hop/releases/download/v0.6.1/hop-darwin-arm64"
      sha256 "d93077f47d8eedd88f76a8adf6bfa50ac5b7c2f1c986d79c622ad0dc8b6d0ae2"
    end
    on_intel do
      url "https://github.com/TheAlphaOnes/hop/releases/download/v0.6.1/hop-darwin-amd64"
      sha256 "9ecc9ceed78a39a8c45fdbc9385ae1f37ede0e5f419fefb33d5e8c4810d282be"
    end
  end

  on_linux do
    on_arm do
      url "https://github.com/TheAlphaOnes/hop/releases/download/v0.6.1/hop-linux-arm64"
      sha256 "2d38741502a56179adcff4c2e25d5c81b4691b8a6fd5ac09820e30b430e7e442"
    end
    on_intel do
      url "https://github.com/TheAlphaOnes/hop/releases/download/v0.6.1/hop-linux-amd64"
      sha256 "87b32795cc3683382000771276237ad064e424c890dbcb8e7eadfa529308474a"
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
