// How much texture the material previewer decodes, and what happens to loads that are overtaken. Pure (no three, no
// fetches): the device's hints give a budget of decoded pixels and the tier stepped up to by itself; a material's
// tier is held down to fit that budget; and a slot keeps the material on screen, disposing what a newer load replaced
// (after a moment, it may still be drawing) or a load that finished after it was given up on (at once).

import { chooseTier } from './materialManifest'

/** The largest texture side decoded. */
export const MAX_TEXTURE_SIDE = 8192

/** A tier's side in pixels: the manifest's width, else its name (`preview` 512, `1k`…), else the largest allowed. */
export function tierSide(t: { key: string; width: number | null; height: number | null }): number {
  const named = t.key === 'preview' ? 512 : /^(\d+)k$/i.test(t.key) ? Number(/^(\d+)k$/i.exec(t.key)![1]) * 1024 : null
  return Math.min(MAX_TEXTURE_SIDE, Math.max(t.width ?? 0, t.height ?? 0) || named || MAX_TEXTURE_SIDE)
}

/** A tier's decoded pixels: its width × height when the manifest gives both, else its side squared. */
export function tierPixels(t: { key: string; width: number | null; height: number | null }): number {
  if (t.width && t.height) return Math.min(t.width, MAX_TEXTURE_SIDE) * Math.min(t.height, MAX_TEXTURE_SIDE)
  const side = tierSide(t)
  return side * side
}

// ---------- the device ----------

/** What the browser says about the device; null for what it doesn't say (or says nonsense). */
export interface DeviceHints {
  /** `navigator.deviceMemory`, in GB (Chromium only; 0.25 to 8). */
  memoryGb: number | null
  /** `navigator.hardwareConcurrency`. */
  cores: number | null
  /** The screen's longer side, in CSS pixels. */
  screenCss: number | null
  /** `devicePixelRatio`. */
  pixelRatio: number | null
}

const positive = (v: unknown): number | null => (typeof v === 'number' && Number.isFinite(v) && v > 0 ? v : null)

/** The hints, read defensively (any of them may be missing, or throw). */
export function readDeviceHints(g: { navigator?: unknown; screen?: unknown; devicePixelRatio?: unknown } = globalThis as never): DeviceHints {
  const get = (f: () => unknown): number | null => {
    try {
      return positive(f())
    } catch {
      return null
    }
  }
  const nav = (g.navigator ?? {}) as { deviceMemory?: unknown; hardwareConcurrency?: unknown }
  const scr = (g.screen ?? {}) as { width?: unknown; height?: unknown }
  const w = get(() => scr.width)
  const h = get(() => scr.height)
  return {
    memoryGb: get(() => nav.deviceMemory),
    cores: get(() => nav.hardwareConcurrency),
    screenCss: w && h ? Math.max(w, h) : (w ?? h),
    pixelRatio: get(() => g.devicePixelRatio),
  }
}

export type DeviceClass = 'low' | 'small' | 'standard'

export interface TextureBudget {
  device: DeviceClass
  /** The most pixels one material decodes, across all its textures (each about 4 bytes, plus a third for mips). */
  maxPixels: number
  /** The tier stepped up to once the smallest is on screen, unless the person picked one; null: none. */
  autoTier: string | null
}

/** The tier stepped up to by itself on a device that can take it. */
export const STEP_UP_TIER = '1k'

/** Decoded pixels per material, by device: 6 Mpx is a dozen 512s (~32 MB); 16 Mpx a dozen 1ks; 48 Mpx a dozen 2ks. */
export const PIXEL_BUDGETS: Record<DeviceClass, number> = { low: 6 * 1024 * 1024, small: 16 * 1024 * 1024, standard: 48 * 1024 * 1024 }

/**
 * The budget for this device. Low (2 GB or less, or 2 cores or fewer): the smallest tier stays and the budget is a
 * dozen of them. Small (4 GB or less, a phone-sized screen, or a screen under 1280 device pixels): 1k at most, by
 * itself. Anything it can't tell is standard: as before, with a budget well past what the tiers read.
 */
export function textureBudget(h: DeviceHints): TextureBudget {
  const device: DeviceClass =
    (h.memoryGb !== null && h.memoryGb <= 2) || (h.cores !== null && h.cores <= 2)
      ? 'low'
      : (h.memoryGb !== null && h.memoryGb <= 4) || (h.screenCss !== null && (h.screenCss < 900 || h.screenCss * (h.pixelRatio ?? 1) < 1280))
        ? 'small'
        : 'standard'
  return { device, maxPixels: PIXEL_BUDGETS[device], autoTier: device === 'low' ? null : STEP_UP_TIER }
}

// ---------- fitting a material to it ----------

type Tiered = { tiers: readonly { key: string; width: number | null; height: number | null }[] }

/** The pixels a material's textures decode at quality `want` (each at the tier chooseTier gives it). */
export function materialPixels(textures: readonly Tiered[], want: string | null, order: readonly string[]): number {
  let total = 0
  for (const t of textures) if (t.tiers.length) total += tierPixels(chooseTier(t.tiers, want, order))
  return total
}

/**
 * The quality to read for `want` within `maxPixels`: `want` when it fits, else the largest quality below it that does
 * (`order` is smallest first), else the smallest (null; textures past the budget are then left out as it decodes).
 * `capped`: it's below what was asked for.
 */
export function fitTier(textures: readonly Tiered[], want: string | null, order: readonly string[], maxPixels: number): { tier: string | null; capped: boolean } {
  if (want === null || materialPixels(textures, want, order) <= maxPixels) return { tier: want, capped: false }
  const at = order.indexOf(want)
  for (let i = (at < 0 ? order.length : at) - 1; i > 0; i--) {
    if (materialPixels(textures, order[i]!, order) <= maxPixels) return { tier: order[i]!, capped: true }
  }
  return { tier: null, capped: true }
}

/** The tier to step up to by itself once the smallest is shown: the budget's, when the material has it and it fits. */
export function stepUpTier(textures: readonly Tiered[], order: readonly string[], budget: TextureBudget): string | null {
  const t = budget.autoTier
  if (!t || !order.includes(t) || order.indexOf(t) === 0) return null
  return fitTier(textures, t, order, budget.maxPixels).capped ? null : t
}

/** Decoded pixels counted as textures are made, so a material never goes past its budget (whatever its headers said). */
export function pixelCounter(max: number) {
  let used = 0
  return {
    get used() {
      return used
    },
    /** Takes `pixels` if they fit: false (nothing taken) when they don't. */
    take(pixels: number): boolean {
      if (!(pixels >= 0) || used + pixels > max) return false
      used += pixels
      return true
    },
    give(pixels: number): void {
      used = Math.max(0, used - pixels)
    },
  }
}

// ---------- loads that are overtaken ----------

export interface Disposable {
  dispose(): void
}

/**
 * What's on screen, as loads finish. `settle(value, live)`: a load finished; `live` false means it was given up on (a
 * newer one was asked for, or the viewer closed), so it's disposed now and never shown. A live one is shown, and the
 * one it replaces is disposed after `retireMs` (it may still be on the frame being drawn). `close()` disposes all of
 * them now (the viewer closing); the slot can be used again after.
 */
export function shownSlot<T extends Disposable>(retireMs: number, timers: { set: (f: () => void, ms: number) => unknown; clear: (id: unknown) => void } = { set: (f, ms) => setTimeout(f, ms), clear: (id) => clearTimeout(id as ReturnType<typeof setTimeout>) }) {
  let shown: T | null = null
  const retiring = new Map<T, unknown>()
  const retire = (v: T) => {
    if (retiring.has(v)) return
    retiring.set(
      v,
      timers.set(() => {
        retiring.delete(v)
        v.dispose()
      }, retireMs),
    )
  }
  return {
    get current(): T | null {
      return shown
    },
    /** Disposals waiting (for tests and the note). */
    get retiring(): number {
      return retiring.size
    },
    settle(value: T, live: boolean): boolean {
      if (!live) {
        if (value !== shown && !retiring.has(value)) value.dispose()
        return false
      }
      const prev = shown
      shown = value
      if (prev && prev !== value) retire(prev)
      return true
    },
    close(): void {
      for (const [v, id] of retiring) {
        timers.clear(id)
        v.dispose()
      }
      retiring.clear()
      shown?.dispose()
      shown = null
    },
  }
}
