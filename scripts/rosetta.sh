#!/usr/bin/env bash
# Precompile rosetta's WASI component (rosetta_component.wasm, from
# Nano112/olsyn-rosetta) for the local worker: .local/rosetta.cwasm.
#   scripts/rosetta.sh path/to/rosetta_component.wasm
set -euo pipefail
root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
wasm="$(cd "$(dirname "${1:?usage: scripts/rosetta.sh rosetta_component.wasm}")" && pwd)/$(basename "$1")"
mkdir -p "$root/.local"
cd "$root/worker"
uv run python -c 'import sys; from drive_worker.preview.rosetta_host import precompile; precompile(sys.argv[1], sys.argv[2])' \
  "$wasm" "$root/.local/rosetta.cwasm"
# The worker registers the portable component digest, including in cwasm-only dev installs.
shasum -a 256 "$wasm" "$root/.local/rosetta.cwasm" | cut -d" " -f1 > "$root/.local/rosetta.sha256"
echo "wrote .local/rosetta.cwasm ($(shasum -a 256 "$wasm" | cut -c1-12) of $(basename "$wasm"))"
