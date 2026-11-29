import { describe, expect, it } from 'vitest'
import { coverUrl } from '../api/client'
import { coverSource, isCoverCandidate } from './covers'

describe('cover sources', () => {
  it('copies the server thumbnail when there is one', () => {
    expect(coverSource({ kind: 'file', mime: 'image/png', thumbnail: true })).toBe('thumbnail')
    expect(coverSource({ kind: 'file', mime: 'image/tiff', thumbnail: true })).toBe('thumbnail')
  })
  it('converts in the browser without one, if the browser can draw it (SVG too)', () => {
    expect(coverSource({ kind: 'file', mime: 'image/svg+xml', thumbnail: false })).toBe('browser')
    expect(coverSource({ kind: 'file', mime: 'image/png', thumbnail: false })).toBe('browser')
    expect(coverSource({ kind: 'file', mime: 'image/tiff', thumbnail: false })).toBeNull()
  })
  it('only images, only files', () => {
    expect(coverSource({ kind: 'file', mime: 'application/pdf', thumbnail: true })).toBeNull()
    expect(coverSource({ kind: 'folder', mime: '', thumbnail: false })).toBeNull()
    expect(coverSource({ kind: 'shortcut', mime: 'image/png', thumbnail: true })).toBeNull()
  })
  it('picked files: any image, or an untyped .svg', () => {
    expect(isCoverCandidate({ type: 'image/heic' })).toBe(true)
    expect(isCoverCandidate({ type: '', name: 'mark.svg' })).toBe(true)
    expect(isCoverCandidate({ type: 'application/pdf', name: 'a.pdf' })).toBe(false)
  })
  it('cover URLs bust caches with the cover id', () => {
    expect(coverUrl({ id: 'f1', cover_id: 'c9' })).toBe('/api/v1/nodes/f1/cover?c=c9')
  })
})
