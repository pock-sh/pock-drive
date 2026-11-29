import { describe, expect, it, vi } from 'vitest'
import {
  PAGE_BLOCK,
  clampPage,
  initialPage,
  metadataNote,
  metadataRows,
  metadataTitle,
  modelCoverage,
  modelSize,
  nextDelay,
  pageBlock,
  pollPage,
  prefersDerivedPreview,
  retryAfterSeconds,
  sheetSize,
  storedPictureNote,
  type PageAnswer,
} from './aec'

describe('derived previews', () => {
  it('uses the worker’s preview for formats the browser can’t draw', () => {
    for (const n of ['IMG_1.HEIC', 'scan.tif', 'shot.CR3', 'a.nef', 'plan.dxf', 'plan.dwg', 'site.las', 'site.laz', 'scan.e57']) expect(prefersDerivedPreview(n)).toBe(true)
    expect(prefersDerivedPreview('blob', 'image/heic')).toBe(true)
    for (const n of ['photo.jpg', 'plans.pdf', 'model.ifc', 'notes.txt']) expect(prefersDerivedPreview(n)).toBe(false)
  })
})

describe('PDF pages', () => {
  it('finds the page to open at', () => {
    expect(initialPage('page=3')).toBe(3)
    expect(initialPage('#page=12')).toBe(12)
    expect(initialPage('zoom=2&page=7')).toBe(7)
    expect(initialPage(undefined, '?preview=abc&page=5')).toBe(5)
    expect(initialPage('page=2', '?page=9')).toBe(2)
    expect(initialPage('page=0')).toBeNull()
    expect(initialPage('page=abc')).toBeNull()
    expect(initialPage(null, null)).toBeNull()
  })

  it('works in blocks of 24 and clamps', () => {
    expect(PAGE_BLOCK).toBe(24)
    expect(pageBlock(1)).toBe(0)
    expect(pageBlock(24)).toBe(0)
    expect(pageBlock(25)).toBe(1)
    expect(pageBlock(500)).toBe(20)
    expect(clampPage(0, 10)).toBe(1)
    expect(clampPage(11, 10)).toBe(10)
    expect(clampPage(4.6, 10)).toBe(5)
    expect(clampPage(3, 0)).toBe(1)
  })

  it('reads Retry-After', () => {
    expect(retryAfterSeconds('3')).toBe(3)
    expect(retryAfterSeconds(null)).toBe(3)
    expect(retryAfterSeconds('soon')).toBe(3)
    const now = Date.parse('2026-10-26T00:00:00Z')
    expect(retryAfterSeconds('Mon, 26 Oct 2026 00:00:10 GMT', now)).toBe(10)
  })

  it('backs off gently, never faster than Retry-After, capped', () => {
    expect(nextDelay(0, 3)).toBe(3000)
    expect(nextDelay(1, 3)).toBe(4500)
    expect(nextDelay(2, 3)).toBe(6750)
    expect(nextDelay(10, 3)).toBe(15_000)
    expect(nextDelay(0, 10)).toBe(10_000)
    expect(nextDelay(0, 0, { minDelayMs: 1000 })).toBe(1000)
  })

  it('polls a pending page until it is drawn', async () => {
    const answers: PageAnswer[] = [
      { status: 'pending', retryAfter: 3 },
      { status: 'pending', retryAfter: 3 },
      { status: 'ready', url: 'https://s3/page-30.webp' },
    ]
    const ask = vi.fn(async () => answers.shift()!)
    const waits: number[] = []
    const url = await pollPage(ask, { sleep: async (ms) => void waits.push(ms) })
    expect(url).toBe('https://s3/page-30.webp')
    expect(ask).toHaveBeenCalledTimes(3)
    expect(waits).toEqual([3000, 4500])
  })

  it('gives up on a missing page and after too many tries', async () => {
    expect(await pollPage(async () => ({ status: 'missing' }), { sleep: async () => {} })).toBeNull()
    const ask = vi.fn(async (): Promise<PageAnswer> => ({ status: 'pending', retryAfter: 3 }))
    const waits: number[] = []
    expect(await pollPage(ask, { maxAttempts: 4, sleep: async (ms) => void waits.push(ms) })).toBeNull()
    expect(ask).toHaveBeenCalledTimes(4)
    expect(waits).toHaveLength(3)
  })

  it('stops when aborted', async () => {
    const ctl = new AbortController()
    const ask = vi.fn(async (): Promise<PageAnswer> => {
      ctl.abort()
      return { status: 'pending', retryAfter: 3 }
    })
    await expect(pollPage(ask, { signal: ctl.signal })).rejects.toMatchObject({ name: 'AbortError' })
    expect(ask).toHaveBeenCalledTimes(1)
  })

  it('passes errors through', async () => {
    await expect(pollPage(async () => Promise.reject(new Error('boom')))).rejects.toThrow('boom')
  })
})

describe('metadata panel', () => {
  it('lists PDF fields, naming ISO sheets', () => {
    expect(sheetSize([841, 594])).toBe('841 × 594 mm (A1 landscape)')
    expect(sheetSize([210, 297])).toBe('210 × 297 mm (A4)')
    expect(sheetSize([500, 500])).toBe('500 × 500 mm')
    expect(sheetSize('x')).toBeNull()
    const meta = { format: 'pdf', page_count: 500, page_thumbnails: 24, page_size_mm: [841, 594], title: 'GA plans', author: '', preview: 'ready' }
    expect(metadataTitle(meta)).toBe('PDF')
    expect(metadataRows(meta)).toEqual([
      { label: 'Pages', value: '500' },
      { label: 'Sheet size', value: '841 × 594 mm (A1 landscape)' },
      { label: 'Title', value: 'GA plans' },
    ])
    expect(metadataNote(meta)).toBeNull()
  })

  it('lists DXF fields', () => {
    const rows = metadataRows({
      format: 'dxf',
      version: 'R2018',
      units: 'mm',
      entities: 1204,
      layer_count: 7,
      layers: ['0', 'WALLS', 'DOORS', 'GRID', 'TEXT', 'DIMS', 'HATCH'],
      layouts: ['Model', 'A1'],
      extents: { min: [0, 0, 0], max: [42000.5, 18000, 0] },
    })
    expect(rows).toContainEqual({ label: 'Version', value: 'R2018' })
    expect(rows).toContainEqual({ label: 'Entities', value: '1,204' })
    expect(rows).toContainEqual({ label: 'Layers', value: '7: 0, WALLS, DOORS, GRID, TEXT and 2 more' })
    expect(rows).toContainEqual({ label: 'Layouts', value: 'Model, A1' })
    expect(rows).toContainEqual({ label: 'Extents', value: '0, 0, 0 → 42000.5, 18000, 0' })
    expect(metadataTitle({ format: 'dwg' })).toBe('DWG drawing')
  })

  it('lists point cloud, photo and IFC fields', () => {
    expect(metadataRows({ format: 'las', point_count: 1500000, crs: { epsg: 7856, name: 'GDA2020 / MGA zone 56' }, has_color: true })).toEqual([
      { label: 'Points', value: '1,500,000' },
      { label: 'Coordinates', value: 'GDA2020 / MGA zone 56 (EPSG:7856)' },
      { label: 'Colour', value: 'Yes' },
    ])
    expect(metadataRows({ format: 'photo', width: 4032, height: 3024, camera: 'Apple iPhone 15' })).toEqual([
      { label: 'Size', value: '4,032 × 3,024 px' },
      { label: 'Camera', value: 'Apple iPhone 15' },
    ])
    const ifc = metadataRows({ format: 'ifc', schema: 'IFC4', storeys: [{ name: 'Ground', elevation: 0 }, { name: 'Level 1', elevation: 3.6 }], elements: { IfcWall: 120, IfcDoor: 1, IfcSlab: 0 } })
    expect(ifc).toContainEqual({ label: 'Storeys', value: 'Ground (0), Level 1 (3.6)' })
    expect(ifc).toContainEqual({ label: 'Elements', value: '120 walls, 1 door' })
  })

  it('says why there is no preview', () => {
    expect(metadataNote({ format: 'dwg', preview: 'none', note: 'No DWG converter on this worker' })).toBe('No DWG converter on this worker')
    expect(metadataNote({ format: 'dwg', preview: 'none' })).toMatch(/couldn’t make a preview/)
    expect(metadataNote({ format: 'rvt', preview: 'none', note: 'Revit 2026 files can’t be read yet' })).toBe('Revit 2026 files can’t be read yet')
    expect(metadataNote({ format: 'usd', preview: 'none', note: 'model unreadable' })).toBe('Model unreadable')
    expect(metadataNote(null)).toBeNull()
    expect(metadataRows(null)).toEqual([])
  })

  it('lists a Revit family the way people ask about it', () => {
    const meta = {
      format: 'rfa', kind: 'family', title: 'Banquette', category: 'Casework', omniclass: '23.40.35.00', types: ['GENERIC'],
      size_m: [1.136, 0.6, 0.71], counts: { families: 5, types: 3, materials: 4, triangles: 150 }, triangles: 150,
      materials: ['Oak', 'Steel'], units: 'foot', up_axis: 'Z', application: 'Autodesk Revit 2024', build: '20241105_1515(x64)',
      parameters: Array.from({ length: 14 }, (_, i) => ({ name: `P${i}`, value: `${i} mm` })),
      viewer: 'ready', partial: true, converter: 'rosetta 0.1.0', preview: 'ready',
    }
    expect(metadataTitle(meta)).toBe('Revit family')
    const rows = Object.fromEntries(metadataRows(meta).map((r) => [r.label, r.value]))
    expect(rows).toMatchObject({
      Family: 'Banquette',
      Category: 'Casework',
      OmniClass: '23.40.35.00',
      Size: '1.14 × 0.6 × 0.71 m',
      Contains: '5 families, 3 types, 4 materials',
      Triangles: '150',
      Units: 'foot, Z up',
      'Made with': 'Autodesk Revit 2024 (build 20241105_1515(x64))',
      P0: '0 mm',
      P11: '11 mm',
      'More parameters': '2 more saved values',
      Read: 'Partly: some elements couldn’t be decoded',
      'Read with': 'rosetta 0.1.0',
    })
    expect(rows).not.toHaveProperty('P12')
    expect(rows).not.toHaveProperty('3D view')
  })
  it('says why a model has no 3D view', () => {
    const project = Object.fromEntries(metadataRows({ format: 'rvt', title: 'Tower', levels: ['L1', 'L2'], viewer: 'unsupported' }).map((r) => [r.label, r.value]))
    expect(project).toEqual({ Project: 'Tower', Levels: 'L1, L2', '3D view': 'Not available for this project' })
    const v2026 = Object.fromEntries(metadataRows({ format: 'rvt', application: 'Autodesk Revit 2026', viewer: 'unsupported' }).map((r) => [r.label, r.value]))
    expect(v2026['3D view']).toBe('Not yet for this Revit 2026 project')
    expect(metadataTitle({ format: 'rvt' })).toBe('Revit project')
    expect(metadataTitle({ format: 'usdz' })).toBe('USD model')
    const big = metadataRows({ format: 'usdz', viewer: 'too_large' })
    expect(big).toEqual([{ label: '3D view', value: 'Too big to open in a browser' }])
    expect(modelSize([1, 2])).toBeNull()
  })
  it('says when subdivision surfaces are shown without smoothing', () => {
    const rows = Object.fromEntries(metadataRows({ format: 'usd', viewer: 'ready', surfaces: 'cage' }).map((r) => [r.label, r.value]))
    expect(rows.Surfaces).toBe('Shown without smoothing (subdivision cage)')
    expect(metadataRows({ format: 'usd', viewer: 'ready' }).map((r) => r.label)).not.toContain('Surfaces')
  })
  it('says what a Revit project’s 3D model holds', () => {
    expect(modelCoverage({ included: 10, refused: 0, missing: 0, complete: false })).toBe('10 elements, some detail not decoded yet')
    expect(modelCoverage({ included: 1, refused: 0, missing: 0, complete: true })).toBe('1 element')
    expect(modelCoverage({ included: 1067, refused: 7, missing: 400, complete: false })).toBe('1,067 elements, 7 couldn’t be read, 400 over the size limit')
    expect(modelCoverage(undefined)).toBeNull()
    const rows = Object.fromEntries(metadataRows({ format: 'rvt', viewer: 'ready', model_coverage: { included: 10, complete: true } }).map((r) => [r.label, r.value]))
    expect(rows['3D model']).toBe('10 elements')
  })
  it('explains a catalog-only Revit family: names, nested families, the stored picture', () => {
    const meta = {
      format: 'rfa', title: 'Booth', application: 'Autodesk Revit 2022', updated: '2023-09-24T21:14:36Z',
      parameter_names: ['Manufacturer', 'Model_Code'], families: ['Seat_Straight', 'Seat_Corner'],
      picture: 'stored', geometry: 'unsupported', viewer: 'unsupported',
    }
    const rows = Object.fromEntries(metadataRows(meta).map((r) => [r.label, r.value]))
    expect(rows['Parameters']).toBe('Manufacturer, Model_\u200bCode')
    expect(rows['Nested families']).toBe('Seat_\u200bStraight, Seat_\u200bCorner')
    expect(rows['Family updated']).toBe('24 Sept 2023')
    expect(rows['3D view']).toBe('Not yet for Revit 2022 files')
    expect(storedPictureNote(meta)).toBe('The small picture Revit saved in the file. Its geometry can’t be read from Revit 2022 files yet, so there’s no sharper view or 3D.')
    expect(storedPictureNote({ ...meta, picture: 'rendered' })).toBeNull()
    expect(storedPictureNote({ format: 'rvt', picture: 'stored' })).toBe('The small picture Revit saved in the file. A sharper view wasn’t possible for this project.')
  })
})

describe('metadata rows with a unit in the key', () => {
  it('says seconds as a duration, without the unit on the label', () => {
    expect(metadataRows({ format: 'mp4', width: 320, height: 240, codec: 'h264', duration_s: 3 })).toContainEqual({ label: 'Duration', value: '0:03' })
    expect(metadataRows({ format: 'mov', duration_s: 3725.4 })).toContainEqual({ label: 'Duration', value: '1:02:05' })
  })
})
