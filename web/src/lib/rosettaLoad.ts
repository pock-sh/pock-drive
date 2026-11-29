// Loads rosetta's JS host from where vite.config.ts serves it (never bundled:
// it finds its wasm and its Web Worker next to itself). Browser only; the
// first call fetches ~0.1 MB of JS, then openScene's worker fetches the wasm
// (3.6 MB as brotli). Cached for the page's life.

import type * as Host from '../../vendor/rosetta/js/src/index.js'
import type * as WorkerClient from '../../vendor/rosetta/js/src/worker-client.js'
import { ROSETTA_BASE } from './rosettaHost'

let host: Promise<typeof Host> | null = null

export function loadRosettaHost(): Promise<typeof Host> {
  host ??= (import(/* @vite-ignore */ `${ROSETTA_BASE}src/index.js`) as Promise<typeof Host>).catch((e) => {
    host = null
    throw e
  })
  return host
}

let workerClient: Promise<typeof WorkerClient> | null = null

/** rosetta's worker client (derive in a Web Worker): for what the scene stream doesn't read yet. */
export function loadRosettaWorkerClient(): Promise<typeof WorkerClient> {
  workerClient ??= (import(/* @vite-ignore */ `${ROSETTA_BASE}src/worker-client.js`) as Promise<typeof WorkerClient>).catch((e) => {
    workerClient = null
    throw e
  })
  return workerClient
}
