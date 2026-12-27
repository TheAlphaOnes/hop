# Written by scripts/packages.sh for each release.
class Hop < Formula
  desc "Machines for coding agents: run commands, jobs and agents on your servers"
  homepage "https://github.com/TheAlphaOnes/hop"
  version "0.6.0"
  license "Apache-2.0"

  on_macos do
    on_arm do
      url "https://github.com/TheAlphaOnes/hop/releases/download/v0.6.0/hop-darwin-arm64"
      sha256 "bfe8bd43ed8ccfb494e57a28beb7a2e4de5bab710303358fd82623c46e61fe30"
    end
    on_intel do
      url "https://github.com/TheAlphaOnes/hop/releases/download/v0.6.0/hop-darwin-amd64"
      sha256 "c44d64a3b74b1efd927f8626571c538f35d100013955da59eaf8e7ede087d4e4"
    end
  end

  on_linux do
    on_arm do
      url "https://github.com/TheAlphaOnes/hop/releases/download/v0.6.0/hop-linux-arm64"
      sha256 "16f8518535107d89fb2ee8fb5a176b21cb1c19d3187c9afe4baf667239c5f1db"
    end
    on_intel do
      url "https://github.com/TheAlphaOnes/hop/releases/download/v0.6.0/hop-linux-amd64"
      sha256 "661c3fa6a0a1cc74c6cf8b3cfebe95d14add68893032fcb29bd95eda71aec69e"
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
