import { afterEach, describe, expect, it, vi } from 'vitest'
import { MAX_TEXTURE_SIDE, entryBudget, imageSize, manifestProvider, tierSide } from './materialProvider'
import { MAX_ENTRY, memorySource, probeMaterialPackage } from './materialSource'
import { samplePackage } from '../test/usdz'

function png(w: number, h: number): Uint8Array {
  const b = new Uint8Array(33)
  const v = new DataView(b.buffer)
  b.set([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a])
  v.setUint32(8, 13)
  b.set([0x49, 0x48, 0x44, 0x52], 12)
  v.setUint32(16, w)
  v.setUint32(20, h)
  return b
}

function jpeg(w: number, h: number): Uint8Array {
  // SOI, an APP0 segment to skip, then SOF0.
  const b = new Uint8Array([0xff, 0xd8, 0xff, 0xe0, 0x00, 0x04, 0x00, 0x00, 0xff, 0xc0, 0x00, 0x11, 0x08, h >> 8, h & 255, w >> 8, w & 255, 3, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0])
  return b
}

function webpX(w: number, h: number): Uint8Array {
  const b = new Uint8Array(30)
  b.set([0x52, 0x49, 0x46, 0x46], 0)
  b.set([0x57, 0x45, 0x42, 0x50], 8)
  b.set([0x56, 0x50, 0x38, 0x58], 12)
  const W = w - 1
  const H = h - 1
  b.set([W & 255, (W >> 8) & 255, (W >> 16) & 255, H & 255, (H >> 8) & 255, (H >> 16) & 255], 24)
  return b
}

describe('texture limits', () => {
  it('reads an image’s size from its header, without decoding it', () => {
    expect(imageSize(png(2048, 1024))).toEqual({ width: 2048, height: 1024 })
    expect(imageSize(png(100_000, 100_000))).toEqual({ width: 100_000, height: 100_000 })
    expect(imageSize(jpeg(4000, 3000))).toEqual({ width: 4000, height: 3000 })
    expect(imageSize(webpX(16384, 2))).toEqual({ width: 16384, height: 2 })
    expect(imageSize(new Uint8Array([1, 2, 3]))).toBeNull()
  })

  it('caps what a tier may take before it is fetched', () => {
    expect(tierSide({ key: 'preview', width: null, height: null })).toBe(512)
    expect(tierSide({ key: '2k', width: null, height: null })).toBe(2048)
    expect(tierSide({ key: 'odd', width: 300, height: 900 })).toBe(900)
    expect(tierSide({ key: 'huge', width: null, height: null })).toBe(MAX_TEXTURE_SIDE)
    expect(tierSide({ key: '64k', width: null, height: null })).toBe(MAX_TEXTURE_SIDE)
    expect(entryBudget(512)).toBe(512 * 512 * 8 + 1024 * 1024)
    expect(entryBudget(8192)).toBe(MAX_ENTRY)
  })
})

describe('building a material', () => {
  /** createImageBitmap (absent in jsdom): bitmaps of `side`², each remembered so the test can see it closed. */
  function bitmaps(side = 512) {
    const made: { width: number; height: number; close: ReturnType<typeof vi.fn> }[] = []
    vi.stubGlobal(
      'createImageBitmap',
      vi.fn(async () => {
        const b = { width: side, height: side, close: vi.fn() }
        made.push(b)
        return b
      }),
    )
    return made
  }
  afterEach(() => vi.unstubAllGlobals())

  async function provider(src = memorySource(samplePackage())) {
    const probe = (await probeMaterialPackage(memorySource(samplePackage())))!
    const p = await manifestProvider(src, probe, new AbortController().signal)
    return { p, id: p.materials[0]!.id }
  }

  it('decodes no more pixels than the budget: the rest are left out, in plain words', async () => {
    const made = bitmaps(512)
    const { p, id } = await provider()
    const built = await p.build(id, null, { signal: new AbortController().signal, anisotropy: 1, maxPixels: 2 * 512 * 512 })
    expect(built.sizes.size).toBe(2)
    expect(built.missing.filter((m) => /texture budget/.test(m))).toHaveLength(2)
    // The two that didn't fit were closed as soon as they were decoded.
    expect(made.filter((b) => b.close.mock.calls.length > 0)).toHaveLength(2)
    built.dispose()
    expect(made.every((b) => b.close.mock.calls.length > 0)).toBe(true)
  })

  it('asks for a lower tier when the one asked for is past the budget', async () => {
    bitmaps(512)
    const { p, id } = await provider()
    const built = await p.build(id, '1k', { signal: new AbortController().signal, anisotropy: 1, maxPixels: 4 * 1024 * 1024 - 1 })
    expect(built.capped).toBe(true)
    expect(built.tier).toBeNull()
    expect([...built.sizes.values()].every((s) => s.tier === 'preview')).toBe(true)
    const full = await p.build(id, '1k', { signal: new AbortController().signal, anisotropy: 1 })
    expect(full).toMatchObject({ tier: '1k', capped: false })
    built.dispose()
    full.dispose()
  })

  it('given up on mid-way, it frees every texture it made and stops its reads', async () => {
    const made = bitmaps(512)
    const z = samplePackage()
    const mem = memorySource(z)
    const abort = new AbortController()
    let reads = 0
    let hungSignal: AbortSignal | undefined
    // The first texture read hangs until the build is given up on; the others finish and decode.
    const src = {
      size: z.length,
      fetched: 0,
      read: (s: number, e: number, signal?: AbortSignal) => {
        if (++reads > 1) return mem.read(s, e)
        hungSignal = signal
        return new Promise<Uint8Array>((_, reject) => signal?.addEventListener('abort', () => reject(new DOMException('Aborted', 'AbortError'))))
      },
    }
    const { p, id } = await provider(src)
    const building = p.build(id, null, { signal: abort.signal, anisotropy: 1 })
    await vi.waitFor(() => expect(made).toHaveLength(3))
    abort.abort()
    await expect(building).rejects.toMatchObject({ name: 'AbortError' })
    expect(hungSignal?.aborted).toBe(true)
    expect(made.every((b) => b.close.mock.calls.length === 1)).toBe(true)
  })
})
