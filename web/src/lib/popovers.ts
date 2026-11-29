import { useEffect, useRef } from 'react'

// The top bar's popovers (the search dropdown, the notifications panel): one
// open at a time. Opening one tells the others, which close.

export type PopoverName = 'search' | 'bell'

const EVENT = 'drive:popover-open'

/** Say that `name` has opened: every other popover closes. */
export function announceOpen(name: PopoverName) {
  window.dispatchEvent(new CustomEvent<PopoverName>(EVENT, { detail: name }))
}

/** Announces `name` when `open` becomes true, and calls `close` when another popover opens. */
export function useOnePopover(name: PopoverName, open: boolean, close: () => void) {
  const closeRef = useRef(close)
  closeRef.current = close
  useEffect(() => {
    if (open) announceOpen(name)
  }, [open, name])
  useEffect(() => {
    if (!open) return
    const on = (e: Event) => {
      if ((e as CustomEvent<PopoverName>).detail !== name) closeRef.current()
    }
    window.addEventListener(EVENT, on)
    return () => window.removeEventListener(EVENT, on)
  }, [open, name])
}
