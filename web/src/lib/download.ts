import { downloadUrl, multiZipUrl, zipUrl } from '../api/client'
import type { DriveNode } from '../api/types'

export type DownloadPlan = { kind: 'none' } | { kind: 'file'; url: string } | { kind: 'zip'; url: string }

type Downloadable = Pick<DriveNode, 'id' | 'kind' | 'can'> & { target?: Downloadable | null }

/** Shortcuts download what they point at; broken ones drop out. */
function resolved<T extends Downloadable>(nodes: readonly T[]): Downloadable[] {
  return nodes.flatMap((n) => (n.kind === 'shortcut' ? (n.target ? [n.target] : []) : [n]))
}

/**
 * What "Download" does for a selection: one file downloads as itself, one
 * folder or several items as a zip the server streams. Items the caller can't
 * read are left out (the server would skip them anyway).
 */
export function downloadPlan(nodes: readonly Downloadable[], zipName?: string): DownloadPlan {
  const list = resolved(nodes).filter((n) => n.can.read)
  if (list.length === 0) return { kind: 'none' }
  if (list.length === 1) {
    const n = list[0]!
    return n.kind === 'file' ? { kind: 'file', url: downloadUrl(n.id) } : { kind: 'zip', url: zipUrl(n.id) }
  }
  return { kind: 'zip', url: multiZipUrl(list.map((n) => n.id), zipName) }
}

/**
 * Can this selection download at all? Generated entries aren't zipped: a
 * generated file downloads on its own, a generated folder or a selection with
 * one in it doesn't (the action is left out rather than failing).
 */
export function downloadable(nodes: readonly Pick<DriveNode, 'kind' | 'generated'>[]): boolean {
  if (!nodes.some((n) => n.generated)) return true
  return nodes.length === 1 && nodes[0]!.kind === 'file'
}

/** Menu/button label for the same plan. */
export function downloadLabel(nodes: readonly (Pick<DriveNode, 'kind'> & { target?: Pick<DriveNode, 'kind'> | null })[]): string {
  if (nodes.length === 1) {
    const n = nodes[0]!
    const kind = n.kind === 'shortcut' ? n.target?.kind : n.kind
    return kind === 'folder' ? 'Download as zip' : 'Download'
  }
  return `Download ${nodes.length} items as zip`
}
