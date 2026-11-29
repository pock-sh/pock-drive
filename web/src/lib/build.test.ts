import { afterEach, describe, expect, it, vi } from 'vitest'
import { reloadForNewBuild } from './build'

describe('reloadForNewBuild', () => {
  afterEach(() => {
    sessionStorage.clear()
    vi.unstubAllGlobals()
  })

  it('reloads once, then not again within a minute, so a missing file can’t loop', () => {
    const reload = vi.fn()
    vi.stubGlobal('location', { ...window.location, reload })
    expect(reloadForNewBuild(1_000_000)).toBe(true)
    expect(reloadForNewBuild(1_030_000)).toBe(false)
    expect(reloadForNewBuild(1_061_000)).toBe(true)
    expect(reload).toHaveBeenCalledTimes(2)
  })
})
