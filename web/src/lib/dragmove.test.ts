import { describe, expect, it, vi } from 'vitest'
import type { DriveNode } from '../api/types'
import { NODE_DRAG_TYPE, beginNodeDrag, dragSet, dropEffectFor, dropMode, endNodeDrag, isNodeDrag, judgeDrop, judgeNodeDrop, judgeShortcutDrop, nodeDrag } from './dragmove'
import { emptySelection, selectAll } from './selection'

function node(id: string, over: Partial<DriveNode> = {}): DriveNode {
  return {
    id,
    parent_id: 'here',
    kind: 'folder',
    name: id.toUpperCase(),
    size: 0,
    mime: '',
    restricted: false,
    created_at: '',
    updated_at: '',
    created_by: null,
    current_version: null,
    role: 'editor',
    can: { read: true, upload: true, write: true, delete: true, share: false, manage: false },
    uri: '',
    thumbnail: false,
    indexed: 'none',
    trashed_at: null,
    ...over,
  }
}

const a = node('a')
const b = node('b')
const c = node('c')

function fakeTransfer(types: string[] = []) {
  const data = new Map<string, string>()
  return {
    types,
    effectAllowed: 'all',
    setData: (t: string, v: string) => data.set(t, v),
    getData: (t: string) => data.get(t) ?? '',
    setDragImage: vi.fn(),
    data,
  } as unknown as DataTransfer & { data: Map<string, string>; setDragImage: ReturnType<typeof vi.fn> }
}

describe('dragSet', () => {
  it('drags the whole selection when the item is in it, in list order', () => {
    const s = selectAll(['c', 'a'])
    expect(dragSet(s, [a, b, c], 'c').map((n) => n.id)).toEqual(['a', 'c'])
  })
  it('drags just the item when it isn’t selected', () => {
    expect(dragSet(selectAll(['a']), [a, b, c], 'b').map((n) => n.id)).toEqual(['b'])
    expect(dragSet(emptySelection, [a, b], 'zz')).toEqual([])
  })
})

describe('judgeDrop', () => {
  it('accepts a move into a writable folder', () => {
    // The label also teaches the Alt modifier (jsdom isn't a Mac, so "Alt").
    expect(judgeDrop([a], { id: 'b', name: 'B', can: { upload: true } })).toEqual({ ok: true, label: 'Move “A” to B (hold Alt for a shortcut)' })
    expect(judgeDrop([a, c], { id: 'b', name: 'B' })).toEqual({ ok: true, label: 'Move 2 items to B (hold Alt for a shortcut)' })
  })

  it('refuses a folder onto itself or into its own descendants', () => {
    expect(judgeDrop([a, b], { id: 'a', name: 'A' })).toMatchObject({ ok: false, reason: 'Can’t move a folder into itself' })
    expect(judgeDrop([a], { id: 'deep', name: 'Deep', ancestors: ['root', 'here', 'a', 'x'] })).toMatchObject({ ok: false, reason: expect.stringContaining('inside it') })
  })

  it('refuses without delete on the items or upload on the target', () => {
    const locked = node('l', { can: { ...a.can, delete: false } })
    expect(judgeDrop([locked], { id: 'b', name: 'B' })).toMatchObject({ ok: false, reason: 'You can’t move “L”' })
    expect(judgeDrop([a, locked], { id: 'b', name: 'B' })).toMatchObject({ ok: false, reason: 'You can’t move some of these items' })
    expect(judgeDrop([a], { id: 'b', name: 'B', can: { upload: false } })).toMatchObject({ ok: false, reason: 'You can’t add to B' })
  })

  it('treats a drop where everything already is as a no-op', () => {
    expect(judgeDrop([a, b], { id: 'here', name: 'Here' })).toMatchObject({ ok: false, reason: 'Already in Here' })
  })
})

describe('Alt-drag makes shortcuts', () => {
  it('reads the mode from Alt on each event', () => {
    expect(dropMode({ altKey: false })).toBe('move')
    expect(dropMode({ altKey: true })).toBe('shortcut')
  })

  it('picks the drop effect (cursor) from mode and verdict', () => {
    expect(dropEffectFor('move', { ok: true, label: '' })).toBe('move')
    expect(dropEffectFor('shortcut', { ok: true, label: '' })).toBe('link')
    expect(dropEffectFor('shortcut', { ok: false, reason: '' })).toBe('none')
    expect(dropEffectFor('move', { ok: false, reason: '' })).toBe('none')
  })

  it('labels the shortcut drop live, singular and plural', () => {
    expect(judgeShortcutDrop([a], { id: 'b', name: 'B', can: { upload: true } })).toEqual({ ok: true, label: 'Create shortcut in B' })
    expect(judgeShortcutDrop([a, c], { id: 'b', name: 'B' })).toEqual({ ok: true, label: 'Create 2 shortcuts in B' })
  })

  it('allows what a move refuses: the items’ own folder, items without delete, a folder’s own subfolders', () => {
    const locked = node('l', { can: { ...a.can, delete: false } })
    expect(judgeDrop([a, b], { id: 'here', name: 'Here' }).ok).toBe(false)
    expect(judgeShortcutDrop([a, b], { id: 'here', name: 'Here' }).ok).toBe(true)
    expect(judgeShortcutDrop([locked], { id: 'b', name: 'B' }).ok).toBe(true)
    expect(judgeShortcutDrop([a], { id: 'deep', name: 'Deep', ancestors: ['here', 'a'] }).ok).toBe(true)
  })

  it('needs upload on the destination, refuses broken shortcuts and a folder onto itself', () => {
    expect(judgeShortcutDrop([a], { id: 'b', name: 'B', can: { upload: false } })).toMatchObject({ ok: false, reason: 'You can’t add to B' })
    const broken = node('s', { kind: 'shortcut', target: null })
    expect(judgeShortcutDrop([broken], { id: 'b', name: 'B' })).toMatchObject({ ok: false, reason: expect.stringContaining('unavailable') })
    expect(judgeShortcutDrop([a, b], { id: 'a', name: 'A' })).toMatchObject({ ok: false, reason: expect.stringContaining('inside itself') })
    expect(judgeShortcutDrop([], { id: 'b', name: 'B' }).ok).toBe(false)
  })

  it('judgeNodeDrop dispatches on the mode', () => {
    const t = { id: 'here', name: 'Here' }
    expect(judgeNodeDrop([a], t, 'move')).toEqual(judgeDrop([a], t))
    expect(judgeNodeDrop([a], t, 'shortcut')).toEqual(judgeShortcutDrop([a], t))
  })
})

describe('internal drag', () => {
  it('uses its own type, never Files, and tracks the dragged items', () => {
    const dt = fakeTransfer()
    const seen: number[] = []
    const off = nodeDrag.subscribe(() => seen.push(nodeDrag.get()?.length ?? 0))
    beginNodeDrag(dt, [a, b])
    expect(JSON.parse(dt.data.get(NODE_DRAG_TYPE)!)).toEqual(['a', 'b'])
    expect([...dt.data.keys()]).not.toContain('Files')
    // Move, or link when Alt makes it a shortcut.
    expect(dt.effectAllowed).toBe('all')
    expect(dt.setDragImage).toHaveBeenCalled()
    expect((dt.setDragImage.mock.calls[0]![0] as HTMLElement).textContent).toBe('2 items')
    expect(nodeDrag.get()).toHaveLength(2)
    endNodeDrag()
    expect(nodeDrag.get()).toBeNull()
    expect(seen).toEqual([2, 0])
    off()
  })

  it('tells internal drags apart from OS file drags', () => {
    expect(isNodeDrag({ dataTransfer: fakeTransfer([NODE_DRAG_TYPE, 'text/plain']) })).toBe(true)
    expect(isNodeDrag({ dataTransfer: fakeTransfer(['Files']) })).toBe(false)
    expect(isNodeDrag({ dataTransfer: null })).toBe(false)
  })
})
