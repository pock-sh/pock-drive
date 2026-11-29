# Shared local-dev environment for the API, worker and tests. Source it.
_drive_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"

export DRIVE_ENV=local
export DRIVE_BRAND_NAME="${DRIVE_BRAND_NAME:-Pock Drive}"
export DRIVE_PUBLIC_URL="${DRIVE_PUBLIC_URL:-https://drive.pock.test}"
export DRIVE_STORAGE="${DRIVE_STORAGE:-disk}"
export DRIVE_DATA_DIR="${DRIVE_DATA_DIR:-$_drive_root/.local/data}"
export DRIVE_DB="${DRIVE_DB:-sqlite}"
export DRIVE_DATABASE_URL="${DRIVE_DATABASE_URL:-file:$_drive_root/.local/pock-drive.db}"

# Optional Rosetta precompiled WASI component for Revit/USD/glTF previews.
if [ -f "$_drive_root/.local/rosetta.cwasm" ]; then
  export DRIVE_WORKER_ROSETTA_WASM="$_drive_root/.local/rosetta.cwasm"
fi
export DRIVE_WORKER_INLINE_CONCURRENCY=2 DRIVE_WORKER_TRANSFORM_CONCURRENCY=2

export DRIVE_AUTH_MODE="${DRIVE_AUTH_MODE:-local}"
export DRIVE_ARCHIVE="${DRIVE_ARCHIVE:-emulated}"
export DRIVE_ARCHIVE_EMULATED_RESTORE_SECONDS=30
export DRIVE_ACCESS_FIXTURE="$_drive_root/dev/access-fixture.json"
if [ ! -f "$_drive_root/.local/secret" ]; then
  mkdir -p "$_drive_root/.local" && (umask 077; openssl rand -hex 32 > "$_drive_root/.local/secret")
fi
DRIVE_SECRET="$(cat "$_drive_root/.local/secret")"
export DRIVE_SECRET
if [ -s "$_drive_root/.local/dbip-city-lite.mmdb" ]; then
  export DRIVE_GEOIP_DB="$_drive_root/.local/dbip-city-lite.mmdb"
fi

unset _drive_root
export DRIVE_WORKER_MAGICK_EXTRA_POLICY="${DRIVE_WORKER_MAGICK_EXTRA_POLICY:-allow}"
