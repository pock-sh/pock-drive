import { describe, expect, it } from 'vitest'
import { matchTarget } from '../extensions/match'
import { createViewerRegistry } from './registry'
import { fileFor } from './testing'
import type { ViewerDefinition } from './types'

const Noop = () => null
const def = (over: Partial<ViewerDefinition> & Pick<ViewerDefinition, 'id'>): ViewerDefinition => ({ label: over.id, match: {}, priority: 100, component: Noop, ...over })
const OPRJ = { format: 'sqlite' as const, application_id: 0x4f50524a, app: 'OPRJ', user_version: 10000 }

describe('matchTarget', () => {
  it('matches by extension or MIME type, either', () => {
    const m = { extensions: ['glb'], mimes: ['model/gltf-binary', 'image/*'] }
    expect(matchTarget(m, fileFor('a.glb'))).toBe('yes')
    expect(matchTarget(m, fileFor('download', { mime: 'model/gltf-binary' }))).toBe('yes')
    expect(matchTarget(m, fileFor('photo', { mime: 'image/png; charset=binary' }))).toBe('yes')
    expect(matchTarget(m, fileFor('a.txt', { mime: 'text/plain' }))).toBe('no')
  })

  it('needs the signature when the rule names one: pending until it is read, no when nothing was recognised', () => {
    const m = { extensions: ['sqlite'], signature: { format: 'sqlite' as const, app: 'OPRJ' } }
    expect(matchTarget(m, fileFor('p.sqlite'))).toBe('pending')
    expect(matchTarget(m, fileFor('p.sqlite', { signature: null }))).toBe('no')
    expect(matchTarget(m, fileFor('p.sqlite', { signature: OPRJ }))).toBe('yes')
    expect(matchTarget(m, fileFor('p.sqlite', { signature: { ...OPRJ, app: undefined, application_id: 0 } }))).toBe('no')
    // The extension is checked first: a .txt is never pending.
    expect(matchTarget(m, fileFor('p.txt'))).toBe('no')
  })

  it('checks a schema range when given', () => {
    const m = { signature: { format: 'sqlite' as const, app: 'OPRJ', userVersion: [10000, 19999] as [number, number] } }
    expect(matchTarget(m, fileFor('p.sqlite', { signature: OPRJ }))).toBe('yes')
    expect(matchTarget(m, fileFor('p.sqlite', { signature: { ...OPRJ, user_version: 20000 } }))).toBe('no')
  })

  it('honours node kinds and the test', () => {
    expect(matchTarget({ nodeKinds: ['file'] }, fileFor('x', { kind: 'folder' }))).toBe('no')
    expect(matchTarget({ test: (f) => f.size > 10 }, fileFor('x', { size: 5 }))).toBe('no')
  })
})

describe('registry', () => {
  it('ranks by priority, then registration order', () => {
    const r = createViewerRegistry()
    r.register(def({ id: 't.low', priority: 10 }))
    r.register(def({ id: 't.first', priority: 200 }))
    r.register(def({ id: 't.second', priority: 200 }))
    r.register(def({ id: 't.top', priority: 300 }))
    expect(r.resolve(fileFor('a.bin')).candidates.map((d) => d.id)).toEqual(['t.top', 't.first', 't.second', 't.low'])
  })

  it('leaves out viewers not allowed here: surface, small skip, missing feature, switched off', () => {
    const r = createViewerRegistry()
    r.register(def({ id: 't.drive', surfaces: ['drive'] }))
    r.register(def({ id: 't.big', small: 'skip' }))
    r.register(def({ id: 't.db', capabilities: { needs: 'databases' } }))
    r.register(def({ id: 't.any' }))
    const ids = (f: Parameters<typeof r.resolve>[0], disabled?: string[]) => r.resolve(f, { disabled }).candidates.map((d) => d.id)
    expect(ids(fileFor('a', { surface: 'share' }))).toEqual(['t.big', 't.any'])
    expect(ids(fileFor('a', { large: false }))).toEqual(['t.drive', 't.any'])
    expect(ids(fileFor('a', { features: { databases: { max_bytes: 1 } } }))).toEqual(['t.drive', 't.big', 't.db', 't.any'])
    expect(ids(fileFor('a'), ['t.drive', 't.any'])).toEqual(['t.big'])
  })

  it('asks for the signature only when a viewer that needs it would win', () => {
    const r = createViewerRegistry()
    r.register(def({ id: 't.project', priority: 300, match: { extensions: ['sqlite'], signature: { format: 'sqlite', app: 'OPRJ' } } }))
    r.register(def({ id: 't.db', priority: 200, match: { extensions: ['sqlite'] } }))
    expect(r.resolve(fileFor('p.sqlite')).needsSignature).toBe(true)
    expect(r.resolve(fileFor('p.sqlite', { signature: null })).needsSignature).toBe(false)
    expect(r.resolve(fileFor('p.sqlite', { signature: OPRJ })).candidates.map((d) => d.id)).toEqual(['t.project', 't.db'])
    const low = createViewerRegistry()
    low.register(def({ id: 't.sig', priority: 10, match: { signature: { format: 'sqlite' } } }))
    low.register(def({ id: 't.db', priority: 200 }))
    expect(low.resolve(fileFor('p.sqlite')).needsSignature).toBe(false)
  })

  it('refuses a bad definition', () => {
    const r = createViewerRegistry()
    r.register(def({ id: 't.one' }))
    expect(() => r.register(def({ id: 't.one' }))).toThrow(/twice/)
    expect(() => r.register(def({ id: 'Bad Id' }))).toThrow(/vendor.name/)
    expect(() => r.register({ ...def({ id: 't.both' }), load: async () => ({ default: Noop }) })).toThrow(/exactly one/)
    expect(() => r.register({ ...def({ id: 't.none' }), component: undefined })).toThrow(/exactly one/)
  })

  it('unregisters', () => {
    const r = createViewerRegistry()
    const off = r.register(def({ id: 't.one' }))
    off()
    expect(r.all()).toEqual([])
  })
})
