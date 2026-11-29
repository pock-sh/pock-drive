// What this browser has sent through an upload link, kept in localStorage so
// someone who comes back (or reloads mid-way) can see what already went and
// isn't asked to guess. The list lives on the device only: the server never
// tells an upload link's visitor what the folder holds.

import { useCallback, useEffect, useState } from 'react'

export interface SentFile {
  /** The local file's identity: name, size and modified time. */
  key: string
  name: string
  size: number
  /** When it was added (ISO). */
  at: string
  /** False while it uploads, and for one that never finished. */
  done: boolean
}

/** Newest first; older entries fall off the end. */
export const SENT_LIMIT = 500

const storageKey = (token: string) => `drive.sent.${token}`

/** Identity of a local file: the same file chosen again has the same key. */
export function sentKey(file: Blob, name: string): string {
  const mod = (file as Partial<File>).lastModified
  return `${name}|${file.size}|${typeof mod === 'number' && mod > 0 ? mod : ''}`
}

function isSent(v: unknown): v is SentFile {
  if (!v || typeof v !== 'object') return false
  const s = v as Record<string, unknown>
  return typeof s.key === 'string' && typeof s.name === 'string' && typeof s.size === 'number' && typeof s.at === 'string' && typeof s.done === 'boolean'
}

export function readSent(token: string): SentFile[] {
  try {
    const raw = localStorage.getItem(storageKey(token))
    const list: unknown = raw ? JSON.parse(raw) : []
    return Array.isArray(list) ? list.filter(isSent).slice(0, SENT_LIMIT) : []
  } catch {
    return []
  }
}

function writeSent(token: string, list: SentFile[]) {
  try {
    if (list.length === 0) localStorage.removeItem(storageKey(token))
    else localStorage.setItem(storageKey(token), JSON.stringify(list.slice(0, SENT_LIMIT)))
  } catch {
    // Storage full or switched off: the list lasts for this page only.
  }
}

/** Adds files as started; one already listed moves to the top and starts again. */
export function withStarted(list: SentFile[], files: { key: string; name: string; size: number }[], now: Date = new Date()): SentFile[] {
  const keys = new Set(files.map((f) => f.key))
  const at = now.toISOString()
  return [...files.map((f) => ({ ...f, at, done: false })), ...list.filter((s) => !keys.has(s.key))].slice(0, SENT_LIMIT)
}

export function withDone(list: SentFile[], key: string, now: Date = new Date()): SentFile[] {
  return list.map((s) => (s.key === key ? { ...s, done: true, at: now.toISOString() } : s))
}

/**
 * The list for one link. Every change is read-modify-write against storage, so
 * two tabs on the same link add to one list instead of overwriting each other.
 */
export function useSentFiles(token: string) {
  const [sent, setSent] = useState<SentFile[]>(() => readSent(token))

  useEffect(() => {
    setSent(readSent(token))
    const onStorage = (e: StorageEvent) => {
      if (e.key === null || e.key === storageKey(token)) setSent(readSent(token))
    }
    window.addEventListener('storage', onStorage)
    return () => window.removeEventListener('storage', onStorage)
  }, [token])

  const change = useCallback(
    (fn: (list: SentFile[]) => SentFile[]) => {
      const next = fn(readSent(token))
      writeSent(token, next)
      setSent(next)
    },
    [token],
  )

  const started = useCallback((files: { key: string; name: string; size: number }[]) => change((l) => withStarted(l, files)), [change])
  const finished = useCallback((key: string) => change((l) => withDone(l, key)), [change])
  const forget = useCallback((key: string) => change((l) => l.filter((s) => s.key !== key)), [change])
  const clear = useCallback(() => change(() => []), [change])

  return { sent, started, finished, forget, clear }
}
