import { useSyncExternalStore } from 'react'
import { createPortal } from 'react-dom'
import { useTopModal } from '../lib/modals'
import { Icon } from './Icon'

export interface ToastItem {
  id: number
  message: string
  tone: 'neutral' | 'danger' | 'success'
  action?: { label: string; onClick: () => void }
  /** A thin bar under the message: 0–1, or null for one that only says "working". */
  progress?: number | null
  /** Closed with its ✕ (not by its action or by time). */
  onDismiss?: () => void
}

let items: ToastItem[] = []
let nextId = 1
const listeners = new Set<() => void>()
const emit = () => listeners.forEach((l) => l())

/** `durationMs: 0` keeps it until it is dismissed (a wait with its own end). */
export function toast(
  message: string,
  opts: { tone?: ToastItem['tone']; action?: ToastItem['action']; durationMs?: number; progress?: number | null; onDismiss?: () => void } = {},
) {
  const id = nextId++
  const item: ToastItem = { id, message, tone: opts.tone ?? 'neutral', action: opts.action }
  if (opts.progress !== undefined) item.progress = opts.progress
  if (opts.onDismiss) item.onDismiss = opts.onDismiss
  items = [...items.slice(-3), item]
  emit()
  const ms = opts.durationMs ?? (opts.action ? 7000 : opts.tone === 'danger' ? 7000 : 4000)
  if (ms > 0) startTimer(id, ms)
  return id
}

// Timers stop while the pointer or keyboard focus is on the toasts (reaching
// for Undo), and the time left runs on once it leaves.
const timers = new Map<number, { left: number; since: number; handle: ReturnType<typeof setTimeout> | null }>()
let held = false

function startTimer(id: number, ms: number) {
  const t = { left: ms, since: Date.now(), handle: null as ReturnType<typeof setTimeout> | null }
  timers.set(id, t)
  if (!held) t.handle = setTimeout(() => dismiss(id), ms)
}

/** Hold every toast while someone is on them (true), or let them run out again (false). */
export function holdToasts(on: boolean) {
  if (on === held) return
  held = on
  const now = Date.now()
  for (const [id, t] of timers) {
    if (on) {
      if (t.handle) clearTimeout(t.handle)
      t.handle = null
      t.left = Math.max(t.left - (now - t.since), 0)
    } else {
      t.since = now
      // A little time to come back to it after leaving.
      t.handle = setTimeout(() => dismiss(id), Math.max(t.left, 1500))
    }
  }
}

/** Change a toast that is still showing (its words, its bar). */
export function updateToast(id: number, patch: Partial<Pick<ToastItem, 'message' | 'progress'>>) {
  if (!items.some((t) => t.id === id)) return
  items = items.map((t) => (t.id === id ? { ...t, ...patch } : t))
  emit()
}

export function dismiss(id: number) {
  const t = timers.get(id)
  if (t?.handle) clearTimeout(t.handle)
  timers.delete(id)
  const before = items.length
  items = items.filter((t) => t.id !== id)
  // The last one gone from under the pointer (its Undo clicked): no leave event follows.
  if (items.length === 0) held = false
  if (items.length !== before) emit()
}

/** Sign-out: the last person's toasts (and their Undo actions) go with them. */
export function dismissAll() {
  for (const t of timers.values()) if (t.handle) clearTimeout(t.handle)
  timers.clear()
  held = false
  if (items.length === 0) return
  items = []
  emit()
}

export function Toaster() {
  const list = useSyncExternalStore(
    (l) => {
      listeners.add(l)
      return () => listeners.delete(l)
    },
    () => items,
  )
  // One region for the whole app. A modal dialog puts the page under the top layer and makes it inert, so
  // while one is open the region moves inside the top one: seen, clickable, and still announced once.
  const modal = useTopModal()
  const region = (
    <div
      className="toasts"
      role="region"
      aria-label="Messages"
      aria-live="polite"
      onPointerEnter={() => holdToasts(true)}
      onPointerLeave={() => holdToasts(false)}
      onFocus={() => holdToasts(true)}
      onBlur={(e) => {
        if (!e.currentTarget.contains(e.relatedTarget as Node | null)) holdToasts(false)
      }}
    >
      {list.map((t) => (
        <div key={t.id} className={`toast toast-${t.tone}`} role={t.tone === 'danger' ? 'alert' : 'status'}>
          {t.tone === 'danger' && <Icon name="alert" size={16} />}
          {t.tone === 'success' && <Icon name="check" size={16} />}
          <span className="toast-msg">{t.message}</span>
          {t.progress !== undefined && <ToastBar value={t.progress} />}
          {t.action && (
            <button
              type="button"
              className="toast-action"
              onClick={() => {
                t.action!.onClick()
                dismiss(t.id)
              }}
            >
              {t.action.label}
            </button>
          )}
          <button
            type="button"
            className="toast-x"
            aria-label="Dismiss"
            onClick={() => {
              t.onDismiss?.()
              dismiss(t.id)
            }}
          >
            <Icon name="x" size={14} />
          </button>
        </div>
      ))}
    </div>
  )
  return modal ? createPortal(region, modal) : region
}

function ToastBar({ value }: { value: number | null }) {
  const pct = value === null ? null : Math.round(value * 100)
  return (
    <span className={`toast-bar gen-bar ${pct === null ? 'is-indeterminate' : ''}`} role="progressbar" aria-valuemin={0} aria-valuemax={100} aria-valuenow={pct ?? undefined}>
      <span className="gen-bar-fill" style={pct === null ? undefined : { width: `${pct}%` }} />
    </span>
  )
}
