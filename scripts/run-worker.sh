#!/usr/bin/env bash
# Run the Python content worker against the local stack.
set -euo pipefail
root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
# shellcheck source=env.sh
source "$root/scripts/env.sh"
export DRIVE_WORKER_METRICS_PORT="$(gerry port --owner pock-drive/worker-metrics -q)"
cd "$root/worker"
exec uv run drive-worker
