/** True when a key event should go to a text field, not a shortcut. */
export function isTypingTarget(t: EventTarget | null): boolean {
  if (!(t instanceof HTMLElement)) return false
  if (t.isContentEditable) return true
  const tag = t.tagName
  if (tag === 'TEXTAREA' || tag === 'SELECT') return true
  if (tag === 'INPUT') {
    const type = (t as HTMLInputElement).type
    return !['checkbox', 'radio', 'button', 'submit', 'range', 'color', 'file'].includes(type)
  }
  return false
}

export function isMacPlatform() {
  return typeof navigator !== 'undefined' && /Mac|iPhone|iPad/.test(navigator.platform || navigator.userAgent)
}

/** cmd on macOS, ctrl elsewhere */
export function hasMod(e: { metaKey: boolean; ctrlKey: boolean }) {
  return isMacPlatform() ? e.metaKey : e.ctrlKey
}

/**
 * The app-wide shortcut a key press asks for, if any (Shell). While a
 * dialog is open the search box behind it can't take focus, but `?` still
 * opens the cheat sheet over it.
 */
export function shellShortcut(e: KeyboardEvent, dialogOpen: boolean): 'search' | 'shortcuts' | null {
  if (e.defaultPrevented) return null
  // ⌘K / Ctrl+K: search from anywhere, even mid-typing.
  if (!dialogOpen && hasMod(e) && !e.shiftKey && !e.altKey && e.key.toLowerCase() === 'k') return 'search'
  if (isTypingTarget(e.target)) return null
  if (!dialogOpen && e.key === '/' && !e.metaKey && !e.ctrlKey && !e.altKey) return 'search'
  if (e.key === '?' && !e.metaKey && !e.ctrlKey) return 'shortcuts'
  return null
}

export async function copyText(text: string): Promise<boolean> {
  try {
    await navigator.clipboard.writeText(text)
    return true
  } catch {
    // Fallback for non-secure contexts / denied permission.
    const ta = document.createElement('textarea')
    ta.value = text
    ta.style.position = 'fixed'
    ta.style.opacity = '0'
    document.body.appendChild(ta)
    ta.select()
    let ok = false
    try {
      ok = document.execCommand('copy')
    } catch {
      ok = false
    }
    ta.remove()
    return ok
  }
}

/** Trigger a browser download of a same-origin URL that redirects to a signed URL. */
export function downloadUrl(url: string) {
  const a = document.createElement('a')
  a.href = url
  a.rel = 'noopener'
  a.download = ''
  document.body.appendChild(a)
  a.click()
  a.remove()
}
