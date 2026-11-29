import { describe, expect, it } from 'vitest'
import { placeList } from './placement'

// A 32px field; the container shows y 100–700 unless a test says otherwise.
const field = (top: number) => ({ top, bottom: top + 32 })
const bounds = { top: 100, bottom: 700 }

describe('placeList', () => {
  it('goes below when the whole list fits there', () => {
    expect(placeList(field(200), bounds, 150)).toEqual({ side: 'below', maxHeight: 240, scroll: 0 })
    // Room for the list but not the full cap: the cap is the room.
    expect(placeList(field(500), bounds, 150)).toEqual({ side: 'below', maxHeight: 156, scroll: 0 })
  })

  it('flips above at the bottom of a panel, capped to the room above', () => {
    // 4 rows (130px) under a field 60px from the bottom edge: no room below, plenty above.
    expect(placeList(field(608), bounds, 130)).toEqual({ side: 'above', maxHeight: 240, scroll: 0 })
    // A long list above a field near the top of the room: capped to what is there.
    expect(placeList({ top: 300, bottom: 332 }, { top: 100, bottom: 400 }, 180)).toEqual({ side: 'above', maxHeight: 188, scroll: 0 })
  })

  it('caps a long list at 240 and only needs room for that much', () => {
    expect(placeList(field(200), bounds, 1000)).toEqual({ side: 'below', maxHeight: 240, scroll: 0 })
    expect(placeList(field(600), bounds, 1000)).toEqual({ side: 'above', maxHeight: 240, scroll: 0 })
  })

  it('scrolls the container when neither side has room, keeping the field in view', () => {
    // Container 100–300, field at 180: 76px below, 68px above, list wants 150.
    const p = placeList({ top: 180, bottom: 212 }, { top: 100, bottom: 300 }, 150)
    expect(p.side).toBe('below')
    // The field can move up 72px (to 8px under the top edge): 76 + 72 = 148 of room.
    expect(p.scroll).toBe(72)
    expect(p.maxHeight).toBe(148)
  })

  it('scrolls a field that sits below the visible part back into view', () => {
    // The field is under the bottom edge (bottom 732 > 700): not flipped above
    // (the list would show without its field), scrolled up instead.
    expect(placeList(field(700), bounds, 100)).toEqual({ side: 'below', maxHeight: 100, scroll: 144 })
    // Scrolled off the top: scrolled back down to 8px under the edge.
    expect(placeList({ top: 50, bottom: 82 }, bounds, 100)).toEqual({ side: 'below', maxHeight: 240, scroll: -58 })
  })

  it('never offers less than a usable list, even with no room at all', () => {
    const p = placeList({ top: 100, bottom: 132 }, { top: 100, bottom: 140 }, 300)
    expect(p.side).toBe('below')
    expect(p.scroll).toBe(0)
    expect(p.maxHeight).toBe(96)
  })
})
