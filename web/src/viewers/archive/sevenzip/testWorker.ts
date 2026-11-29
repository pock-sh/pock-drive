import { readFileSync } from 'node:fs'
import { createRequire } from 'node:module'
import { Regions, runSevenZip, SzError, type Region, type SzFactory, type SzJob } from './core'
import type { WorkerLike } from './host'

// The real decoder (sevenzip-wasm) in tests, without a Worker: the same
// messages worker.ts exchanges, run in this thread. What a real worker adds
// (no network, terminate()) is covered by host.test.ts with a fake.

const require = createRequire(import.meta.url)
export const factory = require('sevenzip-wasm') as SzFactory
let compiled: Promise<WebAssembly.Module> | null = null
export const compiledModule = () => (compiled ??= WebAssembly.compile(readFileSync(require.resolve('sevenzip-wasm/sevenzip-wasm.wasm'))))

export interface InProcess {
  make: () => WorkerLike
  stats: { workers: number; terminated: number; needs: [number, number][] }
}

export function inProcessWorkers(): InProcess {
  const stats: InProcess['stats'] = { workers: 0, terminated: 0, needs: [] }
  const make = (): WorkerLike => {
    stats.workers++
    let waiting: ((r: Region[]) => void) | null = null
    let dead = false
    const w: WorkerLike = {
      onmessage: null,
      onerror: null,
      terminate: () => {
        dead = true
        stats.terminated++
      },
      postMessage(m: unknown) {
        const msg = m as { type: 'job'; job: SzJob; regions: Region[] } | { type: 'regions'; regions: Region[] }
        if (msg.type === 'regions') {
          const f = waiting
          waiting = null
          f?.(msg.regions)
          return
        }
        const post = (data: unknown) => queueMicrotask(() => !dead && w.onmessage?.({ data } as MessageEvent))
        runSevenZip(factory, compiledModule, msg.job, new Regions(msg.regions), {
          need: (start, end) => {
            stats.needs.push([start, end])
            post({ type: 'need', start, end })
            return new Promise((resolve) => (waiting = resolve))
          },
          out: (bytes) => post({ type: 'chunk', bytes }),
        }).then(
          (result) => post({ type: 'done', result }),
          (x: unknown) => post({ type: 'error', code: x instanceof SzError ? x.code : 'crashed', message: (x as Error)?.message ?? String(x) }),
        )
      },
    }
    return w
  }
  return { make, stats }
}
