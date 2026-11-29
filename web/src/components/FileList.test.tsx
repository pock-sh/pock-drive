import { beforeAll, describe, expect, it, vi } from 'vitest'
import { fireEvent, render, screen, within } from '@testing-library/react'
import { useState } from 'react'
import type { DriveNode, Tag } from '../api/types'
import { emptySelection, type Selection } from '../lib/selection'
import { FileList } from './FileList'
import { ColumnPicker, useTagLayout } from './TagColumns'

beforeAll(() => {
  // jsdom has no layout; give the scroller a size so the virtualizer renders rows.
  Object.defineProperty(HTMLElement.prototype, 'offsetHeight', { configurable: true, get: () => 600 })
  Object.defineProperty(HTMLElement.prototype, 'offsetWidth', { configurable: true, get: () => 900 })
  Object.defineProperty(HTMLElement.prototype, 'clientHeight', { configurable: true, get: () => 600 })
  Object.defineProperty(HTMLElement.prototype, 'clientWidth', { configurable: true, get: () => 900 })
})

function node(i: number, kind: 'file' | 'folder' = 'file'): DriveNode {
  return {
    id: `n${i}`,
    parent_id: 'root',
    kind,
    name: kind === 'folder' ? `Folder ${i}` : `File ${i}.pdf`,
    size: 1000 * i,
    mime: kind === 'folder' ? '' : 'application/pdf',
    restricted: false,
    created_at: '2026-10-01T00:00:00Z',
    updated_at: '2026-10-20T00:00:00Z',
    created_by: { id: 'u', name: 'Ada' },
    current_version: null,
    role: 'editor',
    can: { read: true, upload: true, write: true, delete: true, share: false, manage: false },
    uri: `https://drive.pock.test/n/n${i}`,
    thumbnail: false,
    indexed: 'text',
    trashed_at: null,
  }
}

function Harness({
  nodes,
  onOpen = () => {},
  onKey,
  view = 'list',
  canDrag,
}: {
  nodes: DriveNode[]
  onOpen?: (n: DriveNode) => void
  onKey?: (k: string) => void
  view?: 'list' | 'grid'
  canDrag?: boolean
}) {
  const [sel, setSel] = useState<Selection>(emptySelection)
  return (
    <>
      <FileList
        nodes={nodes}
        view={view}
        canDrag={canDrag}
        selection={sel}
        onSelectionChange={setSel}
        columns={['modified', 'size']}
        onOpen={onOpen}
        onContextMenu={() => {}}
        onKey={(e) => onKey?.(e.key)}
        label="Folder contents"
      />
      <output data-testid="sel">{[...sel.selected].sort().join(',')}</output>
    </>
  )
}

const selected = () => screen.getByTestId('sel').textContent

describe('FileList', () => {
  it('exposes a multiselectable grid with a header row', () => {
    render(<Harness nodes={[node(1, 'folder'), node(2), node(3)]} />)
    const grid = screen.getByRole('grid', { name: 'Folder contents' })
    expect(grid.getAttribute('aria-multiselectable')).toBe('true')
    expect(grid.getAttribute('aria-rowcount')).toBe('4')
    expect(screen.getAllByRole('columnheader').map((h) => h.textContent)).toEqual(['Name', 'Modified', 'Size'])
    expect(screen.getByText('Folder 1')).toBeTruthy()
  })

  it('moves and extends the selection with arrows and shift, selects all, clears', () => {
    const nodes = Array.from({ length: 6 }, (_, i) => node(i))
    render(<Harness nodes={nodes} />)
    const grid = screen.getByRole('grid')
    grid.focus()
    fireEvent.keyDown(grid, { key: 'ArrowDown' })
    expect(selected()).toBe('n0')
    fireEvent.keyDown(grid, { key: 'ArrowDown', shiftKey: true })
    fireEvent.keyDown(grid, { key: 'ArrowDown', shiftKey: true })
    expect(selected()).toBe('n0,n1,n2')
    expect(grid.getAttribute('aria-activedescendant')).toBe('row-n2')
    fireEvent.keyDown(grid, { key: 'a', ctrlKey: true, metaKey: true })
    expect(selected()).toBe('n0,n1,n2,n3,n4,n5')
    fireEvent.keyDown(grid, { key: 'Escape' })
    expect(selected()).toBe('')
  })

  it('supports click, shift-click ranges and marks rows aria-selected', () => {
    render(<Harness nodes={Array.from({ length: 5 }, (_, i) => node(i))} />)
    fireEvent.click(screen.getByText('File 1.pdf'))
    fireEvent.click(screen.getByText('File 3.pdf'), { shiftKey: true })
    expect(selected()).toBe('n1,n2,n3')
    const row = document.getElementById('row-n2')!
    expect(row.getAttribute('aria-selected')).toBe('true')
  })

  it('opens on double-click and passes other keys up', () => {
    const onOpen = vi.fn()
    const onKey = vi.fn()
    render(<Harness nodes={[node(1)]} onOpen={onOpen} onKey={onKey} />)
    fireEvent.doubleClick(screen.getByText('File 1.pdf'))
    expect(onOpen).toHaveBeenCalledWith(expect.objectContaining({ id: 'n1' }))
    const grid = screen.getByRole('grid')
    fireEvent.keyDown(grid, { key: 'F2' })
    fireEvent.keyDown(grid, { key: 'Delete' })
    expect(onKey.mock.calls.map((c) => c[0])).toEqual(['F2', 'Delete'])
  })

  it('virtualizes: 10k items render only a window of rows', () => {
    const nodes = Array.from({ length: 10_000 }, (_, i) => node(i))
    render(<Harness nodes={nodes} />)
    const rows = document.querySelectorAll('.fl-row')
    expect(rows.length).toBeGreaterThan(5)
    expect(rows.length).toBeLessThan(100)
    expect(screen.getByRole('grid').getAttribute('aria-rowcount')).toBe('10001')
  })
})

// jsdom has no layout: the scroller sits at (0,0), 900×600, unscrolled, so
// content coordinates equal client coordinates. List rows start below the
// 32px header: row i spans y 32+40i .. 72+40i.
describe('FileList marquee', () => {
  const press = (el: Element, x: number, y: number, init: object = {}) => fireEvent.pointerDown(el, { button: 0, pointerType: 'mouse', clientX: x, clientY: y, ...init })
  const moveTo = (x: number, y: number) => fireEvent.pointerMove(window, { clientX: x, clientY: y })
  const release = () => fireEvent.pointerUp(window)

  it('rubber-bands rows from empty space, and the closing click doesn’t clear it', () => {
    render(<Harness nodes={Array.from({ length: 8 }, (_, i) => node(i))} />)
    const body = document.querySelector('.fl-body')!
    press(body, 50, 40)
    moveTo(52, 41) // under the threshold: still a click
    expect(document.querySelector('.marquee')).toBeNull()
    moveTo(400, 130)
    expect(document.querySelector('.marquee')).toBeTruthy()
    expect(selected()).toBe('n0,n1,n2')
    moveTo(400, 75) // shrinking drops rows again
    expect(selected()).toBe('n0,n1')
    release()
    fireEvent.click(body)
    expect(selected()).toBe('n0,n1')
    expect(document.querySelector('.marquee')).toBeNull()
    // A plain click on empty space still clears.
    fireEvent.click(body)
    expect(selected()).toBe('')
  })

  it('adds to the selection with shift, and Esc restores what was there', () => {
    render(<Harness nodes={Array.from({ length: 8 }, (_, i) => node(i))} />)
    fireEvent.click(screen.getByText('File 6.pdf'))
    const body = document.querySelector('.fl-body')!
    press(body, 50, 40, { shiftKey: true })
    moveTo(400, 90)
    expect(selected()).toBe('n0,n1,n6')
    fireEvent.keyDown(window, { key: 'Escape' })
    expect(selected()).toBe('n6')
    expect(document.querySelector('.marquee')).toBeNull()
  })

  it('doesn’t start on a row, a button or with a non-primary button', () => {
    render(<Harness nodes={Array.from({ length: 4 }, (_, i) => node(i))} />)
    press(screen.getByText('File 1.pdf'), 50, 80)
    moveTo(400, 200)
    expect(document.querySelector('.marquee')).toBeNull()
    release()
    press(screen.getByRole('columnheader', { name: 'Name' }), 50, 10)
    moveTo(400, 200)
    expect(document.querySelector('.marquee')).toBeNull()
    release()
    press(document.querySelector('.fl-body')!, 50, 40, { button: 2 })
    moveTo(400, 200)
    expect(document.querySelector('.marquee')).toBeNull()
  })

  it('selects grid tiles by column', () => {
    // 900 wide: 4 columns of (900 - 40 - 42) / 4 = 204.5px tiles, rows from y 16
    render(<Harness view="grid" nodes={Array.from({ length: 8 }, (_, i) => node(i))} />)
    const body = document.querySelector('.fl-body')!
    press(body, 30, 10)
    moveTo(60, 300) // first column, both rows
    expect(selected()).toBe('n0,n4')
  })
})

describe('FileList drag to move', () => {
  it('picks up an unselected row (selecting it) under the internal type', () => {
    render(<Harness canDrag nodes={[node(1, 'folder'), node(2), node(3)]} />)
    const row = document.getElementById('row-n2')!
    expect(row.getAttribute('draggable')).toBe('true')
    // Folders are hoverable move targets even without upload rights.
    expect(document.getElementById('row-n1')!.dataset.dropFolder).toBe('n1')
    const data = new Map<string, string>()
    const dataTransfer = { setData: (t: string, v: string) => data.set(t, v), setDragImage: () => {}, effectAllowed: 'all', types: [] }
    fireEvent.dragStart(row, { dataTransfer })
    expect(selected()).toBe('n2')
    expect(JSON.parse(data.get('application/x-pock-nodes')!)).toEqual(['n2'])
    fireEvent.dragEnd(row)
  })

  it('isn’t draggable when moving is off (trash)', () => {
    render(<Harness nodes={[node(1)]} />)
    expect(document.getElementById('row-n1')!.getAttribute('draggable')).toBeNull()
  })
})

describe('Folder preview mosaic', () => {
  const folderWith = (n: number): DriveNode => ({ ...node(9, 'folder'), preview: Array.from({ length: n }, (_, i) => ({ id: `f${i}`, version_id: `v${i}` })) })

  it('lays out 1–4 thumbnails, each at its version', () => {
    for (const n of [1, 2, 3, 4]) {
      const { unmount } = render(<Harness view="grid" nodes={[folderWith(n)]} />)
      const m = document.querySelector('.mosaic')!
      expect(m.className).toContain(`mosaic-${n}`)
      const imgs = m.querySelectorAll('img')
      expect(imgs).toHaveLength(n)
      expect(imgs[0]!.getAttribute('src')).toBe('/api/v1/nodes/f0/thumbnail?v=v0')
      unmount()
    }
  })

  it('falls back to the folder icon with no preview, or when every thumbnail fails', () => {
    const { unmount } = render(<Harness view="grid" nodes={[{ ...node(9, 'folder'), preview: [] }]} />)
    expect(document.querySelector('.mosaic')).toBeNull()
    expect(document.querySelector('.card-media .fi-folder')).toBeTruthy()
    unmount()
    render(<Harness view="grid" nodes={[folderWith(2)]} />)
    const imgs = document.querySelectorAll('.mosaic img')
    fireEvent.error(imgs[0]!)
    expect(document.querySelector('.mosaic')!.className).toContain('mosaic-1')
    fireEvent.error(document.querySelector('.mosaic img')!)
    expect(document.querySelector('.mosaic')).toBeNull()
  })

  describe('shortcuts', () => {
    const target = { ...node(7), name: 'Plan.pdf', size: 2048 }
    const folderTarget = { ...node(8, 'folder'), name: 'Drawings', cover_id: 'cov1' }
    const sc = (id: string, t: DriveNode | null, name = t?.name ?? 'Gone.pdf'): DriveNode => ({ ...node(0), id, kind: 'shortcut', name, mime: '', size: 0, target: t, target_id: t?.id ?? null })

    it('show a working shortcut with its original’s icon, size and an arrow badge', () => {
      const { container } = render(<Harness nodes={[sc('s1', target)]} />)
      const row = container.querySelector('#row-s1')!
      expect(row.classList.contains('is-broken')).toBe(false)
      expect(row.getAttribute('title')).toBeNull()
      expect(row.querySelector('.fi-pdf')).toBeTruthy()
      expect(row.querySelector('.sc-badge:not(.is-broken)')).toBeTruthy()
      expect(row.textContent).toContain('2 KB')
      expect(row.textContent).toContain(', shortcut')
      // Not a drop target, even though it may point at a folder.
      expect(row.getAttribute('data-drop-folder')).toBeNull()
    })

    it('dim a broken shortcut, badge it and explain in a tooltip', () => {
      const { container } = render(<Harness nodes={[sc('s2', null)]} />)
      const row = container.querySelector('#row-s2')!
      expect(row.classList.contains('is-broken')).toBe(true)
      expect(row.getAttribute('title')).toBe('Original is unavailable')
      expect(row.querySelector('.sc-badge.is-broken')).toBeTruthy()
      expect(row.querySelector('.fl-size')!.textContent).toBe('—')
      expect(row.textContent).toContain('original is unavailable')
    })

    it('grid: a folder shortcut shows the original’s cover; a broken one says so', () => {
      const { container } = render(<Harness view="grid" nodes={[sc('s3', folderTarget), sc('s4', null)]} />)
      const good = container.querySelector('#row-s3')!
      expect(good.querySelector('.card-media.has-cover img')!.getAttribute('src')).toBe('/api/v1/nodes/n8/cover?c=cov1')
      expect(good.querySelector('.card-meta')!.textContent).toBe('Shortcut to folder')
      expect(good.getAttribute('aria-label')).toBe('Drawings, shortcut')
      const bad = container.querySelector('#row-s4')!
      expect(bad.querySelector('.card-meta')!.textContent).toBe('Original unavailable')
      expect(bad.getAttribute('aria-label')).toBe('Gone.pdf, shortcut, original is unavailable')
    })

    it('opening hands the shortcut itself to onOpen (routing resolves it)', () => {
      const onOpen = vi.fn()
      render(<Harness nodes={[sc('s1', target)]} onOpen={onOpen} />)
      fireEvent.doubleClick(screen.getByText('Plan.pdf'))
      expect(onOpen).toHaveBeenCalledWith(expect.objectContaining({ id: 's1', kind: 'shortcut' }))
    })
  })

  describe('covers', () => {
    it('grid shows the cover instead of the mosaic, and falls back when it fails', () => {
      const f = { ...node(1, 'folder'), cover_id: 'c1', preview: [{ id: 'p1', version_id: 'v1' }] } as DriveNode
      const { container } = render(<Harness view="grid" nodes={[f]} />)
      const img = container.querySelector<HTMLImageElement>('.card-media.has-cover img')!
      expect(img.getAttribute('src')).toBe('/api/v1/nodes/n1/cover?c=c1')
      fireEvent.error(img)
      expect(container.querySelector('.has-cover')).toBeNull()
      expect(container.querySelector('.mosaic')).toBeTruthy()
    })

    it('list shows a small cover in the icon slot', () => {
      const f = { ...node(1, 'folder'), cover_id: 'c1' }
      const { container } = render(<Harness nodes={[f]} />)
      expect(container.querySelector('.fl-cover img')!.getAttribute('src')).toBe('/api/v1/nodes/n1/cover?c=c1')
    })
  })
})

describe('FileList tag columns and sections', () => {
  const tag = (name: string, value: string, from?: { id?: string; name?: string }): Tag => ({
    tag: `${name}:${value}`,
    name,
    value,
    num: Number.isFinite(Number(value)) ? Number(value) : undefined,
    source: 'person',
    at: '2026-11-01T00:00:00Z',
    inherited_from: from,
  })
  const tagged = (i: number, tags: Tag[]): DriveNode => ({ ...node(i), tags })
  const nodes = [
    tagged(1, [tag('model.width', '80'), tag('status', 'draft', { id: 'p', name: 'Projects' })]),
    tagged(2, [tag('model.width', '120'), tag('status', 'done'), tag('maker', 'Vitra'), tag('maker', 'Hay'), tag('maker', 'Muuto'), { tag: 'archived', name: 'archived', source: 'person', at: '' }]),
    tagged(3, [tag('status', 'draft')]),
    node(4),
  ]

  function TagHarness({ onSort, grouped }: { onSort?: (name: string) => void; grouped?: string }) {
    const [sel, setSel] = useState<Selection>(emptySelection)
    const [cols, setCols] = useState<string[]>(['model.width', 'status', 'maker'])
    const layout = useTagLayout({ nodes, columns: cols, groupBy: grouped ?? '' })
    return (
      <FileList
        nodes={layout.nodes}
        view="list"
        selection={sel}
        onSelectionChange={setSel}
        columns={['modified']}
        tagColumns={cols}
        tagSort={onSort ? { name: null, order: 'asc', onChange: onSort } : undefined}
        columnPicker={<ColumnPicker available={layout.available} chosen={cols} onChange={setCols} />}
        groups={layout.listGroups}
        onOpen={() => {}}
        onContextMenu={() => {}}
        label="Folder contents"
      />
    )
  }

  it('shows each tag column: numbers aligned right, inherited values muted, several values as chips with +n', () => {
    render(<TagHarness />)
    expect(screen.getAllByRole('columnheader').map((h) => h.textContent)).toEqual(['Name', 'Modified', 'width', 'status', 'maker'])
    const row1 = document.getElementById('row-n1')!
    const cells = within(row1).getAllByRole('gridcell')
    expect(cells[2]!.textContent).toBe('80')
    expect(cells[2]!.className).toContain('is-num')
    expect(cells[3]!.querySelector('.tv-val.is-inherited')!.getAttribute('title')).toBe('status: draft, from Projects')
    const row2 = document.getElementById('row-n2')!
    const maker = within(row2).getAllByRole('gridcell')[4]!
    expect([...maker.querySelectorAll('.tag-val')].map((e) => e.textContent)).toEqual(['Vitra', 'Hay'])
    expect(maker.textContent).toContain('+1')
    expect(within(document.getElementById('row-n4')!).getAllByRole('gridcell')[2]!.textContent).toBe('—')
  })

  it('sorts by a tag column from its header', () => {
    const onSort = vi.fn()
    render(<TagHarness onSort={onSort} />)
    fireEvent.click(screen.getByRole('button', { name: 'Sort by model.width' }))
    expect(onSort).toHaveBeenCalledWith('model.width')
  })

  it('offers only the properties present in the listing, and adds a column when ticked', () => {
    render(<TagHarness />)
    fireEvent.click(screen.getByRole('button', { name: /^Columns/ }))
    const picker = screen.getByRole('dialog', { name: 'Tag columns' })
    // Labels (no value) make no column.
    expect(within(picker).getAllByRole('checkbox').map((c) => c.closest('label')!.getAttribute('title'))).toEqual(['maker', 'model.width', 'status'])
    fireEvent.click(within(picker).getByRole('checkbox', { name: /width/ }))
    expect(screen.getAllByRole('columnheader').map((h) => h.textContent)).toEqual(['Name', 'Modified', 'status', 'maker'])
    fireEvent.change(within(picker).getByRole('searchbox', { name: 'Find a property' }), { target: { value: 'mak' } })
    expect(within(picker).getAllByRole('checkbox')).toHaveLength(1)
    fireEvent.keyDown(within(picker).getByRole('searchbox'), { key: 'Escape' })
    fireEvent.keyDown(within(picker).getByRole('searchbox'), { key: 'Escape' })
    expect(screen.queryByRole('dialog', { name: 'Tag columns' })).toBeNull()
  })

  it('groups into sections per value with counts, “No value” last', () => {
    render(<TagHarness grouped="status" />)
    const heads = [...document.querySelectorAll('.fl-group')].map((h) => h.textContent)
    expect(heads).toEqual(['done1 item', 'draft2 items', 'No value1 item'])
    // Rows follow their sections.
    const order = [...document.querySelectorAll('.fl-row')].map((r) => r.id)
    expect(order).toEqual(['row-n2', 'row-n1', 'row-n3', 'row-n4'])
  })
})

describe('FileList frozen folders', () => {
  it('marks a frozen folder’s row with the date, and nothing else', () => {
    render(<Harness nodes={[{ ...node(1, 'folder'), frozen_at: '2026-11-12T12:00:00Z' }, node(2, 'folder'), node(3)]} />)
    expect(screen.getAllByLabelText('Frozen 12 Nov 2026')).toHaveLength(1)
    const row = screen.getByText('Folder 1').closest('[role="row"]') as HTMLElement
    expect(within(row).getByLabelText('Frozen 12 Nov 2026')).toBeTruthy()
  })
})
