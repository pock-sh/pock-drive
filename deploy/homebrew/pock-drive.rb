class PockDrive < Formula
  desc "Sovereign self-hosted GPU-accelerated cloud drive with Ed25519 federation & PQ P2P"
  homepage "https://drive.pock.sh"
  version "0.4.0"
  license "MIT"

  on_macos do
    on_arm do
      url "https://github.com/pock-sh/pock-drive/releases/download/v#{version}/pock-drive-darwin-arm64"
    end
    on_intel do
      url "https://github.com/pock-sh/pock-drive/releases/download/v#{version}/pock-drive-darwin-amd64"
    end
  end

  on_linux do
    on_arm do
      url "https://github.com/pock-sh/pock-drive/releases/download/v#{version}/pock-drive-linux-arm64"
    end
    on_intel do
      url "https://github.com/pock-sh/pock-drive/releases/download/v#{version}/pock-drive-linux-amd64"
    end
  end

  def install
    bin.install Dir["pock-drive-*"].first => "pock-drive"
  end

  service do
    run [opt_bin/"pock-drive", "serve"]
    keep_alive true
    working_dir var/"pock-drive"
    log_path var/"log/pock-drive.log"
    error_log_path var/"log/pock-drive.log"
  end

  test do
    assert_match "pock-drive", shell_output("#{bin}/pock-drive --help")
  end
end
