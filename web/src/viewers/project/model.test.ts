import { describe, expect, it } from 'vitest'
import { avengersPage, MODEL_ID } from './fixture'
import { byAttention, MAX_ITEMS, MAX_TEXT, NotAProjectError, parseProject, schemaLevel } from './model'
import { PROJECT_SQL } from './query'

describe('parseProject', () => {
  it('reads the synthetic Avengers Tower', () => {
    const p = parseProject(avengersPage())
    expect(p.name).toBe('Avengers Tower')
    expect(p.address).toEqual(['200 Park Avenue', 'New York', 'NY', '10166', 'US'])
    expect(p.revision).toBe(2)
    // Top of the building first.
    expect(p.floors.map((f) => f.id)).toEqual(['at-l42', 'at-l41', 'at-ground'])
    expect(p.floors.find((f) => f.id === 'at-l41')?.band).toEqual({ minY: 150.9, maxY: 154.2 })
    expect(p.model).toMatchObject({ storage: 'drive', nodeId: MODEL_ID })
    expect(p.deliverables[0]?.media[0]?.reviews).toEqual([{ stage: 'firstLook', decision: null }])
    expect(p.references.map((r) => r.name)).toEqual(['Level 41 plan', 'Penthouse cutaway', 'Site survey'])
    expect([...p.deliverables].sort(byAttention).map((d) => d.id)).toEqual(['d-lab', 'd-lobby'])
  })

  it('takes an empty project (no floors, deliverables or references) as a project', () => {
    const p = parseProject({ manifest: { revision: 1, updated_at: '2026-11-01T00:00:00Z' }, project: { name: 'Avengers Tower', address: [] }, floors: [], spaces: null, deliverables: [], references: [], changes: [] })
    expect(p.floors).toEqual([])
    expect(p.spaces).toEqual([])
    expect(p.model).toBeNull()
    expect(p.name).toBe('Avengers Tower')
  })

  it('is not a project when the answer is not an object', () => {
    expect(() => parseProject(null)).toThrow(NotAProjectError)
    expect(() => parseProject('not json')).toThrow(NotAProjectError)
    expect(() => parseProject([1, 2])).toThrow(NotAProjectError)
  })

  it('treats every value as untrusted: wrong types, huge strings, NaN bounds, bad ids, too many items', () => {
    const huge = 'x'.repeat(100_000)
    const p = parseProject({
      project: { name: `<script>alert(1)</script>${huge}`, address: [{}, 7, huge], tags: 'nope' },
      folder_id: 'javascript:alert(1)',
      model: { storage: 'ftp', node_id: '../../etc' },
      floors: [
        ...Array.from({ length: 10_000 }, (_, i) => ({ id: `f${i}`, name: `Floor ${i}`, number: i, position: i })),
        { id: null, name: 'no id' },
        'junk',
      ],
      bands: [{ floor_id: 'f1', min_y: Number.NaN, max_y: 3 }, { floor_id: 'f2', min_y: 5, max_y: 1 }],
      references: [{ key: 'k', role: 'plan', name: 'Plan', storage: 'drive', node_id: 'not-a-uuid' }, { name: 'no storage' }],
      deliverables: [{ id: 'd', name: 'D', state: 'hacked', kind: 'x' }],
    })
    expect(p.name.length).toBeLessThanOrEqual(MAX_TEXT)
    expect(p.name.startsWith('<script>')).toBe(true) // kept as text; React never renders it as HTML
    expect(p.address).toEqual(['7', `${'x'.repeat(MAX_TEXT - 1)}…`])
    expect(p.tags).toEqual([])
    expect(p.folderId).toBeNull()
    expect(p.model).toBeNull()
    expect(p.floors.length).toBe(MAX_ITEMS)
    expect(p.floors.every((f) => f.band === null)).toBe(true)
    expect(p.references).toEqual([expect.objectContaining({ name: 'Plan', nodeId: null })])
    expect(p.deliverables[0]).toMatchObject({ state: 'unknown', kind: 'other' })
  })

  it('accepts nested JSON that arrives as text', () => {
    const p = parseProject({ ...avengersPage(), floors: JSON.stringify(avengersPage().floors) })
    expect(p.floors).toHaveLength(3)
  })
})

describe('schemaLevel', () => {
  it('reads MAJOR*10000 + MINOR*100', () => {
    expect(schemaLevel(10000)).toEqual({ major: 1, minor: 0, label: '1.0' })
    expect(schemaLevel(10200)).toEqual({ major: 1, minor: 2, label: '1.2' })
    expect(schemaLevel(20000).major).toBe(2)
  })
})

describe('PROJECT_SQL', () => {
  it('is one statement starting with SELECT, without comments', () => {
    expect(PROJECT_SQL.startsWith('SELECT json_object(')).toBe(true)
    expect(PROJECT_SQL).not.toMatch(/--/)
    expect(PROJECT_SQL).not.toMatch(/;\s*\S/)
  })
})
