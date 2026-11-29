cask "pock-drive" do
  version "0.4.0"
  sha256 :no_check

  url "https://github.com/pock-sh/pock-drive/releases/download/v#{version}/pock-desktop-darwin-arm64.tar.gz"
  name "Pock Drive"
  desc "Native macOS Metal desktop client for Pock Drive with Touch ID, GLSL shaders, Cinema Player & local disk mounts"
  homepage "https://drive.pock.sh"

  app "Pock Drive.app"

  zap trash: [
    "~/.config/pock-drive",
    "~/Library/Preferences/sh.pock.drive.desktop.plist",
  ]
end
