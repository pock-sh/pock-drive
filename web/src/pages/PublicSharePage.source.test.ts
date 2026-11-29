import { afterEach, describe, expect, it, vi } from 'vitest'
import { publicApi } from '../api/client'
import type { PublicNode } from '../api/types'
import { sourceFor } from './PublicSharePage'

const zip: PublicNode = { id: 'n1', name: 'bundle.zip', kind: 'file', size: 1234, mime: 'application/zip' }

afterEach(() => vi.restoreAllMocks())

// What a shared file's viewers may offer: the archive viewer saves single
// entries only where that can't step around the link's own download count.
describe('sourceFor: downloads through a share link', () => {
  it('download off: nothing to download, nothing to save', () => {
    const s = sourceFor('tok', zip, false, true, false)
    expect(s.downloadHref).toBeUndefined()
    expect(s.resolveDownloadSrc).toBeUndefined()
  })

  it('download on, unlimited: entries can be saved through a counted download URL', async () => {
    const signed = vi.spyOn(publicApi, 'signedContentUrl').mockResolvedValue('https://store.test/obj?attachment')
    const s = sourceFor('tok', zip, true, true, false)
    expect(s.downloadHref).toBeTruthy()
    expect(s.downloadsCounted).toBe(false)
    expect(await s.resolveDownloadSrc!()).toBe('https://store.test/obj?attachment')
    expect(signed).toHaveBeenCalledWith('tok', expect.objectContaining({ disposition: 'attachment' }), undefined)
  })

  it('download on with a limit: the file itself downloads (counted), entries can’t be saved', () => {
    const s = sourceFor('tok', zip, true, true, true)
    expect(s.downloadHref).toBeTruthy()
    expect(s.downloadsCounted).toBe(true)
    expect(s.resolveDownloadSrc).toBeUndefined()
  })
})

// What a viewer keeps about a file's bytes (a .tar.gz listing) is keyed by
// the source's id: on a share page, as in the drive, that names the version.
describe('sourceFor: keyed by version', () => {
  it('a new version of the same file is another source; the same version is the same', () => {
    const v1 = sourceFor('tok', { ...zip, version: 'ver-1' }, true)
    const v2 = sourceFor('tok', { ...zip, version: 'ver-2' }, true)
    expect(v1.id).toBe('n1:ver-1')
    expect(v2.id).not.toBe(v1.id)
    expect(sourceFor('tok', { ...zip, version: 'ver-1' }, true).id).toBe(v1.id)
  })
})
