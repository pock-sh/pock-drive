import { afterEach, describe, expect, it, vi } from 'vitest'
import { pickViewer, rememberChoice, rememberedChoice, typeKey } from './choice'
import type { ViewerDefinition } from './types'

const d = (id: string) => ({ id, label: id, match: {}, priority: 1, component: () => null }) as ViewerDefinition

afterEach(() => {
  vi.restoreAllMocks()
  localStorage.clear()
})

describe('typeKey', () => {
  it('names the content type when the signature has one, else the extension, else the MIME type', () => {
    expect(typeKey({ signature: { format: 'sqlite', application_id: 1, app: 'OPRJ', user_version: 1 }, ext: 'sqlite', mime: '' })).toBe('sqlite:OPRJ')
    expect(typeKey({ signature: null, ext: 'sqlite', mime: 'application/vnd.sqlite3' })).toBe('ext:sqlite')
    expect(typeKey({ ext: '', mime: 'text/plain' })).toBe('mime:text/plain')
  })
})

describe('remembered choice', () => {
  it('is kept per type and can be forgotten', () => {
    rememberChoice('sqlite:OPRJ', 'drive.database')
    rememberChoice('ext:glb', 'drive.model.gltf')
    expect(rememberedChoice('sqlite:OPRJ')).toBe('drive.database')
    rememberChoice('sqlite:OPRJ', null)
    expect(rememberedChoice('sqlite:OPRJ')).toBeNull()
    expect(rememberedChoice('ext:glb')).toBe('drive.model.gltf')
  })

  it('survives storage that throws or holds junk', () => {
    localStorage.setItem('drive.viewer.choice', '[1,2')
    expect(rememberedChoice('ext:glb')).toBeNull()
    vi.spyOn(Storage.prototype, 'getItem').mockImplementation(() => {
      throw new Error('denied')
    })
    vi.spyOn(Storage.prototype, 'setItem').mockImplementation(() => {
      throw new Error('denied')
    })
    expect(() => rememberChoice('ext:glb', 'x.y')).not.toThrow()
    expect(rememberedChoice('ext:glb')).toBeNull()
  })
})

describe('pickViewer', () => {
  const cands = [d('drive.project'), d('drive.database')]
  it('takes the link, then the remembered one, then the best', () => {
    expect(pickViewer(cands, { param: 'drive.database', remembered: 'drive.project' })?.id).toBe('drive.database')
    expect(pickViewer(cands, { remembered: 'drive.database' })?.id).toBe('drive.database')
    expect(pickViewer(cands, {})?.id).toBe('drive.project')
  })
  it('ignores ids that are not candidates for this file (a crafted link)', () => {
    expect(pickViewer(cands, { param: 'drive.image', remembered: 'drive.pdf' })?.id).toBe('drive.project')
    expect(pickViewer([], { param: 'drive.database' })).toBeUndefined()
  })
})
