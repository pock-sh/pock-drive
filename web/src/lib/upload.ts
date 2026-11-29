// Upload manager: browser → S3 directly via signed URLs (docs/api.md "Uploads").
//
// 1. init (POST /uploads) with the file's fingerprint. The server resumes an
//    unfinished upload of the same file (after a failure, a retry or a page
//    reload): it says which parts it already holds and signs URLs for the
//    first missing ones.
// 2. PUT the missing parts, ~4 in parallel. More part URLs are fetched in
//    batches as needed, and an expired one (403) is simply re-signed, so an
//    upload can take as long as it needs (a 60 GB survey over hotel wifi).
// 3. complete (POST /uploads/{id}/complete). Storage's part list is the
//    source of truth; if a part is missing the server says so and we go
//    round again.
// 4. cancel → DELETE /uploads/{id}
//
// Offline time doesn't count against retries: the manager waits for the
// network to come back. Framework-agnostic: React subscribes through
// subscribe()/getSnapshot().
import { ApiError } from '../api/client'
import { governedMessage } from './governance'
import type { CompletedPart, ConflictMode, UploadInit, UploadPartUrl } from '../api/types'

/** 'checking': asking the server whether the file is already there. */
export type UploadStatus = 'checking' | 'queued' | 'uploading' | 'completing' | 'done' | 'error' | 'conflict' | 'canceled'

export interface UploadTask {
  readonly id: string
  readonly name: string
  readonly size: number
  readonly mime: string
  readonly parentId: string
  /** Folder name for display ("to Plans"). */
  readonly parentLabel?: string
  /** "Site photos/North/IMG_0042.jpg" for folder uploads. */
  readonly relativePath?: string
  readonly status: UploadStatus
  readonly loaded: number
  readonly error?: string
  readonly conflict?: ConflictMode
  readonly attempts: number
  /** Picked up an earlier unfinished upload instead of starting again. */
  readonly resumed?: boolean
  /** Done without sending anything: this file was already there. */
  readonly already?: boolean
  /** Waiting for the network to come back. */
  readonly offline?: boolean
  /** The last try failed (the server or storage, not the network): waiting to try again. */
  readonly retrying?: boolean
  readonly result?: unknown
}

export interface InitRequest {
  parentId: string
  name: string
  size: number
  mime: string
  conflict?: ConflictMode
  fingerprint: string
}

export interface PutOptions {
  headers?: Record<string, string>
  signal: AbortSignal
  onProgress?: (loaded: number) => void
}

export interface CheckRequest {
  parentId: string
  name: string
  size: number
  fingerprint: string
}

/** 'present': this very file is there already; nothing to send. */
export type CheckState = 'present' | 'different' | 'absent'

/** Files, and distinct destination folders, asked about per check call (the
 *  API's limits: MaxUploadCheck, MaxUploadCheckFolders). */
const CHECK_BATCH = 1000
const CHECK_FOLDERS = 200

/** Splits tasks, in order, into check calls within both limits. */
function checkBatches(tasks: UploadTask[]): UploadTask[][] {
  const out: UploadTask[][] = []
  let cur: UploadTask[] = []
  let folders = new Set<string>()
  for (const t of tasks) {
    if (cur.length >= CHECK_BATCH || (!folders.has(t.parentId) && folders.size >= CHECK_FOLDERS)) {
      out.push(cur)
      cur = []
      folders = new Set()
    }
    cur.push(t)
    folders.add(t.parentId)
  }
  if (cur.length) out.push(cur)
  return out
}

export interface UploadTransport {
  /** Which of these files are already in place (POST /uploads/check), in order. */
  check?(files: CheckRequest[]): Promise<CheckState[]>
  init(req: InitRequest): Promise<UploadInit>
  /** Fresh signed URLs for parts (at most 100 per call). */
  partUrls?(init: UploadInit, numbers: number[]): Promise<UploadPartUrl[]>
  complete(init: UploadInit, parts?: CompletedPart[]): Promise<unknown>
  abort?(init: UploadInit): Promise<void>
  put(url: string, body: Blob, opts: PutOptions): Promise<{ etag: string | null }>
}

export interface UploadManagerOptions {
  fileConcurrency?: number
  partConcurrency?: number
  /** Attempts per part (or request) while online. */
  maxRetries?: number
  retryBaseMs?: number
  retryMaxMs?: number
  sleep?: (ms: number) => Promise<void>
  isOnline?: () => boolean
  /** Resolves when the network is back (or the signal aborts). */
  whenOnline?: (signal: AbortSignal) => Promise<void>
  onComplete?: (task: UploadTask, result: unknown) => void
  /** Throttle for progress-only notifications. */
  progressIntervalMs?: number
  /** Runs fn holding an exclusive lock named key, across tabs (Web Locks),
   *  so two tabs never drive the same pending upload at once. fn learns
   *  whether it had to wait for another holder. When signal aborts during
   *  the wait, the wait ends (rejects) and fn never runs. */
  lock?: UploadLock
}

export type UploadLock = <T>(key: string, fn: (waited: boolean) => Promise<T>, signal?: AbortSignal) => Promise<T>

export interface AddFile {
  file: Blob
  name: string
  parentId: string
  parentLabel?: string
  relativePath?: string
  conflict?: ConflictMode
}

export const MULTIPART_THRESHOLD = 32 * 1024 * 1024
export const DEFAULT_PART_SIZE = 16 * 1024 * 1024
/** Part URLs asked for at once. */
const URL_BATCH = 32
/** Complete → "parts missing" → upload them → complete, at most this often. */
const MAX_ROUNDS = 4

export interface PartLayout {
  partSize: number
  count: number
  /** Byte range [start, end) of part n (1-based). */
  range(n: number): [number, number]
}

/** The server's part size and count for a file. Throws if they can't cover it. */
export function partLayout(init: UploadInit, size: number): PartLayout {
  const partSize = init.part_size && init.part_size > 0 ? init.part_size : DEFAULT_PART_SIZE
  const count = init.part_count && init.part_count > 0 ? init.part_count : Math.max(1, Math.ceil(size / partSize))
  if (count * partSize < size || (count - 1) * partSize >= Math.max(size, 1)) {
    throw new Error(`The server’s upload plan (${count} × ${partSize} bytes) doesn’t fit this file.`)
  }
  return { partSize, count, range: (n) => [(n - 1) * partSize, Math.min(size, n * partSize)] }
}

/** Identity of a local file, so choosing it again resumes its upload. */
export function fingerprint(file: Blob, name: string, fallback: string): string {
  const mod = (file as Partial<File>).lastModified
  return typeof mod === 'number' && mod > 0 ? `v1|${name}|${file.size}|${mod}` : `v1|${name}|${file.size}|task:${fallback}`
}

/** Exponential backoff with full jitter: base·2^attempt, capped. */
export function retryDelay(attempt: number, base = 1000, max = 30_000, random: () => number = Math.random) {
  const ceiling = Math.min(max, base * 2 ** attempt)
  return Math.round(ceiling / 2 + (random() * ceiling) / 2)
}

function isRetryable(e: unknown): boolean {
  if (e instanceof PutError) return e.status === 0 || e.status >= 500 || e.status === 429 || e.status === 408
  return !(e instanceof ApiError) || e.status === 0 || e.status >= 500 || e.status === 429
}

/** During parts/complete: the server let the upload go (expired, reaped,
 *  storage lost it). Init again starts afresh. */
const isGone = (e: unknown) => e instanceof ApiError && (e.code === 'upload_expired' || e.status === 404 || e.status === 410)
const isIncomplete = (e: unknown) => e instanceof ApiError && e.code === 'upload_incomplete'
/** A signed URL that expired or was refused: sign it again. */
const isExpiredUrl = (e: unknown) => e instanceof PutError && (e.status === 403 || e.status === 400)

export class PutError extends Error {
  readonly status: number
  constructor(status: number, message: string) {
    super(message)
    this.status = status
  }
}

class Canceled extends Error {
  constructor() {
    super('canceled')
  }
}

/** Go round again (init re-signs a refused URL); `reason` is what to show
 *  if it keeps happening. */
class Restart extends Error {
  readonly reason: unknown
  constructor(reason: unknown) {
    super('restart')
    this.reason = reason
  }
}

interface Internal {
  file: Blob
  fingerprint: string
  init?: UploadInit
  controller?: AbortController
}

let seq = 0
const newId = () => (typeof crypto !== 'undefined' && 'randomUUID' in crypto ? crypto.randomUUID() : `u${Date.now()}-${++seq}`)

/** Web Locks where the browser has them (every current one); else no lock.
 *  Takes the lock at once when it is free, else waits (abortably). */
const browserLock: UploadLock = async <T,>(key: string, fn: (waited: boolean) => Promise<T>, signal?: AbortSignal): Promise<T> => {
  const locks = typeof navigator !== 'undefined' ? (navigator as Navigator & { locks?: LockManager }).locks : undefined
  if (!locks) return fn(false)
  const busy = Symbol('busy')
  const now = await locks.request(key, { ifAvailable: true }, (l) => (l ? fn(false) : busy))
  if (now !== busy) return now as T
  return locks.request(key, signal ? { signal } : {}, () => fn(true)) as Promise<T>
}

/** The lock a task holds while it sends bytes: one per destination folder and
 *  local file, the same key the server resumes by. */
export const uploadLockKey = (parentId: string, fp: string) => `drive-upload:${parentId}|${fp}`

const browserOnline = () => typeof navigator === 'undefined' || navigator.onLine !== false
const browserWhenOnline = (signal: AbortSignal) =>
  new Promise<void>((resolve) => {
    if (typeof window === 'undefined' || browserOnline()) return resolve()
    const done = () => {
      window.removeEventListener('online', done)
      signal.removeEventListener('abort', done)
      resolve()
    }
    window.addEventListener('online', done)
    signal.addEventListener('abort', done)
  })

export class UploadManager {
  private tasks: UploadTask[] = []
  private internal = new Map<string, Internal>()
  private listeners = new Set<() => void>()
  private active = 0
  private progressTimer: ReturnType<typeof setTimeout> | null = null
  private readonly opts: Required<Omit<UploadManagerOptions, 'onComplete' | 'lock'>> & Pick<UploadManagerOptions, 'onComplete'> & { lock: UploadLock }

  constructor(
    private readonly transport: UploadTransport,
    options: UploadManagerOptions = {},
  ) {
    this.opts = {
      fileConcurrency: options.fileConcurrency ?? 3,
      partConcurrency: options.partConcurrency ?? 4,
      maxRetries: options.maxRetries ?? 8,
      retryBaseMs: options.retryBaseMs ?? 1000,
      retryMaxMs: options.retryMaxMs ?? 30_000,
      sleep: options.sleep ?? ((ms) => new Promise((r) => setTimeout(r, ms))),
      isOnline: options.isOnline ?? browserOnline,
      whenOnline: options.whenOnline ?? browserWhenOnline,
      progressIntervalMs: options.progressIntervalMs ?? 100,
      onComplete: options.onComplete,
      lock: options.lock ?? browserLock,
    }
  }

  // --- store interface ---------------------------------------------------

  subscribe = (fn: () => void) => {
    this.listeners.add(fn)
    return () => this.listeners.delete(fn)
  }

  getSnapshot = (): readonly UploadTask[] => this.tasks

  get(id: string) {
    return this.tasks.find((t) => t.id === id)
  }

  /** True while anything is queued or moving (warn before leaving the page). */
  busy() {
    return this.tasks.some((t) => t.status === 'checking' || t.status === 'queued' || t.status === 'uploading' || t.status === 'completing')
  }

  private emit() {
    if (this.progressTimer) {
      clearTimeout(this.progressTimer)
      this.progressTimer = null
    }
    for (const l of this.listeners) l()
  }

  private emitProgress() {
    if (this.progressTimer) return
    this.progressTimer = setTimeout(() => {
      this.progressTimer = null
      for (const l of this.listeners) l()
    }, this.opts.progressIntervalMs)
  }

  private patch(id: string, p: Partial<UploadTask>, progressOnly = false) {
    let found = false
    this.tasks = this.tasks.map((t) => {
      if (t.id !== id) return t
      found = true
      return { ...t, ...p }
    })
    if (!found) return
    if (progressOnly) this.emitProgress()
    else this.emit()
  }

  // --- commands ----------------------------------------------------------

  add(files: AddFile[]): string[] {
    const ids: string[] = []
    const fresh: UploadTask[] = []
    for (const f of files) {
      // The same local file into the same folder is one task: a second one
      // would resume, and so share, the first one's upload (dropped twice).
      // A failed one is retried instead of being added again.
      const fp = fingerprint(f.file, f.name, '')
      const same = [...this.tasks, ...fresh].find(
        (t) => t.parentId === f.parentId && t.status !== 'done' && t.status !== 'canceled' && this.internal.get(t.id)?.fingerprint === fp && !fp.endsWith('|task:'),
      )
      if (same) {
        ids.push(same.id)
        if (same.status === 'error') this.retry(same.id)
        continue
      }
      const id = newId()
      ids.push(id)
      this.internal.set(id, { file: f.file, fingerprint: fingerprint(f.file, f.name, id) })
      fresh.push({
        id,
        name: f.name,
        size: f.file.size,
        mime: f.file.type || 'application/octet-stream',
        parentId: f.parentId,
        parentLabel: f.parentLabel,
        relativePath: f.relativePath,
        // A file whose identity is known may be there already (the same
        // folder dropped again after a failure): ask before sending.
        status: this.transport.check && !fp.endsWith('|task:') ? 'checking' : 'queued',
        loaded: 0,
        conflict: f.conflict,
        attempts: 0,
      })
    }
    this.tasks = [...this.tasks, ...fresh]
    this.emit()
    const checking = fresh.filter((t) => t.status === 'checking')
    for (const batch of checkBatches(checking)) void this.check(batch)
    this.pump()
    return ids
  }

  /** Marks the tasks already in place as done (nothing sent) and queues the
   *  rest. When the check fails they are all simply uploaded, as before. */
  private async check(batch: UploadTask[]) {
    let states: CheckState[] = []
    try {
      states = await this.transport.check!(
        batch.map((t) => ({ parentId: t.parentId, name: t.name, size: t.size, fingerprint: this.internal.get(t.id)!.fingerprint })),
      )
    } catch {
      states = []
    }
    batch.forEach((t, i) => {
      if (this.get(t.id)?.status !== 'checking') return // canceled meanwhile
      // Already there: done, and nothing changed (no onComplete).
      this.patch(t.id, states[i] === 'present' ? { status: 'done', already: true, loaded: t.size } : { status: 'queued' })
    })
    this.pump()
  }

  cancel(id: string) {
    const t = this.get(id)
    const st = this.internal.get(id)
    if (!t || !st) return
    if (t.status === 'done' || t.status === 'canceled') return
    st.controller?.abort()
    if (st.init && this.transport.abort) {
      const init = st.init
      this.transport.abort(init).catch(() => {})
    }
    st.init = undefined
    this.patch(id, { status: 'canceled', loaded: 0, error: undefined, offline: false, retrying: false })
  }

  cancelAll() {
    for (const t of this.tasks) if (t.status !== 'done' && t.status !== 'canceled') this.cancel(t.id)
  }

  retry(id: string) {
    const t = this.get(id)
    if (!t || (t.status !== 'error' && t.status !== 'canceled')) return
    this.patch(id, { status: 'queued', error: undefined })
    this.pump()
  }

  retryFailed() {
    for (const t of this.tasks) if (t.status === 'error') this.patch(t.id, { status: 'queued', error: undefined })
    this.pump()
  }

  /** Answer a 409 name_conflict: keep both (rename), add as a new version, or skip. */
  resolveConflict(id: string, choice: 'rename' | 'new_version' | 'skip') {
    const t = this.get(id)
    if (!t || t.status !== 'conflict') return
    if (choice === 'skip') {
      this.patch(id, { status: 'canceled', error: 'Skipped' })
      return
    }
    this.patch(id, { status: 'queued', conflict: choice, error: undefined })
    this.pump()
  }

  resolveAllConflicts(choice: 'rename' | 'new_version' | 'skip') {
    for (const t of this.tasks) if (t.status === 'conflict') this.resolveConflict(t.id, choice)
  }

  /** Remove finished/canceled tasks from the tray. */
  clearFinished() {
    const keep = this.tasks.filter((t) => t.status !== 'done' && t.status !== 'canceled')
    for (const t of this.tasks) if (!keep.includes(t)) this.internal.delete(t.id)
    this.tasks = keep
    this.emit()
  }

  // --- engine ------------------------------------------------------------

  private pump() {
    while (this.active < this.opts.fileConcurrency) {
      const next = this.tasks.find((t) => t.status === 'queued')
      if (!next) return
      this.active++
      // Mark synchronously so the loop doesn't pick it again.
      this.patch(next.id, { status: 'uploading', attempts: next.attempts + 1 })
      void this.run(next.id).finally(() => {
        this.active--
        this.pump()
      })
    }
  }

  private async run(id: string): Promise<void> {
    const st = this.internal.get(id)
    const task0 = this.get(id)
    if (!st || !task0) return
    // The controller covers the wait too: cancel() during it ends the wait,
    // so the task frees its place at once and never sends.
    const controller = new AbortController()
    st.controller = controller
    const moved = () => controller.signal.aborted || this.get(id)?.status !== 'uploading'
    try {
      // Another tab sending the same file to the same folder would resume,
      // and so share, the same pending upload: wait for it instead.
      await this.opts.lock(
        uploadLockKey(task0.parentId, st.fingerprint),
        async (waited) => {
          if (moved()) return // canceled (or otherwise moved on) while waiting
          // The other tab may have just finished this very file: then it is
          // already here, not a name conflict (nor a "keep both" copy).
          if (waited && (await this.alreadyHere(id, st))) return
          if (moved()) return
          await this.send(id, st, task0, controller)
        },
        controller.signal,
      )
    } catch (e) {
      if (controller.signal.aborted) return // the wait was given up: cancel() set the state
      this.patch(id, { status: 'error', error: (e instanceof Error && e.message) || 'Couldn’t upload it. Try again.', offline: false, retrying: false })
    } finally {
      if (st.controller === controller) st.controller = undefined
    }
  }

  /** Asks the server again whether this file is in place (after waiting for
   *  another tab); marks the task done, nothing sent, when it is. */
  private async alreadyHere(id: string, st: Internal): Promise<boolean> {
    const t = this.get(id)
    if (!this.transport.check || !t || st.fingerprint.includes('|task:')) return false
    let state: CheckState | undefined
    try {
      ;[state] = await this.transport.check([{ parentId: t.parentId, name: t.name, size: t.size, fingerprint: st.fingerprint }])
    } catch {
      return false // send as usual
    }
    if (state !== 'present' || this.get(id)?.status !== 'uploading') return false
    this.patch(id, { status: 'done', already: true, loaded: t.size, error: undefined, offline: false, retrying: false })
    return true
  }

  private async send(id: string, st: Internal, task0: UploadTask, controller: AbortController): Promise<void> {
    const signal = controller.signal
    const size = task0.size

    try {
      for (let round = 0; ; round++) {
        if (signal.aborted) throw new Canceled()
        // 1. init: a new upload, or the server's record of this file's
        //    unfinished one.
        const t = this.get(id)!
        let init: UploadInit
        try {
          init = await this.withRetry(id, signal, () =>
            this.transport.init({ parentId: t.parentId, name: t.name, size, mime: t.mime, conflict: t.conflict, fingerprint: st.fingerprint }),
          )
        } catch (e) {
          if (e instanceof ApiError && e.isConflict) {
            this.patch(id, { status: 'conflict', error: e.message || 'A file with this name already exists.' })
            return
          }
          throw e
        }
        st.init = init
        if (init.resumed) this.patch(id, { resumed: true })
        if (signal.aborted) throw new Canceled()

        // 2. bytes, then 3. complete.
        try {
          const parts = init.method === 'single' ? await this.putSingle(id, st, init, signal) : await this.putParts(id, st, init, signal)
          this.patch(id, { status: 'completing', loaded: size })
          const result = await this.withRetry(id, signal, () => this.transport.complete(init, parts))
          st.init = undefined
          this.patch(id, { status: 'done', loaded: size, result, error: undefined, offline: false, retrying: false })
          this.opts.onComplete?.(this.get(id)!, result)
          return
        } catch (e) {
          if (signal.aborted || e instanceof Canceled) throw e
          let err = e
          if (init.method === 'multipart' && e instanceof PutError && e.status === 404) {
            // Storage no longer has this multipart upload (NoSuchUpload): it
            // was completed (by another tab or an earlier drop of the same
            // file) or aborted. Ask the server which: complete answers with
            // the file when it's already there, else says it's gone.
            try {
              const result = await this.withRetry(id, signal, () => this.transport.complete(init, []))
              st.init = undefined
              this.patch(id, { status: 'done', loaded: size, result, error: undefined, offline: false })
              this.opts.onComplete?.(this.get(id)!, result)
              return
            } catch (e2) {
              err = e2
            }
          }
          // Go round again: init resumes (missing parts, fresh single URL) or
          // starts afresh when the server let the upload go.
          const again = err instanceof Restart || isIncomplete(err) || isGone(err)
          if (!again || round + 1 >= MAX_ROUNDS) throw err instanceof Restart ? err.reason : err
          this.patch(id, { status: 'uploading' })
        }
      }
    } catch (e) {
      if (e instanceof Canceled || signal.aborted) return // cancel() already set the state
      if (e instanceof ApiError && e.isConflict && !isIncomplete(e)) {
        this.patch(id, { status: 'conflict', error: e.message, offline: false, retrying: false })
        return
      }
      // Quotas, holds and paused writes come back in plain words.
      const governed = e instanceof ApiError ? governedMessage(e.code, e.message) : null
      this.patch(id, { status: 'error', error: governed ?? ((e instanceof Error && e.message) || 'Couldn’t upload it. Try again.'), offline: false, retrying: false })
    }
  }

  private async putSingle(id: string, st: Internal, init: UploadInit, signal: AbortSignal): Promise<undefined> {
    if (!init.url) throw new Error('Upload init is missing the upload URL.')
    const url = init.url
    try {
      await this.withRetry(id, signal, () =>
        this.transport.put(url, st.file, { headers: init.headers ?? {}, signal, onProgress: (loaded) => this.patch(id, { loaded }, true) }),
      )
    } catch (e) {
      // A retry after storage accepted a single PUT can go straight to
      // completion. The API still verifies the object and its length.
      if (e instanceof PutError && e.status === 412 && init.headers?.['If-None-Match'] === '*') return
      if (isExpiredUrl(e)) throw new Restart(e) // init again signs a fresh URL
      throw e
    }
    return undefined
  }

  private async putParts(id: string, st: Internal, init: UploadInit, signal: AbortSignal): Promise<CompletedPart[]> {
    const size = st.file.size
    const layout = partLayout(init, size)
    const etags = new Map<number, string>() // parts storage holds ('' = ETag not known)
    for (const p of init.uploaded ?? []) etags.set(p.number, p.etag ?? '')
    const urls = new Map<number, string>()
    for (const p of init.parts ?? []) urls.set(p.number, p.url)
    const missing: number[] = []
    for (let n = 1; n <= layout.count; n++) if (!etags.has(n)) missing.push(n)
    const partLoaded = new Map<number, number>()
    const len = (n: number) => {
      const [a, b] = layout.range(n)
      return b - a
    }
    const report = () => {
      let loaded = 0
      for (const n of etags.keys()) loaded += len(n)
      for (const v of partLoaded.values()) loaded += v
      this.patch(id, { loaded: Math.min(loaded, size) }, true)
    }
    report()

    // Part URLs are signed in batches, just ahead of need.
    let fetching: Promise<void> | null = null
    let cursor = 0
    const urlFor = async (n: number): Promise<string> => {
      for (let tries = 0; !urls.has(n); tries++) {
        if (fetching) {
          await fetching
          continue
        }
        if (tries > 2) throw new Error(`The server didn’t sign a URL for part ${n}.`)
        if (!this.transport.partUrls) throw new Error(`No upload URL for part ${n}.`)
        const want = [n, ...missing.slice(cursor).filter((m) => m !== n && !urls.has(m) && !etags.has(m))].slice(0, URL_BATCH)
        const partUrls = this.transport.partUrls.bind(this.transport)
        fetching = this.withRetry(id, signal, () => partUrls(init, want))
          .then((ps) => {
            for (const p of ps) urls.set(p.number, p.url)
          })
          .finally(() => {
            fetching = null
          })
        await fetching
      }
      return urls.get(n)!
    }

    let failed = false
    const worker = async () => {
      while (cursor < missing.length && !failed) {
        if (signal.aborted) throw new Canceled()
        const n = missing[cursor++]!
        const [a, b] = layout.range(n)
        try {
          const res = await this.withRetry(
            id,
            signal,
            async () => {
              partLoaded.set(n, 0)
              return this.transport.put(await urlFor(n), st.file.slice(a, b), {
                signal,
                onProgress: (loaded) => {
                  partLoaded.set(n, loaded)
                  report()
                },
              })
            },
            () => urls.delete(n), // expired URL: the next attempt signs a fresh one
          )
          etags.set(n, res.etag ?? '')
        } catch (e) {
          failed = true
          throw e
        } finally {
          partLoaded.delete(n)
          report()
        }
      }
    }
    const workers = Math.min(this.opts.partConcurrency, missing.length)
    await Promise.all(Array.from({ length: workers }, worker))
    // ETags we know are cross-checked by the server; storage's list decides.
    return [...etags.entries()]
      .filter(([, etag]) => etag !== '')
      .sort((a, b) => a[0] - b[0])
      .map(([number, etag]) => ({ number, etag }))
  }

  /** Run fn with backoff. Offline time is waited out without using up
   *  attempts; an expired signed URL is re-signed (onExpired) at once. */
  private async withRetry<T>(id: string, signal: AbortSignal, fn: () => Promise<T>, onExpired?: () => void): Promise<T> {
    for (let attempt = 0; ; ) {
      try {
        const r = await fn()
        const t = this.get(id)
        if (t?.offline || t?.retrying) this.patch(id, { offline: false, retrying: false })
        return r
      } catch (e) {
        if (signal.aborted || e instanceof Canceled) throw new Canceled()
        if (!this.opts.isOnline() && (e instanceof PutError ? e.status === 0 : isRetryable(e))) {
          this.patch(id, { offline: true })
          await this.opts.whenOnline(signal)
          this.patch(id, { offline: false })
          continue
        }
        attempt++
        if (onExpired && isExpiredUrl(e) && attempt <= this.opts.maxRetries) {
          onExpired()
          continue
        }
        if (attempt > this.opts.maxRetries || !isRetryable(e)) throw e
        // Said on the row, so a file that keeps failing isn't a bar that never moves.
        this.patch(id, { retrying: true })
        await this.opts.sleep(retryDelay(attempt - 1, this.opts.retryBaseMs, this.opts.retryMaxMs))
        if (signal.aborted) throw new Canceled()
      }
    }
  }
}

/** PUT with upload progress (fetch can't report upload progress). Reads the ETag header. */
export function xhrPut(url: string, body: Blob, opts: PutOptions): Promise<{ etag: string | null }> {
  return new Promise((resolve, reject) => {
    const xhr = new XMLHttpRequest()
    xhr.open('PUT', url)
    for (const [k, v] of Object.entries(opts.headers ?? {})) {
      // The browser sets Content-Length/Host itself.
      if (/^(host|content-length)$/i.test(k)) continue
      xhr.setRequestHeader(k, v)
    }
    xhr.upload.onprogress = (ev) => opts.onProgress?.(ev.loaded)
    xhr.onload = () => {
      if (xhr.status >= 200 && xhr.status < 300) resolve({ etag: xhr.getResponseHeader('ETag') })
      else reject(new PutError(xhr.status, `Storage rejected the upload (${xhr.status}).`))
    }
    xhr.onerror = () => reject(new PutError(0, 'Network error while uploading.'))
    xhr.ontimeout = () => reject(new PutError(0, 'Upload timed out.'))
    const onAbort = () => xhr.abort()
    opts.signal.addEventListener('abort', onAbort, { once: true })
    xhr.onabort = () => reject(new Canceled())
    xhr.onloadend = () => opts.signal.removeEventListener('abort', onAbort)
    xhr.send(body)
  })
}

export function summarize(tasks: readonly UploadTask[]) {
  let total = 0
  let loaded = 0
  let active = 0
  let done = 0
  let already = 0
  let failed = 0
  let conflicts = 0
  for (const t of tasks) {
    if (t.status === 'canceled') continue
    if (t.already) {
      // Nothing was sent: not part of the bytes to upload.
      already++
      continue
    }
    total += t.size
    loaded += t.status === 'done' ? t.size : t.loaded
    if (t.status === 'checking' || t.status === 'queued' || t.status === 'uploading' || t.status === 'completing') active++
    else if (t.status === 'done') done++
    else if (t.status === 'error') failed++
    else if (t.status === 'conflict') conflicts++
  }
  return { total, loaded, active, done, already, failed, conflicts, fraction: total > 0 ? loaded / total : active > 0 ? 0 : 1 }
}
