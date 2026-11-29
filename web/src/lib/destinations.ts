// Recent destinations: the last folders someone picked in a move, copy or
// shortcut dialog, so the next pick is one click. Kept per person in this
// browser, as ids only: names are looked up when shown, so a renamed folder
// shows its new name and one they can no longer open is dropped, never named.

export const DESTINATIONS_MAX = 5
const key = (userId: string) => `drive.recentDestinations.${userId}`

export function readDestinations(userId: string): string[] {
  try {
    const raw = localStorage.getItem(key(userId))
    const list: unknown = raw ? JSON.parse(raw) : []
    return Array.isArray(list) ? list.filter((x): x is string => typeof x === 'string' && x.length > 0).slice(0, DESTINATIONS_MAX) : []
  } catch {
    return []
  }
}

function write(userId: string, ids: string[]) {
  try {
    localStorage.setItem(key(userId), JSON.stringify(ids))
  } catch {
    // Storage full or blocked: recent destinations are a convenience.
  }
}

/** Put `id` first (once), keeping the newest five. */
export function rememberDestination(userId: string, id: string): string[] {
  const next = [id, ...readDestinations(userId).filter((x) => x !== id)].slice(0, DESTINATIONS_MAX)
  write(userId, next)
  return next
}

/** Drop one that can't be opened any more (gone, or no longer shared). */
export function forgetDestination(userId: string, id: string): string[] {
  const next = readDestinations(userId).filter((x) => x !== id)
  write(userId, next)
  return next
}
