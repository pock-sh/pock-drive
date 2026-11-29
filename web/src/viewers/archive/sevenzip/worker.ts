/// <reference lib="webworker" />
import factory from 'sevenzip-wasm'
import { Regions, runSevenZip, SzError, type Region, type SzFactory, type SzJob } from './core'

// The decoder's worker: one job, then the page terminates it. It loads the
// WebAssembly module from this origin only (never with credentials), then takes
// away the network before the decoder runs: no fetch, XHR, sockets,
// importScripts or storage. It has no DOM. Bytes of the archive come only
// from the page, as messages.

declare const self: DedicatedWorkerGlobalScope

let compiled: Promise<WebAssembly.Module> | null = null
let waiting: ((r: Region[]) => void) | null = null

async function compile(wasmUrl: string): Promise<WebAssembly.Module> {
  const url = new URL(wasmUrl, self.location.href)
  if (url.origin !== self.location.origin) throw new Error('The decoder is only loaded from this site.')
  const res = await fetch(url, { credentials: 'omit' })
  if (!res.ok) throw new Error(`The decoder couldn’t be loaded (${res.status}).`)
  // compileStreaming needs application/wasm; a server that says otherwise still works, a little slower.
  return res.headers.get('content-type')?.startsWith('application/wasm') ? WebAssembly.compileStreaming(res) : WebAssembly.compile(await res.arrayBuffer())
}

function lockDown() {
  for (const k of ['fetch', 'XMLHttpRequest', 'WebSocket', 'WebTransport', 'EventSource', 'importScripts', 'indexedDB', 'caches', 'BroadcastChannel', 'Worker', 'SharedWorker']) {
    try {
      Object.defineProperty(self, k, { value: undefined, configurable: false, writable: false })
    } catch {
      // Already gone in this browser.
    }
  }
}

const post = (m: unknown, transfer: Transferable[] = []) => self.postMessage(m, transfer)

self.onmessage = async (ev: MessageEvent) => {
  const m = ev.data as { type: 'job'; job: SzJob; regions: Region[]; wasmUrl: string } | { type: 'regions'; regions: Region[] }
  if (m.type === 'regions') {
    const w = waiting
    waiting = null
    w?.(m.regions)
    return
  }
  try {
    compiled ??= compile(m.wasmUrl)
    const mod = await compiled
    lockDown()
    const result = await runSevenZip(factory as unknown as SzFactory, async () => mod, m.job, new Regions(m.regions), {
      need: (start, end) => {
        post({ type: 'need', start, end })
        return new Promise((resolve) => (waiting = resolve))
      },
      out: (bytes) => post({ type: 'chunk', bytes }, [bytes.buffer]),
    })
    post({ type: 'done', result })
  } catch (x) {
    post({ type: 'error', code: x instanceof SzError ? x.code : 'crashed', message: (x as Error)?.message ?? String(x) })
  }
}
