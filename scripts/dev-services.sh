#!/usr/bin/env bash
# Start (or stop with `down`) the containerised backing services.
set -euo pipefail
cd "$(dirname "${BASH_SOURCE[0]}")/../dev"

export DRIVE_PG_PORT="$(gerry port --owner pock-drive/postgres -q)"
docker network inspect dev-proxy >/dev/null 2>&1 || docker network create dev-proxy >/dev/null

if [ "${1:-up}" = "down" ]; then
  exec docker compose down
fi
docker compose up -d --build --wait postgres rustfs
printf 'Postgres  postgres://drive:drive-local@127.0.0.1:%s/drive\n' "$DRIVE_PG_PORT"
printf 'RustFS    https://drive-s3.pock.test (after `gerry up`)\n'
