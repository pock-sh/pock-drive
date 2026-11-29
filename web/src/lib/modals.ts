import { useSyncExternalStore } from 'react'

// The app's open modal dialogs, last opened on top. A modal (showModal) sits in
// the browser's top layer, above any z-index, and makes the rest of the page
// inert; anything that must stay seen and usable over it (the toasts) renders
// inside the top one (components/Toast.tsx).

let stack: HTMLDialogElement[] = []
const listeners = new Set<() => void>()
const emit = () => listeners.forEach((l) => l())

/**
 * Opens `d` as a modal (or, where the browser can't, as a plain open dialog)
 * and keeps it on the stack until the returned function closes it.
 */
export function openModal(d: HTMLDialogElement): () => void {
  if (typeof d.showModal === 'function') {
    try {
      d.showModal()
    } catch {
      d.setAttribute('open', '')
    }
  } else d.setAttribute('open', '')
  stack = [...stack.filter((x) => x !== d), d]
  emit()
  return () => {
    if (typeof d.close === 'function' && d.open) d.close()
    else d.removeAttribute('open')
    const before = stack.length
    stack = stack.filter((x) => x !== d)
    if (stack.length !== before) emit()
  }
}

/** The modal on top, or null when none is open. */
export function topModal(): HTMLDialogElement | null {
  return stack[stack.length - 1] ?? null
}

export function useTopModal(): HTMLDialogElement | null {
  return useSyncExternalStore(
    (l) => {
      listeners.add(l)
      return () => listeners.delete(l)
    },
    topModal,
    () => null,
  )
}
