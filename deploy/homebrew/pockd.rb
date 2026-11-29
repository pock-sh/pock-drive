class Pockd < Formula
  desc "Fast standalone CLI & TUI for Pock Drive with rsync sync, zero-auth X-Wing P2P & Kitty previews"
  homepage "https://drive.pock.sh"
  version "0.4.0"
  license "MIT"

  on_macos do
    on_arm do
      url "https://github.com/pock-sh/pock-drive/releases/download/v#{version}/pockd-darwin-arm64"
    end
    on_intel do
      url "https://github.com/pock-sh/pock-drive/releases/download/v#{version}/pockd-darwin-amd64"
    end
  end

  on_linux do
    on_arm do
      url "https://github.com/pock-sh/pock-drive/releases/download/v#{version}/pockd-linux-arm64"
    end
    on_intel do
      url "https://github.com/pock-sh/pock-drive/releases/download/v#{version}/pockd-linux-amd64"
    end
  end

  def install
    bin.install Dir["pockd-*"].first => "pockd"
  end

  test do
    assert_match "pockd", shell_output("#{bin}/pockd version")
  end
end
