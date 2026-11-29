import { useCallback, useState } from 'react'

export type ThemePref = 'system' | 'light' | 'dark'
const KEY = 'drive.theme'

export function readTheme(): ThemePref {
  try {
    const t = localStorage.getItem(KEY)
    return t === 'light' || t === 'dark' ? t : 'system'
  } catch {
    return 'system'
  }
}

export function applyTheme(t: ThemePref) {
  const root = document.documentElement
  if (t === 'system') delete root.dataset.theme
  else root.dataset.theme = t
}

export function useTheme(): [ThemePref, (t: ThemePref) => void] {
  const [theme, setTheme] = useState<ThemePref>(readTheme)
  const set = useCallback((t: ThemePref) => {
    setTheme(t)
    applyTheme(t)
    try {
      if (t === 'system') localStorage.removeItem(KEY)
      else localStorage.setItem(KEY, t)
    } catch {
      // storage unavailable: the choice lasts for this page only
    }
  }, [])
  return [theme, set]
}

/** Small typed localStorage preference with a safe fallback. */
export function usePref<T extends string>(key: string, fallback: T, allowed: readonly T[]): [T, (v: T) => void] {
  const [v, setV] = useState<T>(() => {
    try {
      const s = localStorage.getItem(`drive.${key}`) as T | null
      return s && allowed.includes(s) ? s : fallback
    } catch {
      return fallback
    }
  })
  const set = useCallback(
    (next: T) => {
      setV(next)
      try {
        localStorage.setItem(`drive.${key}`, next)
      } catch {
        // ignore
      }
    },
    [key],
  )
  return [v, set]
}
