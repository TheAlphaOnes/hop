# Written by scripts/packages.sh for each release.
class Hop < Formula
  desc "Machines for coding agents: run commands, jobs and agents on your servers"
  homepage "https://github.com/TheAlphaOnes/hop"
  version "0.7.0"
  license "Apache-2.0"

  on_macos do
    on_arm do
      url "https://github.com/TheAlphaOnes/hop/releases/download/v0.7.0/hop-darwin-arm64"
      sha256 "1d6dd26c2c0030a181de4257b0c716fe1c11237067c1e8efc9a6fe1d81182668"
    end
    on_intel do
      url "https://github.com/TheAlphaOnes/hop/releases/download/v0.7.0/hop-darwin-amd64"
      sha256 "4181e1b32c9f74b79432f3cfa226b2d434a1231ad0b4fa675754a3a7fce11560"
    end
  end

  on_linux do
    on_arm do
      url "https://github.com/TheAlphaOnes/hop/releases/download/v0.7.0/hop-linux-arm64"
      sha256 "0c120ad63a74258218c9a46632d32e7316625f8c2ea422525bca9726c5266c34"
    end
    on_intel do
      url "https://github.com/TheAlphaOnes/hop/releases/download/v0.7.0/hop-linux-amd64"
      sha256 "fa55faf323fb3b99ac2bcaa989b631ed3584509af17f2bc3c88947115aa290bd"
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
