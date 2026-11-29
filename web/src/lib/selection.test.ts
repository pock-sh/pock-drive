import { describe, expect, it } from 'vitest'
import { clearSelection, clickSelect, emptySelection, moveFocus, reconcile, selectAll, selectedInOrder, type Selection } from './selection'

const ids = ['a', 'b', 'c', 'd', 'e', 'f']
const sel = (s: Selection) => [...s.selected].sort()

describe('selection model', () => {
  it('plain click selects one and sets the anchor', () => {
    const s = clickSelect(emptySelection, ids, 'c')
    expect(sel(s)).toEqual(['c'])
    expect(s.anchor).toBe('c')
    expect(s.focus).toBe('c')
  })

  it('shift-click selects a range from the anchor, both directions', () => {
    let s = clickSelect(emptySelection, ids, 'b')
    s = clickSelect(s, ids, 'e', { shift: true })
    expect(sel(s)).toEqual(['b', 'c', 'd', 'e'])
    expect(s.anchor).toBe('b')
    // shrinking/reversing keeps the same anchor
    s = clickSelect(s, ids, 'a', { shift: true })
    expect(sel(s)).toEqual(['a', 'b'])
  })

  it('cmd-click toggles and moves the anchor; cmd+shift adds a range', () => {
    let s = clickSelect(emptySelection, ids, 'a')
    s = clickSelect(s, ids, 'c', { toggle: true })
    expect(sel(s)).toEqual(['a', 'c'])
    s = clickSelect(s, ids, 'a', { toggle: true })
    expect(sel(s)).toEqual(['c'])
    s = clickSelect(s, ids, 'e', { toggle: true })
    s = clickSelect(s, ids, 'f', { shift: true, toggle: true })
    expect(sel(s)).toEqual(['c', 'e', 'f'])
  })

  it('shift-click with no anchor selects just that item', () => {
    const s = clickSelect(emptySelection, ids, 'd', { shift: true })
    expect(sel(s)).toEqual(['d'])
  })

  it('arrow keys move focus and replace the selection', () => {
    let s = moveFocus(emptySelection, ids, 1)
    expect(s.focus).toBe('a')
    s = moveFocus(s, ids, 1)
    s = moveFocus(s, ids, 1)
    expect(sel(s)).toEqual(['c'])
    s = moveFocus(s, ids, 10)
    expect(s.focus).toBe('f')
    s = moveFocus(s, ids, -100)
    expect(s.focus).toBe('a')
  })

  it('up from nothing starts at the end', () => {
    expect(moveFocus(emptySelection, ids, -1).focus).toBe('f')
  })

  it('shift+arrows extend from the anchor and can cross it', () => {
    let s = clickSelect(emptySelection, ids, 'c')
    s = moveFocus(s, ids, 1, { shift: true })
    s = moveFocus(s, ids, 1, { shift: true })
    expect(sel(s)).toEqual(['c', 'd', 'e'])
    s = moveFocus(s, ids, -3, { shift: true })
    expect(sel(s)).toEqual(['b', 'c'])
    expect(s.anchor).toBe('c')
  })

  it('shift+End/Home select to the edges', () => {
    let s = clickSelect(emptySelection, ids, 'c')
    s = moveFocus(s, ids, 0, { shift: true, to: 'end' })
    expect(sel(s)).toEqual(['c', 'd', 'e', 'f'])
    s = moveFocus(s, ids, 0, { shift: true, to: 'start' })
    expect(sel(s)).toEqual(['a', 'b', 'c'])
  })

  it('grid navigation moves by a row of columns', () => {
    let s = clickSelect(emptySelection, ids, 'a')
    s = moveFocus(s, ids, 3)
    expect(s.focus).toBe('d')
  })

  it('cmd+arrow moves focus without changing the selection', () => {
    let s = clickSelect(emptySelection, ids, 'a')
    s = moveFocus(s, ids, 2, { toggle: true })
    expect(s.focus).toBe('c')
    expect(sel(s)).toEqual(['a'])
  })

  it('select all, clear, ordered output', () => {
    const s = selectAll(ids)
    expect(s.selected.size).toBe(6)
    expect(selectedInOrder(clickSelect(clickSelect(emptySelection, ids, 'e'), ids, 'b', { toggle: true }), ids)).toEqual(['b', 'e'])
    expect(clearSelection(s).selected.size).toBe(0)
  })

  it('reconcile drops vanished ids and returns the same object when nothing changed', () => {
    const s = clickSelect(clickSelect(emptySelection, ids, 'b'), ids, 'd', { shift: true })
    expect(reconcile(s, ids)).toBe(s)
    const r = reconcile(s, ['a', 'b', 'd'])
    expect(sel(r)).toEqual(['b', 'd'])
    expect(r.anchor).toBe('b')
    expect(r.focus).toBe('d')
    const gone = reconcile(s, ['a'])
    expect(gone.focus).toBeNull()
  })
})
