import { describe, expect, it } from 'vitest'
import { multiZipUrl, publicApi, zipUrl } from '../api/client'
import type { NodeCan } from '../api/types'
import { downloadLabel, downloadPlan, downloadable } from './download'

const can = (read = true): NodeCan => ({ read, upload: false, write: false, delete: false, share: false, manage: false })
const file = (id: string, read = true) => ({ id, kind: 'file' as const, can: can(read) })
const folder = (id: string, read = true) => ({ id, kind: 'folder' as const, can: can(read) })

describe('zip URLs', () => {
  it('builds the folder zip URL', () => {
    expect(zipUrl('f1')).toBe('/api/v1/nodes/f1/zip')
    expect(zipUrl('a/b')).toBe('/api/v1/nodes/a%2Fb/zip')
  })
  it('builds the multi-item URL with literal commas and an encoded name', () => {
    expect(multiZipUrl(['a', 'b', 'c'])).toBe('/api/v1/zip?ids=a,b,c')
    expect(multiZipUrl(['a', 'b'], 'Plans & drawings')).toBe('/api/v1/zip?ids=a,b&name=Plans%20%26%20drawings')
  })
  it('leaves the .zip extension to the server', () => {
    expect(multiZipUrl(['a', 'b'], 'Site.ZIP')).toBe('/api/v1/zip?ids=a,b&name=Site')
    expect(multiZipUrl(['a', 'b'], '  ')).toBe('/api/v1/zip?ids=a,b')
  })
  it('builds the public folder zip, inside a subfolder too', () => {
    expect(publicApi.zipUrl('tok')).toBe('/api/public/links/tok/zip')
    expect(publicApi.zipUrl('tok', null)).toBe('/api/public/links/tok/zip')
    expect(publicApi.zipUrl('tok', 'sub1')).toBe('/api/public/links/tok/zip?folder_id=sub1')
  })
})

describe('downloadPlan', () => {
  it('downloads one file as itself', () => {
    expect(downloadPlan([file('f')])).toEqual({ kind: 'file', url: '/api/v1/nodes/f/download' })
  })
  it('zips one folder', () => {
    expect(downloadPlan([folder('d')])).toEqual({ kind: 'zip', url: '/api/v1/nodes/d/zip' })
  })
  it('zips several items, named after where they came from', () => {
    expect(downloadPlan([file('a'), folder('b')], 'Projects')).toEqual({ kind: 'zip', url: '/api/v1/zip?ids=a,b&name=Projects' })
    expect(downloadPlan([file('a'), file('b')])).toEqual({ kind: 'zip', url: '/api/v1/zip?ids=a,b' })
  })
  it('leaves out what the caller can’t read', () => {
    expect(downloadPlan([file('a'), file('b', false)])).toEqual({ kind: 'file', url: '/api/v1/nodes/a/download' })
    expect(downloadPlan([file('a', false)])).toEqual({ kind: 'none' })
    expect(downloadPlan([])).toEqual({ kind: 'none' })
  })
  it('labels the action to match', () => {
    expect(downloadLabel([file('a')])).toBe('Download')
    expect(downloadLabel([folder('a')])).toBe('Download as zip')
    expect(downloadLabel([file('a'), folder('b')])).toBe('Download 2 items as zip')
  })
})

describe('downloads through shortcuts', () => {
  const shortcut = (id: string, target: ReturnType<typeof file> | ReturnType<typeof folder> | null) => ({ id, kind: 'shortcut' as const, can: can(), target })
  it('downloads the original, not the shortcut', () => {
    expect(downloadPlan([shortcut('s', file('f'))])).toEqual({ kind: 'file', url: '/api/v1/nodes/f/download' })
    expect(downloadPlan([shortcut('s', folder('d'))])).toEqual({ kind: 'zip', url: zipUrl('d') })
    expect(downloadPlan([shortcut('s', file('f')), file('g')])).toEqual({ kind: 'zip', url: multiZipUrl(['f', 'g']) })
  })
  it('leaves out broken shortcuts and unreadable originals', () => {
    expect(downloadPlan([shortcut('s', null)])).toEqual({ kind: 'none' })
    expect(downloadPlan([shortcut('s', file('f', false))])).toEqual({ kind: 'none' })
    expect(downloadPlan([shortcut('s', null), file('g')])).toEqual({ kind: 'file', url: '/api/v1/nodes/g/download' })
  })
  it('labels by what the shortcut points at', () => {
    expect(downloadLabel([shortcut('s', folder('d'))])).toBe('Download as zip')
    expect(downloadLabel([shortcut('s', file('f'))])).toBe('Download')
  })
})

describe('downloadable', () => {
  const made = { item_id: 'i', binding_id: 'b', path: 'p', built: false, size_exact: false, state: 'not_built' as const }
  it('lets a generated file download on its own, never a generated folder or a zip with one in it', () => {
    expect(downloadable([file('a'), folder('b')])).toBe(true)
    expect(downloadable([{ ...file('g'), generated: made }])).toBe(true)
    expect(downloadable([{ ...folder('g'), generated: made }])).toBe(false)
    expect(downloadable([{ ...file('g'), generated: made }, file('a')])).toBe(false)
  })
})
