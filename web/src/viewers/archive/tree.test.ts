import { describe, expect, it, vi } from 'vitest'
import { buildTree, initialExpanded, MAX_DEPTH, visibleRows } from './tree'
import { buildZip, memoryReader, type FixtureEntry } from './testZip'
import { readZipIndex } from './zip'

// Archives of 100,000 entries are built in memory: give them room on a busy machine.
vi.setConfig({ testTimeout: 30_000 })

async function treeOf(entries: FixtureEntry[]) {
  return buildTree((await readZipIndex(memoryReader(buildZip(entries)))).entries)
}
const names = (rows: { node: { name: string; depth: number } }[]) => rows.map((r) => `${'  '.repeat(r.node.depth)}${r.node.name}`)

describe('the archive as a tree', () => {
  it('makes up folders from paths, sorts folders first then names naturally, and totals sizes', async () => {
    const t = await treeOf([
      { name: 'b/file10.txt', data: '1234567890' },
      { name: 'b/file2.txt', data: '12' },
      { name: 'a.txt', data: 'a' },
      { name: 'b/c/', data: '' },
      { name: 'B.md', data: 'bb' },
    ])
    expect(t.files).toBe(4)
    expect(t.folders).toBe(2)
    const all = new Set(t.nodes.filter((n) => n.isDir).map((n) => n.id))
    expect(names(visibleRows(t, all, ''))).toEqual(['b', '  c', '  file2.txt', '  file10.txt', 'a.txt', 'B.md'])
    const b = t.root.children[0]!
    expect([b.size, b.files]).toEqual([12, 2])
    expect(t.root.size).toBe(15)
  })

  it('shows only open folders’ contents; a lone top folder starts open', async () => {
    const t = await treeOf([{ name: 'project/a.txt', data: 'a' }, { name: 'project/sub/b.txt', data: 'b' }])
    const open = initialExpanded(t)
    expect(names(visibleRows(t, open, ''))).toEqual(['project', '  sub', '  a.txt'])
    expect(names(visibleRows(t, new Set(), ''))).toEqual(['project'])
  })

  it('filters by path, keeping the matches’ folders open', async () => {
    const t = await treeOf([{ name: 'docs/readme.md', data: '1' }, { name: 'docs/img/logo.png', data: '2' }, { name: 'src/main.go', data: '3' }])
    expect(names(visibleRows(t, new Set(), 'LOGO'))).toEqual(['docs', '  img', '    logo.png'])
    expect(names(visibleRows(t, new Set(), 'docs'))).toEqual(['docs', '  img', '    logo.png', '  readme.md'])
    expect(visibleRows(t, new Set(), 'nothing-matches')).toEqual([])
  })

  it('keeps duplicates as separate rows and flags them up the tree', async () => {
    const t = await treeOf([{ name: 'x/a.txt', data: '1' }, { name: 'x/a.txt', data: '2' }])
    const x = t.root.children[0]!
    expect(x.children.map((c) => c.name)).toEqual(['a.txt', 'a.txt'])
    expect(x.flagged).toBe(true)
  })

  it('shows hostile names safely and caps absurd depth', async () => {
    const deep = Array.from({ length: 500 }, () => 'd').join('/') + '/f.txt'
    const t = await treeOf([{ name: `bell${String.fromCharCode(7)}.txt`, data: '1' }, { name: deep, data: '2' }, { name: '../../up.txt', data: '3' }])
    expect(t.nodes.some((n) => n.name.includes(String.fromCharCode(7)))).toBe(false)
    expect(Math.max(...t.nodes.map((n) => n.depth))).toBeLessThan(MAX_DEPTH)
    expect(t.root.children.find((n) => n.name === '..')?.flagged).toBe(true)
  })

  it('100,000 entries: builds and lays out rows quickly', async () => {
    const z = await readZipIndex(memoryReader(buildZip(Array.from({ length: 100_000 }, (_, i) => ({ name: `d${i % 100}/f${i}.txt` })), { zip64: true })))
    const t0 = performance.now()
    const t = buildTree(z.entries)
    const all = new Set(t.nodes.filter((n) => n.isDir).map((n) => n.id))
    expect(visibleRows(t, all, '')).toHaveLength(100_100)
    expect(visibleRows(t, all, 'f9999').length).toBeGreaterThan(0)
    expect(performance.now() - t0).toBeLessThan(5000)
  })
})
