#!/usr/bin/env bash
set -euo pipefail
# Builds and signs the optional macOS Apple File Provider Extension (.appex) for Pock Drive.app.
# Requires Xcode Command Line Tools + an Apple Developer signing identity.
TEAM_ID="${1:-${APPLE_TEAM_ID:-}}"
if [[ -z "$TEAM_ID" ]]; then
  echo "Usage: $0 <APPLE_TEAM_ID>"
  echo "Tip: Without an Apple Developer certificate, Pock Drive automatically uses its built-in NFSv3 + Local SSD Cache engine (zero signing needed!)."
  exit 1
fi
echo "Building Pock Drive FileProviderExtension.appex for Team ID: $TEAM_ID ..."
mkdir -p build/PockFileProvider.appex/Contents/MacOS
swiftc -O -parse-as-library \
  -framework FileProvider -framework Foundation -framework UniformTypeIdentifiers \
  desktop/macos/FileProviderExtension/FileProviderExtension.swift \
  -o build/PockFileProvider.appex/Contents/MacOS/PockFileProvider
codesign --force --sign "Apple Development: ($TEAM_ID)" --timestamp build/PockFileProvider.appex
echo "Built & signed build/PockFileProvider.appex — embed inside Pock Drive.app/Contents/PlugIns/"
