#!/usr/bin/env bash
# One command for local dev: backing services, the worker, and `gerry dev` for the API + SPA.
set -euo pipefail
root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$root"
./scripts/dev-services.sh
trap 'trap - EXIT INT TERM; kill 0 2>/dev/null' EXIT INT TERM
./scripts/run-worker.sh 2>&1 | sed -u 's/^/[worker] /' &
gerry dev
