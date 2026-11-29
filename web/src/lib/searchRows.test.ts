import { describe, expect, it } from 'vitest'
import type { DriveNode, SearchHit } from '../api/types'
import { buildRows, nameClass, normName, pathLabel, type LocalNode, type NodeRow, type RowsIn } from './searchRows'

function node(id: string, name: string, kind: 'file' | 'folder' = 'file'): DriveNode {
  return { id, name, kind, parent_id: 'p', size: 1, mime: '', restricted: false, created_at: '', updated_at: '', created_by: null, current_version: null, role: 'viewer', can: { read: true, upload: false, write: false, delete: false, share: false, manage: false }, uri: '', thumbnail: false, indexed: 'none', trashed_at: null }
}
const hit = (n: DriveNode, name_match?: SearchHit['name_match'], text = ''): SearchHit => ({
  node: n,
  score: 1,
  match: 'keyword',
  name_match,
  snippets: text ? [{ text, locator: null }] : [],
  path: [{ id: 'r', name: 'Drive' }, { id: 'p', name: 'Projects' }],
})
const local = (n: DriveNode, frecency = 1): LocalNode => ({ ...n, path: [{ id: 'r', name: 'Drive' }], frecency })
const base: RowsIn = { q: '', names: null, fresh: true, content: null, visits: [], pins: [], searches: [] }
const names = (rows: ReturnType<typeof buildRows>['rows']) => rows.map((r) => (r.kind === 'node' ? `${r.section}:${r.node.name}` : r.kind))

describe('names as the server compares them', () => {
  it('folds case, accents, punctuation and a file extension', () => {
    expect(normName('Café Mjölnir', 'folder')).toBe('cafe mjolnir')
    expect(normName('floor-atlas.pdf', 'file')).toBe('floor atlas')
    expect(normName('report.v2', 'folder')).toBe('report v2')
    expect(normName('Søren_Ølund', 'folder')).toBe('soren olund')
  })
  it('classes: exact, prefix, every word in any order, contains', () => {
    expect(nameClass('avengers tower', 'Avengers Tower', 'folder')).toBe(5)
    expect(nameClass('890 fif', '890 Fifth Avenue', 'folder')).toBe(4)
    expect(nameClass('fifth 890', '890 Fifth Avenue', 'folder')).toBe(3)
    expect(nameClass('tower', 'Watchtower', 'folder')).toBe(2)
    expect(nameClass('cafe', 'Café', 'folder')).toBe(5)
    expect(nameClass('fire safety', 'Report.pdf', 'file')).toBe(0)
  })
  it('paths read as breadcrumbs, the last few when long', () => {
    expect(pathLabel([{ id: 'r', name: 'Drive' }, { id: 'a', name: 'Projects' }])).toBe('Drive › Projects')
    expect(pathLabel([{ id: 'r', name: 'Drive' }, { id: null, name: '…' }, { id: 'b', name: 'B' }, { id: 'c', name: 'C' }])).toBe('… › … › B › C')
  })
})

describe('buildRows', () => {
  it('before typing: recently opened, then recent searches; nothing pre-selected', () => {
    const r = buildRows({ ...base, visits: [local(node('v', 'Avengers Tower', 'folder'))], searches: ['fire report'] })
    expect(names(r.rows)).toEqual(['recent:Avengers Tower', 'query'])
    expect(r.preselect).toBe(-1)
  })

  it('groups folders, files, inside files, then search everything; contents never repeat a name row', () => {
    const tower = node('t', 'Avengers Tower', 'folder')
    const manifest = node('m', 'project.manifest.json')
    const r = buildRows({
      ...base,
      q: 'avengers tower',
      names: [hit(manifest, 'contains'), hit(tower, 'exact')],
      content: [hit(manifest, undefined, 'Avengers Tower project'), hit(node('n', 'notes.md'), undefined, 'the Avengers Tower')],
    })
    expect(names(r.rows)).toEqual(['folders:Avengers Tower', 'files:project.manifest.json', 'content:notes.md', 'all'])
    expect((r.rows[2] as NodeRow).snippet?.text).toBe('the Avengers Tower')
    expect((r.rows[0] as NodeRow).path.map((s) => s.name)).toEqual(['Drive', 'Projects'])
  })

  it('pre-selects an exact, prefix or every-word name, folders first on a tie', () => {
    const r = buildRows({ ...base, q: 'avengers', names: [hit(node('f', 'Avengers.pdf'), 'exact'), hit(node('d', 'Avengers', 'folder'), 'exact')] })
    expect(r.preselect).toBe(0)
    expect((r.rows[0] as NodeRow).node.id).toBe('d')
    const exactFile = buildRows({ ...base, q: 'floor atlas', names: [hit(node('d', 'Floor atlas review', 'folder'), 'prefix'), hit(node('f', 'floor-atlas.pdf'), 'exact')] })
    expect(names(exactFile.rows)[exactFile.preselect]).toBe('files:floor-atlas.pdf')
  })

  it('pre-selects nothing for a contains or content-only match: Enter searches everything', () => {
    expect(buildRows({ ...base, q: 'tower', names: [hit(node('w', 'Watchtower', 'folder'), 'contains')] }).preselect).toBe(-1)
    expect(buildRows({ ...base, q: 'fire safety', names: [], content: [hit(node('r', 'Report.pdf'), undefined, 'fire safety')] }).preselect).toBe(-1)
  })

  it('never pre-selects from an answer to an earlier query', () => {
    const r = buildRows({ ...base, q: 'avengers', fresh: false, names: [hit(node('d', 'Avengers', 'folder'), 'exact')] })
    expect(r.rows[0]!.kind).toBe('node')
    expect(r.preselect).toBe(-1)
  })

  it('a pinned folder that holds the words is pre-selected and leads its class', () => {
    const a = node('a', 'Tower A', 'folder')
    const b = node('b', 'Tower B', 'folder')
    const r = buildRows({ ...base, q: 'tower', names: [hit(a, 'prefix'), hit(b, 'prefix')], pins: [local(b)] })
    expect(names(r.rows).slice(0, 2)).toEqual(['folders:Tower B', 'folders:Tower A'])
    expect((r.rows[0] as NodeRow).pinned).toBe(true)
    expect(r.preselect).toBe(0)
  })

  it('your own opened and pinned items that match by name show at once, before the server answers', () => {
    const r = buildRows({ ...base, q: 'aven', fresh: false, names: null, visits: [local(node('v', 'Avengers Tower', 'folder'))], pins: [local(node('x', 'Baxter', 'folder'))] })
    expect(names(r.rows)).toEqual(['folders:Avengers Tower', 'all'])
    expect((r.rows[0] as NodeRow).recent).toBe(true)
    expect(r.preselect).toBe(0) // a prefix of your own item: safe to open at once
  })

  it('a better name beats a more-opened one; among equals the more-opened leads', () => {
    const p = node('p', 'Tower', 'folder')
    const q = node('q', 'Tower', 'folder')
    const r = buildRows({ ...base, q: 'tower', names: [hit(p, 'exact'), hit(q, 'exact'), hit(node('z', 'Towers', 'folder'), 'prefix')], visits: [local(node('z', 'Towers', 'folder'), 9), local(q, 3)] })
    expect(r.rows.slice(0, 3).map((x) => (x as NodeRow).node.id)).toEqual(['q', 'p', 'z'])
  })

  it('caps each group', () => {
    const many = Array.from({ length: 9 }, (_, i) => hit(node(`f${i}`, `Plan ${i}`, 'folder'), 'prefix'))
    const r = buildRows({ ...base, q: 'plan', names: many })
    expect(r.rows.filter((x) => x.kind === 'node')).toHaveLength(5)
  })
})
