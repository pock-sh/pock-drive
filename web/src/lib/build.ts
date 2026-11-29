import { lazy } from 'react'

const KEY = 'drive:reloaded-for-build'

// reloadForNewBuild loads the current build when a page from before a deploy
// asks for one of its old files (they're gone once the new build is live).
// At most once a minute, so a file that's really missing doesn't loop.
export function reloadForNewBuild(now = Date.now()): boolean {
  try {
    const last = Number(sessionStorage.getItem(KEY) ?? 0)
    if (now - last < 60_000) return false
    sessionStorage.setItem(KEY, String(now))
  } catch {
    return false
  }
  window.location.reload()
  return true
}

// lazyPage is React's lazy() that reloads into the new build instead of
// failing when the split-off file is gone.
export const lazyPage: typeof lazy = (load) =>
  lazy(() =>
    load().catch((err: unknown) => {
      if (reloadForNewBuild()) return new Promise<never>(() => {})
      throw err
    }),
  )
