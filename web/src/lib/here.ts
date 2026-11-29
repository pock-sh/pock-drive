// Which drive folder is open, for things outside the page (the search box's
// "in this folder" scope). Folder URLs are paths now, so the id can't be read
// from the URL.
import { useEffect, useSyncExternalStore } from 'react'

let current: string | null = null
const listeners = new Set<() => void>()

function set(id: string | null) {
  if (current === id) return
  current = id
  for (const l of listeners) l()
}

function subscribe(fn: () => void) {
  listeners.add(fn)
  return () => {
    listeners.delete(fn)
  }
}

/** The open drive folder's id, or null (collections, settings…). */
export function useHereFolder(): string | null {
  return useSyncExternalStore(subscribe, () => current, () => null)
}

/** Called by the folder page while it shows a folder. */
export function useSetHereFolder(id: string | null) {
  useEffect(() => {
    set(id)
    return () => set(null)
  }, [id])
}
