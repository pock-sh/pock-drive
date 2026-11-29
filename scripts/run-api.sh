#!/usr/bin/env bash
# Run the Go API on the port gerry granted (first argument).
set -euo pipefail
root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
# shellcheck source=env.sh
source "$root/scripts/env.sh"
export DRIVE_LISTEN="0.0.0.0:${1:?port}"
cd "$root/api"
exec go run ./cmd/drive-api serve
