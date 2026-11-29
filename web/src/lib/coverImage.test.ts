import { describe, expect, it } from 'vitest'
import { COVER_MAX_EDGE, browserRenderable, coverSize, halvingSteps, isSvg, parseLength, parseViewBox, svgGeometry } from './coverImage'

describe('coverSize', () => {
  it('fits the long edge to 1024, keeping the aspect', () => {
    expect(COVER_MAX_EDGE).toBe(1024)
    expect(coverSize(6000, 4000)).toEqual({ width: 1024, height: 683 })
    expect(coverSize(4000, 6000)).toEqual({ width: 683, height: 1024 })
    expect(coverSize(2048, 2048)).toEqual({ width: 1024, height: 1024 })
  })
  it('never upscales', () => {
    expect(coverSize(800, 600)).toEqual({ width: 800, height: 600 })
    expect(coverSize(1024, 10)).toEqual({ width: 1024, height: 10 })
    expect(coverSize(1, 1)).toEqual({ width: 1, height: 1 })
  })
  it('keeps extreme strips at least a pixel thick', () => {
    expect(coverSize(100000, 5)).toEqual({ width: 1024, height: 1 })
  })
  it('gives nothing for sizeless images', () => {
    expect(coverSize(0, 100)).toEqual({ width: 0, height: 0 })
    expect(coverSize(NaN, 100)).toEqual({ width: 0, height: 0 })
  })
})

describe('halvingSteps', () => {
  it('halves while half is still at least the target, then lands on it', () => {
    expect(halvingSteps({ width: 6000, height: 4000 }, { width: 1024, height: 683 })).toEqual([
      { width: 3000, height: 2000 },
      { width: 1500, height: 1000 },
      { width: 1024, height: 683 },
    ])
  })
  it('is a single step for small ratios', () => {
    expect(halvingSteps({ width: 1500, height: 1000 }, { width: 1024, height: 683 })).toEqual([{ width: 1024, height: 683 }])
    expect(halvingSteps({ width: 800, height: 600 }, { width: 800, height: 600 })).toEqual([{ width: 800, height: 600 }])
  })
  it('no step shrinks by more than half', () => {
    const steps = halvingSteps({ width: 40000, height: 30000 }, coverSize(40000, 30000))
    let prev = 40000
    for (const s of steps) {
      expect(s.width).toBeGreaterThanOrEqual(prev / 2 - 1)
      prev = s.width
    }
    expect(steps[steps.length - 1]).toEqual(coverSize(40000, 30000))
  })
})

describe('SVG geometry', () => {
  it('parses lengths loosely; percentages and junk are unknown', () => {
    expect(parseLength('120')).toBe(120)
    expect(parseLength('120px')).toBe(120)
    expect(parseLength(' 8.5cm ')).toBe(8.5)
    expect(parseLength('100%')).toBeNull()
    expect(parseLength('auto')).toBeNull()
    expect(parseLength('0')).toBeNull()
    expect(parseLength(null)).toBeNull()
  })
  it('parses viewBox with spaces or commas', () => {
    expect(parseViewBox('0 0 800 600')).toEqual({ width: 800, height: 600 })
    expect(parseViewBox('0,0,800,600')).toEqual({ width: 800, height: 600 })
    expect(parseViewBox(' -10, -10  40,20 ')).toEqual({ width: 40, height: 20 })
    expect(parseViewBox('0 0 800')).toBeNull()
    expect(parseViewBox('0 0 0 600')).toBeNull()
    expect(parseViewBox('a b c d')).toBeNull()
  })
  it('takes the aspect from the viewBox first', () => {
    expect(svgGeometry({ viewBox: '0 0 400 200', width: '10', height: '10' })).toEqual({ render: { width: 1024, height: 512 }, addViewBox: null })
  })
  it('falls back to width/height, adding a viewBox so content scales', () => {
    expect(svgGeometry({ width: '100px', height: '300px' })).toEqual({ render: { width: 341, height: 1024 }, addViewBox: '0 0 100 300' })
  })
  it('is square when nothing is known (no viewBox, percent sizes)', () => {
    expect(svgGeometry({})).toEqual({ render: { width: 1024, height: 1024 }, addViewBox: null })
    expect(svgGeometry({ width: '100%', height: '50%' })).toEqual({ render: { width: 1024, height: 1024 }, addViewBox: null })
    expect(svgGeometry({ width: '200' })).toEqual({ render: { width: 1024, height: 1024 }, addViewBox: null })
  })
  it('renders vectors at the full cover size even when small (they don’t blur)', () => {
    expect(svgGeometry({ viewBox: '0 0 16 16' }).render).toEqual({ width: 1024, height: 1024 })
  })
})

describe('what can be a cover', () => {
  it('spots SVGs by type, or by name when the type is missing', () => {
    expect(isSvg({ type: 'image/svg+xml' })).toBe(true)
    expect(isSvg({ type: '', name: 'logo.SVG' })).toBe(true)
    expect(isSvg({ type: 'image/png', name: 'x.svg' })).toBe(false)
  })
  it('knows which images a browser draws', () => {
    expect(['image/png', 'image/jpeg', 'image/webp', 'image/gif', 'image/svg+xml', 'image/avif'].every(browserRenderable)).toBe(true)
    expect(browserRenderable('image/tiff')).toBe(false)
    expect(browserRenderable('image/vnd.adobe.photoshop')).toBe(false)
  })
})
