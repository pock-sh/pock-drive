import wasmUrl from 'sevenzip-wasm/sevenzip-wasm.wasm?url'
import type { Region, SzErrorCode, SzJob, SzResult } from './core'

// The page's side of a decoder job: start a worker, answer its requests for
// archive bytes, pass its output on in order, and stop it — when the job is
// done, when the person cancels, or when it runs past its time budget (a
// watchdog: a decoder stuck in a loop is terminated, not waited for).

export interface WorkerLike {
  postMessage(message: unknown, transfer?: Transferable[]): void
  onmessage: ((ev: MessageEvent) => void) | null
  onerror: ((ev: Event) => void) | null
  terminate(): void
}

export type MakeWorker = () => WorkerLike

/**
 * The decoder worker. Its WebAssembly module is a separate, unmodified build
 * asset (with .br and .gz copies, vite.config.ts), named to the worker by URL.
 */
export const decoderWorker: MakeWorker = () => new Worker(new URL('./worker.ts', import.meta.url), { type: 'module', name: 'archive-decoder' }) as unknown as WorkerLike

export class JobError extends Error {
  constructor(
    readonly code: SzErrorCode | 'timeout' | 'failed',
    message: string,
  ) {
    super(message)
    this.name = 'JobError'
  }
}

export interface RunOptions {
  regions: Region[]
  /** Fetch bytes the decoder asked for (the caller decides how much around them). */
  fetch: (start: number, end: number) => Promise<Region>
  onChunk?: (bytes: Uint8Array) => void | Promise<void>
  budgetMs: number
  signal?: AbortSignal
}

export function runJob(make: MakeWorker, job: SzJob, opts: RunOptions): Promise<SzResult> {
  return new Promise<SzResult>((resolve, reject) => {
    if (opts.signal?.aborted) return reject(new DOMException('Aborted', 'AbortError'))
    const w = make()
    let settled = false
    // Output in order, even when the sink is slow (a file being written).
    let chain: Promise<void> = Promise.resolve()
    const finish = (fn: () => void) => {
      if (settled) return
      settled = true
      clearTimeout(timer)
      opts.signal?.removeEventListener('abort', onAbort)
      w.terminate()
      fn()
    }
    const fail = (e: unknown) => finish(() => reject(e))
    const onAbort = () => fail(opts.signal?.reason instanceof Error ? opts.signal.reason : new DOMException('Aborted', 'AbortError'))
    const timer = setTimeout(() => fail(new JobError('timeout', `Unpacking took longer than ${Math.round(opts.budgetMs / 1000)} seconds and was stopped.`)), opts.budgetMs)
    opts.signal?.addEventListener('abort', onAbort)
    w.onerror = () => fail(new JobError('failed', 'The decoder stopped unexpectedly.'))
    w.onmessage = (ev: MessageEvent) => {
      const m = ev.data as { type: 'need'; start: number; end: number } | { type: 'chunk'; bytes: Uint8Array } | { type: 'done'; result: SzResult } | { type: 'error'; code: SzErrorCode; message: string }
      if (settled) return
      if (m.type === 'need') {
        opts.fetch(m.start, m.end).then(
          (r) => !settled && w.postMessage({ type: 'regions', regions: [r] }, [r.bytes.buffer]),
          fail,
        )
      } else if (m.type === 'chunk') {
        chain = chain.then(() => opts.onChunk?.(m.bytes))
        chain.catch(fail)
      } else if (m.type === 'done') {
        chain.then(() => finish(() => resolve(m.result)), fail)
      } else {
        fail(new JobError(m.code, m.message))
      }
    }
    w.postMessage({ type: 'job', job, wasmUrl, regions: opts.regions.map((r) => ({ start: r.start, bytes: r.bytes.slice() })) })
  })
}
