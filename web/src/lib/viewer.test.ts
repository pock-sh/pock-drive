import { describe, expect, it } from 'vitest'
import { DESKTOP, SMALL, formatCount, formatMB, nativeGate, readerNewer, viewerBudget, viewerPlan, viewsDirectly, viewsNatively, MAX_RUN_DIAGNOSTICS, addRunDiagnostic, firstViewNote, firstViewOf, readerNotes, type ViewerRun, rangedRoot } from './viewer'

const MB = 1024 * 1024
const mac = { userAgent: 'Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7)', maxTouchPoints: 0 }

describe('viewerBudget', () => {
  it('gives phones, tablets and small machines the small budget', () => {
    expect(viewerBudget(mac)).toBe(DESKTOP)
    expect(viewerBudget({ userAgent: 'Mozilla/5.0 (iPhone; CPU iPhone OS 18_0 like Mac OS X) Mobile', maxTouchPoints: 5 })).toBe(SMALL)
    expect(viewerBudget({ ...mac, maxTouchPoints: 5 })).toBe(SMALL) // iPadOS
    expect(viewerBudget({ ...mac, deviceMemory: 4 })).toBe(SMALL)
    expect(viewerBudget({ ...mac, deviceMemory: 8 })).toBe(DESKTOP)
  })
})

describe('viewerPlan', () => {
  it('opens small models, asks about big ones and refuses huge ones', () => {
    expect(viewerPlan(2 * MB, null, DESKTOP)).toEqual({ mode: 'auto' })
    expect(viewerPlan(60 * MB, null, DESKTOP)).toEqual({ mode: 'ask' })
    expect(viewerPlan(60 * MB, null, SMALL).mode).toBe('too_large')
    const huge = viewerPlan(3 * 1024 * MB, null, DESKTOP)
    expect(huge.mode === 'too_large' && huge.reason).toBe('It’s 3.0 GB; this device opens models up to 200 MB.')
  })
  it('refuses on the worker’s triangle count before fetching', () => {
    const p = viewerPlan(5 * MB, 12_000_000, DESKTOP)
    expect(p.mode === 'too_large' && p.reason).toBe('It has 12 million triangles; this device shows up to 8.0 million.')
    expect(viewerPlan(5 * MB, 900_000, SMALL)).toEqual({ mode: 'auto' })
  })
})

describe('helpers', () => {
  it('formats and recognises files', () => {
    expect(viewsDirectly('a.glb')).toBe(true)
    expect(viewsDirectly('a.usdz')).toBe(false)
    expect(viewsNatively('a.usdz') && viewsNatively('Chair.RFA') && viewsNatively('site.rvt') && viewsNatively('stage.usda')).toBe(true)
    expect(viewsNatively('a.glb') || viewsNatively('a.ifc')).toBe(false)
    expect(formatMB(1.5 * MB)).toBe('1.5 MB')
    expect(formatMB(42 * MB)).toBe('42 MB')
    expect(formatCount(48_210)).toBe('48,210')
  })
})

describe('nativeGate', () => {
  it('reads in the page within budget', () => {
    expect(nativeGate(20 * MB, 1_000_000, { format: 'usdz' }, DESKTOP)).toBeNull()
  })
  it('skips a source over this device’s budget, so the worker’s smaller copy can open instead', () => {
    expect(nativeGate(300 * MB, null, null, DESKTOP)).toMatchObject({ stage: 'budget', code: 'viewer.source_bytes' })
    expect(nativeGate(60 * MB, null, null, SMALL)).toMatchObject({ stage: 'budget', code: 'viewer.source_bytes' })
  })
  it('skips what the worker found unreadable, with its note', () => {
    expect(nativeGate(17 * MB, null, { format: 'rvt', geometry: 'unsupported', application: 'Autodesk Revit 2017', picture: 'stored' }, DESKTOP)).toMatchObject({
      stage: 'support',
      code: 'worker.geometry_unsupported',
    })
    // A Revit project the worker couldn't show in 3D (its metadata has no geometry field then).
    expect(nativeGate(17 * MB, null, { format: 'rvt', viewer: 'unsupported', application: 'Autodesk Revit 2017' }, DESKTOP)).toMatchObject({ code: 'worker.geometry_unsupported' })
    expect(nativeGate(17 * MB, null, { format: 'usdz', viewer: 'unsupported' }, DESKTOP)).toBeNull()
  })
})

describe('the worker’s “unreadable” against a newer page reader', () => {
  const page = { commit: 'b2', time: '2026-11-10T00:00:00Z' }
  const meta = { format: 'rvt', geometry: 'unsupported' }
  it('trusts it when the file’s reader is the same or newer, or unknown (files read before revisions were recorded)', () => {
    expect(nativeGate(17 * MB, null, meta, DESKTOP, page)).toMatchObject({ code: 'worker.geometry_unsupported' })
    expect(nativeGate(17 * MB, null, { ...meta, converter_revision: { commit: 'b2', time: '2026-11-10T00:00:00Z' } }, DESKTOP, page)).not.toBeNull()
    expect(nativeGate(17 * MB, null, { ...meta, converter_revision: { commit: 'c3', time: '2026-11-12T00:00:00Z' } }, DESKTOP, page)).not.toBeNull()
  })
  it('reads it in the page anyway when the page’s reader is newer (it may admit the build now)', () => {
    expect(nativeGate(17 * MB, null, { ...meta, converter_revision: { commit: 'a1', time: '2026-11-01T00:00:00Z' } }, DESKTOP, page)).toBeNull()
  })
  it('compares commit times only between different, well-formed revisions', () => {
    expect(readerNewer(page, { commit: 'b2', time: '2020-01-01T00:00:00Z' })).toBe(false)
    expect(readerNewer(page, { commit: 'a1', time: 'not a date' })).toBe(false)
    expect(readerNewer(page, 'rosetta 0.1.0')).toBe(false)
  })
})

describe('reader notes', () => {
  it('keeps each diagnostic in full up to the cap, and counts every one', () => {
    const run = { name: 'x', path: 'native' } as ViewerRun
    for (let i = 0; i < MAX_RUN_DIAGNOSTICS + 50; i++) addRunDiagnostic(run, { from: 'adapter', code: 'source.unsupported', severity: 'warning', message: `texture ${i}` })
    addRunDiagnostic(run, { from: 'stream', code: 'usd.partial', severity: 'warning', message: 'partial', path: '/' })
    expect(run.diagnostics).toHaveLength(MAX_RUN_DIAGNOSTICS)
    expect(run.diagnosticCounts).toEqual({ 'source.unsupported': MAX_RUN_DIAGNOSTICS + 50, 'usd.partial': 1 })
    const notes = readerNotes(run)
    expect(notes.map((n) => [n.code, n.count, n.items.length])).toEqual([
      ['source.unsupported', MAX_RUN_DIAGNOSTICS + 50, 20],
      // Past the cap: counted, not listed.
      ['usd.partial', 1, 0],
    ])
    expect(notes[0]!.items[0]).toEqual({ from: 'adapter', code: 'source.unsupported', severity: 'warning', message: 'texture 0' })
    expect(readerNotes(null)).toEqual([])
  })

  it('says when the stream drew a budget-bounded or partial first view', () => {
    // A synthetic stage over the triangle budget, as rosetta-rc2.4.1 summarises it.
    const summary = {
      kind: 'summary',
      complete: false,
      moreAvailable: true,
      counts: { triangles: 3000, meshParts: 4, nodes: 9 },
      diagnostics: [
        { code: 'usd.progressive_budget', severity: 'warning', message: 'deterministic geometry prefix reached the requested budget', path: '/' },
        { code: 'usd.partial', severity: 'warning', message: 'partial: 2 referenced layer(s) and 0 texture(s) missing, 1 prim(s) omitted; drew what composed locally', path: '/' },
      ],
    }
    const v = firstViewOf(summary)!
    expect(v).toEqual({ complete: false, moreAvailable: true, triangles: 3000, meshParts: 4, partial: summary.diagnostics[1]!.message })
    expect(firstViewNote(v)).toBe('Partial: 3,000 triangles drawn within this device’s budget; more is available; 2 referenced layers missing, 1 prim left out')
    // rosetta-rc2.6.1 knows the whole scene's triangle count.
    expect(firstViewNote(firstViewOf({ complete: false, moreAvailable: true, counts: { triangles: 7_999_841, trianglesAvailable: 9_000_000 } }))).toBe('Partial: 8.0 million of 9.0 million triangles drawn within this device’s budget')
    expect(firstViewNote({ complete: false, moreAvailable: false, partial: 'partial: 0 referenced layer(s) and 3 texture(s) missing, 0 prim(s) omitted; drew what composed locally' })).toBe('Partial: 3 textures missing')
    expect(firstViewNote(firstViewOf({ complete: true, counts: { triangles: 10 } }))).toBeNull()
    expect(firstViewOf(null)).toBeUndefined()
  })
})

describe('ranged USD roots', () => {
  it('reads a USD root over the whole-file budget in ranges, up to the ranged one', () => {
    expect(rangedRoot('Base Building.usd', 430 * MB, DESKTOP)).toBe(true)
    expect(rangedRoot('stage.usdc', 144 * MB, SMALL)).toBe(true)
    // Within the whole-file budget: fetched whole, as before.
    expect(rangedRoot('stage.usdc', 144 * MB, DESKTOP)).toBe(false)
    expect(rangedRoot('stage.usdz', DESKTOP.maxRangedBytes + 1, DESKTOP)).toBe(false)
    expect(rangedRoot('model.rvt', 430 * MB, DESKTOP)).toBe(false)
    expect(rangedRoot('model.glb', 430 * MB, DESKTOP)).toBe(false)
  })

  it('lets its size through the plan and the gate only where it can be read in ranges', () => {
    expect(viewerPlan(430 * MB, null, DESKTOP).mode).toBe('too_large')
    expect(viewerPlan(430 * MB, null, DESKTOP, true)).toEqual({ mode: 'ask' })
    // The worker's triangle count still rules it out.
    expect(viewerPlan(430 * MB, 12_000_000, DESKTOP, true).mode).toBe('too_large')
    expect(nativeGate(430 * MB, null, null, DESKTOP)?.code).toBe('viewer.source_bytes')
    expect(nativeGate(430 * MB, null, null, DESKTOP, undefined, true)).toBeNull()
  })
})
