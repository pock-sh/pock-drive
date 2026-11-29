import { describe, expect, it, vi } from 'vitest'
import { PIXEL_BUDGETS, fitTier, materialPixels, pixelCounter, readDeviceHints, shownSlot, stepUpTier, textureBudget, tierPixels, type DeviceHints } from './materialLoad'
import { packageMaterials, parseManifest, qualityTiers } from './materialManifest'
import { packageLayer } from '../test/usdz'

const NONE: DeviceHints = { memoryGb: null, cores: null, screenCss: null, pixelRatio: null }

/** The sample material: four textures, each `preview` 512² and `1k` 1024². */
function sample() {
  const m = packageMaterials(parseManifest(packageLayer()))[0]!
  return { textures: m.textures, order: qualityTiers(m) }
}

describe('reading the device', () => {
  it('takes what the browser says', () => {
    expect(readDeviceHints({ navigator: { deviceMemory: 4, hardwareConcurrency: 8 }, screen: { width: 390, height: 844 }, devicePixelRatio: 3 })).toEqual({
      memoryGb: 4,
      cores: 8,
      screenCss: 844,
      pixelRatio: 3,
    })
  })

  it('missing, nonsense or throwing hints are null', () => {
    expect(readDeviceHints({})).toEqual(NONE)
    const throwing = {
      get deviceMemory(): number {
        throw new Error('nope')
      },
      hardwareConcurrency: Number.NaN,
    }
    expect(readDeviceHints({ navigator: throwing, screen: { width: 0, height: -1 }, devicePixelRatio: 'x' })).toEqual(NONE)
    expect(readDeviceHints({ screen: { width: 1200 } }).screenCss).toBe(1200)
  })
})

describe('the texture budget', () => {
  it('a device that says nothing is standard: steps up to 1k as before', () => {
    expect(textureBudget(NONE)).toEqual({ device: 'standard', maxPixels: PIXEL_BUDGETS.standard, autoTier: '1k' })
    expect(textureBudget({ memoryGb: 8, cores: 8, screenCss: 1440, pixelRatio: 2 }).device).toBe('standard')
  })

  it('low memory or few cores stays on the smallest tier', () => {
    expect(textureBudget({ ...NONE, memoryGb: 2 })).toEqual({ device: 'low', maxPixels: PIXEL_BUDGETS.low, autoTier: null })
    expect(textureBudget({ ...NONE, cores: 2 }).device).toBe('low')
  })

  it('4 GB, a phone-sized screen or a small one in device pixels is small', () => {
    expect(textureBudget({ ...NONE, memoryGb: 4 }).device).toBe('small')
    expect(textureBudget({ ...NONE, screenCss: 844, pixelRatio: 3 }).device).toBe('small')
    expect(textureBudget({ ...NONE, screenCss: 1024, pixelRatio: 1 }).device).toBe('small')
    expect(textureBudget({ ...NONE, screenCss: 1024, pixelRatio: 2 }).device).toBe('standard')
    expect(textureBudget({ ...NONE, memoryGb: 4 }).autoTier).toBe('1k')
  })

  it('budgets grow with the device', () => {
    expect(PIXEL_BUDGETS.low).toBeLessThan(PIXEL_BUDGETS.small)
    expect(PIXEL_BUDGETS.small).toBeLessThan(PIXEL_BUDGETS.standard)
  })
})

describe('fitting a material to the budget', () => {
  it('counts each texture at the tier it would read', () => {
    const { textures, order } = sample()
    expect(order).toEqual(['preview', '1k'])
    expect(materialPixels(textures, null, order)).toBe(4 * 512 * 512)
    expect(materialPixels(textures, '1k', order)).toBe(4 * 1024 * 1024)
    expect(tierPixels({ key: '2k', width: null, height: null })).toBe(2048 * 2048)
    expect(tierPixels({ key: 'odd', width: 100, height: 50 })).toBe(5000)
  })

  it('keeps the asked quality when it fits, else steps down, else the smallest', () => {
    const { textures, order } = sample()
    expect(fitTier(textures, '1k', order, 4 * 1024 * 1024)).toEqual({ tier: '1k', capped: false })
    expect(fitTier(textures, '1k', order, 4 * 1024 * 1024 - 1)).toEqual({ tier: null, capped: true })
    expect(fitTier(textures, null, order, 1)).toEqual({ tier: null, capped: false })
    const three = ['preview', '1k', '2k']
    const t = [{ tiers: [{ key: 'preview', width: 512, height: 512 }, { key: '1k', width: 1024, height: 1024 }, { key: '2k', width: 2048, height: 2048 }] }]
    expect(fitTier(t, '2k', three, 2 * 1024 * 1024)).toEqual({ tier: '1k', capped: true })
  })

  it('steps up by itself only to a tier the material has and the budget takes', () => {
    const { textures, order } = sample()
    expect(stepUpTier(textures, order, textureBudget(NONE))).toBe('1k')
    expect(stepUpTier(textures, order, textureBudget({ ...NONE, memoryGb: 1 }))).toBeNull()
    expect(stepUpTier(textures, order, { device: 'small', maxPixels: 1024 * 1024, autoTier: '1k' })).toBeNull()
    expect(stepUpTier(textures, ['preview'], textureBudget(NONE))).toBeNull()
  })

  it('the counter holds decoded pixels to the budget', () => {
    const c = pixelCounter(100)
    expect(c.take(60)).toBe(true)
    expect(c.take(50)).toBe(false)
    expect(c.used).toBe(60)
    c.give(60)
    expect(c.take(100)).toBe(true)
    expect(c.take(Number.NaN)).toBe(false)
  })
})

describe('loads that are overtaken', () => {
  function timers() {
    const due: { f: () => void; id: number }[] = []
    let n = 0
    return {
      due,
      set: (f: () => void) => {
        due.push({ f, id: ++n })
        return n
      },
      clear: (id: unknown) => {
        const i = due.findIndex((d) => d.id === id)
        if (i >= 0) due.splice(i, 1)
      },
      run: () => due.splice(0).forEach((d) => d.f()),
    }
  }
  const made = () => ({ dispose: vi.fn() })

  it('a load given up on is freed at once and never shown', () => {
    const slot = shownSlot<ReturnType<typeof made>>(500, timers())
    const late = made()
    expect(slot.settle(late, false)).toBe(false)
    expect(late.dispose).toHaveBeenCalledTimes(1)
    expect(slot.current).toBeNull()
  })

  it('a newer one replaces what is shown, which is freed after a moment', () => {
    const t = timers()
    const slot = shownSlot<ReturnType<typeof made>>(500, t)
    const a = made()
    const b = made()
    expect(slot.settle(a, true)).toBe(true)
    expect(slot.settle(b, true)).toBe(true)
    expect(slot.current).toBe(b)
    expect(a.dispose).not.toHaveBeenCalled()
    expect(slot.retiring).toBe(1)
    t.run()
    expect(a.dispose).toHaveBeenCalledTimes(1)
    expect(b.dispose).not.toHaveBeenCalled()
  })

  it('switching quickly frees every superseded load exactly once', () => {
    const t = timers()
    const slot = shownSlot<ReturnType<typeof made>>(500, t)
    const loads = Array.from({ length: 6 }, made)
    // Loads 0, 2 and 5 were the latest when they finished; the others were overtaken first.
    loads.forEach((l, i) => slot.settle(l, i === 0 || i === 2 || i === 5))
    t.run()
    expect(slot.current).toBe(loads[5])
    for (const [i, l] of loads.entries()) expect(l.dispose).toHaveBeenCalledTimes(i === 5 ? 0 : 1)
  })

  it('closing frees what is shown and what is waiting, now', () => {
    const t = timers()
    const slot = shownSlot<ReturnType<typeof made>>(500, t)
    const a = made()
    const b = made()
    slot.settle(a, true)
    slot.settle(b, true)
    slot.close()
    expect(a.dispose).toHaveBeenCalledTimes(1)
    expect(b.dispose).toHaveBeenCalledTimes(1)
    expect(t.due).toHaveLength(0)
    expect(slot.current).toBeNull()
  })
})
