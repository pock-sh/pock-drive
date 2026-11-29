import { describe, expect, it } from 'vitest'
import { autoScrollSpeed, hitTest, intersects, itemRect, marqueeSelect, rectFrom, startsMarquee, type ListGeometry } from './marquee'
import { emptySelection, selectOnly } from './selection'

const list: ListGeometry = { view: 'list', top: 32, rowH: 40, inset: 12, width: 800 }
// 3 columns of (800 - 40 - 28) / 3 = 244px cards
const grid: ListGeometry = { view: 'grid', top: 16, cols: 3, width: 800, padX: 20, gap: 14, cardH: 206 }
const ids = ['a', 'b', 'c', 'd', 'e', 'f', 'g']

describe('marquee geometry', () => {
  it('normalises a rectangle dragged in any direction', () => {
    expect(rectFrom({ x: 50, y: 90 }, { x: 10, y: 20 })).toEqual({ left: 10, top: 20, right: 50, bottom: 90 })
  })

  it('needs overlapping area to intersect; touching edges miss', () => {
    const a = { left: 0, top: 0, right: 10, bottom: 10 }
    expect(intersects(a, { left: 5, top: 5, right: 20, bottom: 20 })).toBe(true)
    expect(intersects(a, { left: 10, top: 0, right: 20, bottom: 10 })).toBe(false)
  })

  it('lays out list rows below the header and grid cards in columns', () => {
    expect(itemRect(list, 2)).toEqual({ left: 12, top: 112, right: 788, bottom: 152 })
    const r = itemRect(grid, 4) // row 1, column 1
    expect(r.left).toBeCloseTo(20 + 244 + 14)
    expect(r.top).toBe(16 + 206 + 14)
    expect(r.bottom - r.top).toBe(206)
  })

  it('hits list rows the rectangle spans, including off-screen ones', () => {
    // y 40..130: rows 0 (32-72), 1 (72-112), 2 (112-152)
    expect(hitTest(rectFrom({ x: 100, y: 40 }, { x: 300, y: 130 }), list, 7)).toEqual([0, 1, 2])
    // past the last row: clamps to what exists
    expect(hitTest(rectFrom({ x: 100, y: 250 }, { x: 300, y: 5000 }), list, 7)).toEqual([5, 6])
    // in the header or the side gutter: nothing
    expect(hitTest(rectFrom({ x: 100, y: 0 }, { x: 300, y: 30 }), list, 7)).toEqual([])
    expect(hitTest(rectFrom({ x: 0, y: 40 }, { x: 10, y: 400 }), list, 7)).toEqual([])
  })

  it('hits grid cards by column, skipping gaps and missing cells', () => {
    // A thin band down the first column, over two rows
    expect(hitTest(rectFrom({ x: 30, y: 20 }, { x: 60, y: 300 }), grid, 7)).toEqual([0, 3])
    // Only inside the gap between columns: no card
    expect(hitTest(rectFrom({ x: 266, y: 20 }, { x: 276, y: 100 }), grid, 7)).toEqual([])
    // The third row has one card (index 6)
    expect(hitTest(rectFrom({ x: 30, y: 460 }, { x: 790, y: 500 }), grid, 7)).toEqual([6])
  })
})

describe('marqueeSelect', () => {
  it('replaces the selection with the hits', () => {
    const s = marqueeSelect(selectOnly('g'), ids, [1, 2], false)
    expect([...s.selected]).toEqual(['b', 'c'])
    expect(s.anchor).toBe('b')
    expect(s.focus).toBe('c')
  })

  it('adds to the starting selection when additive', () => {
    const s = marqueeSelect(selectOnly('g'), ids, [0], true)
    expect([...s.selected].sort()).toEqual(['a', 'g'])
  })

  it('an empty rectangle clears (or keeps, when additive) the selection', () => {
    expect(marqueeSelect(selectOnly('g'), ids, [], false).selected.size).toBe(0)
    expect([...marqueeSelect(selectOnly('g'), ids, [], true).selected]).toEqual(['g'])
    expect(marqueeSelect(emptySelection, ids, [], false).anchor).toBeNull()
  })
})

describe('autoScrollSpeed', () => {
  it('is zero in the middle and ramps up toward each edge', () => {
    expect(autoScrollSpeed(300, 100, 600)).toBe(0)
    expect(autoScrollSpeed(140, 100, 600)).toBeLessThan(0)
    expect(autoScrollSpeed(110, 100, 600)).toBeLessThan(autoScrollSpeed(140, 100, 600))
    expect(autoScrollSpeed(580, 100, 600)).toBeGreaterThan(0)
  })

  it('is full speed past the edge, outside the viewport', () => {
    expect(autoScrollSpeed(20, 100, 600)).toBe(-22)
    expect(autoScrollSpeed(900, 100, 600)).toBe(22)
  })

  it('keeps a usable middle in a short viewport', () => {
    expect(autoScrollSpeed(150, 100, 200)).toBe(0)
  })
})

describe('startsMarquee', () => {
  it('starts on empty space only', () => {
    document.body.innerHTML = '<div id="fl"><div data-row=""><span id="cell">x</span></div><button id="b">b</button><input id="i"/><div id="empty"></div></div>'
    expect(startsMarquee(document.getElementById('empty'))).toBe(true)
    expect(startsMarquee(document.getElementById('cell'))).toBe(false)
    expect(startsMarquee(document.getElementById('b'))).toBe(false)
    expect(startsMarquee(document.getElementById('i'))).toBe(false)
    document.body.innerHTML = ''
  })
})
