// Live updates over Server-Sent Events (GET /api/v1/stream, event names
// `change` and `transform.run`).
//
// EventSource retries on its own, but gives up for good on HTTP errors and
// gives no control over the delay. We manage the connection ourselves:
// on error, close and reconnect with exponential backoff + jitter, reset
// after a healthy open, and tell the caller when we came back so it can
// refetch whatever changed while we were away.
import type { ChangeEvent, TransformRunEvent } from '../api/types'

export interface BackoffOptions {
  baseMs?: number
  maxMs?: number
  random?: () => number
}

/** attempt 0 → ~base, doubling, capped at max; jitter keeps 50–100% of the step. */
export function backoffDelay(attempt: number, { baseMs = 1000, maxMs = 30_000, random = Math.random }: BackoffOptions = {}) {
  const step = Math.min(maxMs, baseMs * 2 ** Math.max(0, attempt))
  return Math.round(step * (0.5 + random() * 0.5))
}

export type StreamState = 'connecting' | 'open' | 'reconnecting' | 'closed'

export interface EventSourceLike {
  onopen: ((ev: Event) => void) | null
  onerror: ((ev: Event) => void) | null
  addEventListener(type: string, listener: (ev: MessageEvent) => void): void
  close(): void
}

export interface StreamOptions {
  url: string
  onChange: (e: ChangeEvent) => void
  /** A generated file's run or step changed (state and progress, patched in place). */
  onTransform?: (e: TransformRunEvent) => void
  /** The person's notifications changed (`event: notification`): refetch the bell. */
  onNotification?: () => void
  /** Called after a reconnect (not the first open): refetch everything visible. */
  onReconnect?: () => void
  onState?: (s: StreamState) => void
  createSource?: (url: string) => EventSourceLike
  backoff?: BackoffOptions
  setTimer?: (fn: () => void, ms: number) => unknown
  clearTimer?: (t: unknown) => void
}

export interface StreamHandle {
  close(): void
  readonly state: StreamState
  readonly attempt: number
}

export function connectStream(opts: StreamOptions): StreamHandle {
  const create = opts.createSource ?? ((url: string) => new EventSource(url, { withCredentials: true }) as unknown as EventSourceLike)
  const setTimer = opts.setTimer ?? ((fn, ms) => setTimeout(fn, ms))
  const clearTimer = opts.clearTimer ?? ((t) => clearTimeout(t as ReturnType<typeof setTimeout>))

  let source: EventSourceLike | null = null
  let timer: unknown = null
  let attempt = 0
  let everOpened = false
  let closed = false
  let state: StreamState = 'connecting'

  const setState = (s: StreamState) => {
    state = s
    opts.onState?.(s)
  }

  const open = () => {
    if (closed) return
    timer = null
    const src = create(opts.url)
    source = src
    src.onopen = () => {
      if (source !== src) return
      attempt = 0
      const wasReconnect = everOpened
      everOpened = true
      setState('open')
      if (wasReconnect) opts.onReconnect?.()
    }
    src.onerror = () => {
      if (source !== src || closed) return
      src.close()
      source = null
      const delay = backoffDelay(attempt, opts.backoff)
      attempt++
      setState('reconnecting')
      timer = setTimer(open, delay)
    }
    src.addEventListener('change', (ev: MessageEvent) => {
      if (source !== src) return
      try {
        const data = JSON.parse(String(ev.data)) as ChangeEvent
        if (data && typeof data.type === 'string') opts.onChange(data)
      } catch {
        // ignore malformed frames
      }
    })
    src.addEventListener('transform.run', (ev: MessageEvent) => {
      if (source !== src || !opts.onTransform) return
      try {
        const data = JSON.parse(String(ev.data)) as TransformRunEvent
        if (data && typeof data.item_id === 'string' && typeof data.binding_id === 'string' && typeof data.path === 'string' && typeof data.state === 'string') opts.onTransform(data)
      } catch {
        // ignore malformed frames
      }
    })
    src.addEventListener('notification', () => {
      if (source === src) opts.onNotification?.()
    })
  }

  setState('connecting')
  open()

  return {
    close() {
      closed = true
      if (timer !== null) clearTimer(timer)
      timer = null
      source?.close()
      source = null
      setState('closed')
    },
    get state() {
      return state
    },
    get attempt() {
      return attempt
    },
  }
}
