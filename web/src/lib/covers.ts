// Custom folder covers: an image the person picks, or an image already in the
// drive; failing that, a thumbnail.png inside. Needs can.write on the folder. Image work lives in coverImage.ts.
import { useMemo } from 'react'
import { useQueryClient } from '@tanstack/react-query'
import { api, downloadUrl, errorMessage } from '../api/client'
import { keys, patchNodeInCaches } from '../api/queries'
import type { DriveNode } from '../api/types'
import { dismiss, toast } from '../components/Toast'
import { browserRenderable, isSvg, rasterizeCover } from './coverImage'

/** File inputs offer images, SVG included (it's rasterised here). */
export const COVER_ACCEPT = 'image/*,.svg'

export function isCoverCandidate(file: { type: string; name?: string }) {
  return file.type.startsWith('image/') || isSvg(file)
}

/**
 * How a drive file becomes its folder's cover: the server copies its thumbnail
 * when there is one; otherwise (SVGs, fresh uploads) the browser fetches and
 * converts it. null when it can't be a cover.
 */
export function coverSource(n: Pick<DriveNode, 'kind' | 'mime' | 'thumbnail'>): 'thumbnail' | 'browser' | null {
  if (n.kind !== 'file' || !n.mime.startsWith('image/')) return null
  if (n.thumbnail) return 'thumbnail'
  return browserRenderable(n.mime) ? 'browser' : null
}

/** The file's bytes: its signed URL when storage allows the browser to read it (CORS), else the same-origin download. */
async function fetchBytes(id: string): Promise<Blob> {
  try {
    const url = await api.signedContentUrl(id)
    const r = await fetch(url)
    if (r.ok) return await r.blob()
  } catch {
    // CORS or network: try the same-origin route
  }
  const r = await fetch(downloadUrl(id), { credentials: 'same-origin' })
  if (!r.ok) throw new Error(`Couldn’t read the image (${r.status}).`)
  return r.blob()
}

export function useCoverActions() {
  const qc = useQueryClient()
  return useMemo(() => {
    const refresh = (folderId: string, updated?: DriveNode) => {
      if (updated) patchNodeInCaches(qc, folderId, { cover_id: updated.cover_id ?? null })
      void qc.invalidateQueries({ queryKey: keys.node(folderId) })
      // The folder shows in its parent's listing, and through shortcuts anywhere.
      void qc.invalidateQueries({ queryKey: ['children'] })
    }
    /** Run with a lingering "Setting cover…" toast; errors use the API's message. */
    const run = async (folder: DriveNode, pending: string, done: string, call: () => Promise<DriveNode | void>) => {
      const t = toast(pending, { durationMs: 120_000 })
      try {
        const updated = await call()
        refresh(folder.id, updated || undefined)
        toast(done, { tone: 'success' })
        return true
      } catch (e) {
        refresh(folder.id)
        toast(`Couldn’t change the cover of “${folder.name}”. ${errorMessage(e)}`, { tone: 'danger' })
        return false
      } finally {
        dismiss(t)
      }
    }
    return {
      fromFile: (folder: DriveNode, file: File) => {
        if (!isCoverCandidate(file)) {
          toast('Choose an image for the cover.', { tone: 'danger' })
          return Promise.resolve(false)
        }
        return run(folder, 'Setting cover…', `Cover set for “${folder.name}”`, async () => api.setCover(folder.id, await rasterizeCover(file, file.name)))
      },
      fromNode: (folder: DriveNode, file: DriveNode) => {
        const source = coverSource(file)
        return run(folder, 'Setting cover…', `“${file.name}” is now the cover of “${folder.name}”`, async () => {
          if (source === 'thumbnail') return api.setCoverFrom(folder.id, file.id)
          if (source !== 'browser') throw new Error('This file can’t be a cover.')
          const bytes = await fetchBytes(file.id)
          // Storage may label it generically (octet-stream); the drive knows the type, and an SVG only draws as image/svg+xml.
          const typed = bytes.type === file.mime ? bytes : new Blob([bytes], { type: file.mime })
          return api.setCover(folder.id, await rasterizeCover(typed, file.name))
        })
      },
      /** Whether a thumbnail.png inside stands in for the cover and for files' missing previews. */
      autoThumbnail: async (folder: DriveNode, enabled: boolean) => {
        try {
          const updated = await api.setAutoThumbnail(folder.id, enabled)
          patchNodeInCaches(qc, folder.id, { auto_thumbnail: updated.auto_thumbnail, thumbnail_from: updated.thumbnail_from })
          refresh(folder.id)
          return true
        } catch (e) {
          toast(`Couldn’t change “${folder.name}”. ${errorMessage(e)}`, { tone: 'danger' })
          return false
        }
      },
      remove: (folder: DriveNode) => {
        patchNodeInCaches(qc, folder.id, { cover_id: null })
        return run(folder, 'Removing cover…', `Removed the cover of “${folder.name}”`, () => api.removeCover(folder.id))
      },
    }
  }, [qc])
}
