import { extension } from '../../lib/format'
import type { ViewerRegistry } from '../registry'
import type { ViewerDefinition, ViewerFile } from '../types'
import { entryRefusal, PREVIEW_MAX_BYTES } from './extract'
import type { ArchiveEntry } from './types'

// What opening one entry does: preview it with one of the drive's own
// viewers (handed a Blob of the inflated bytes), offer it as a download, or
// refuse it. Only viewers that work from bytes alone, in the page, are used.

/** The drive viewers that can show an entry from its bytes. Everything else needs a drive file (derivatives, extracted text, the databases API). */
export const ENTRY_VIEWERS = ['drive.image', 'drive.markdown', 'drive.csv', 'drive.text', 'drive.audio', 'drive.video'] as const

/**
 * PDFs: an entry is a blob: URL, which has the drive's own origin, so it may
 * only be framed sandboxed; but browsers' PDF viewers don't run in a
 * sandboxed frame (Chromium's always counts as a blocked plugin there, and no
 * sandbox token lifts that), and the drive has no PDF renderer of its own.
 */
export const PDF_IN_ARCHIVE = 'PDFs inside an archive aren’t shown here: the browser’s PDF viewer can’t run in the sandboxed frame an archive’s files open in.'

/** Never run or drawn from an archive: shown as text instead (the page's origin must not render them). */
const AS_TEXT = new Set(['html', 'htm', 'xhtml', 'xht', 'shtml', 'svg', 'js', 'mjs', 'cjs', 'hta', 'mht', 'mhtml', 'xsl', 'xslt', 'php'])

/** Archives inside the archive: never opened automatically. */
const ARCHIVES = new Set(['zip', '7z', 'rar', 'tar', 'gz', 'tgz', 'bz2', 'tbz2', 'xz', 'txz', 'zst', 'lz', 'lzma', 'cab', 'jar', 'war', 'apk', 'svgz', 'iso', 'dmg'])

/** The Blob type each previewable extension gets (fixed here, never taken from the archive). */
const MIME: Record<string, string> = {
  png: 'image/png',
  jpg: 'image/jpeg',
  jpeg: 'image/jpeg',
  gif: 'image/gif',
  webp: 'image/webp',
  avif: 'image/avif',
  bmp: 'image/bmp',
  ico: 'image/x-icon',
  mp3: 'audio/mpeg',
  wav: 'audio/wav',
  m4a: 'audio/mp4',
  aac: 'audio/aac',
  flac: 'audio/flac',
  ogg: 'audio/ogg',
  mp4: 'video/mp4',
  m4v: 'video/mp4',
  mov: 'video/quicktime',
  webm: 'video/webm',
}
const TEXT_MIME = 'text/plain;charset=utf-8'

/** What a viewer that can't work from bytes needs, in words. */
const NEEDS_DRIVE: Record<string, string> = {
  'drive.extracted': 'Document previews',
  'drive.derived-image': 'Previews of this image type',
  'drive.database': 'Database previews',
  'drive.project': 'Project pages',
  'drive.model.gltf': '3D previews',
  'drive.model.native': '3D previews',
  'drive.pointcloud': 'Point-cloud previews',
}

export type EntryPlan =
  | { kind: 'preview'; viewer: ViewerDefinition; mime: string; note?: string }
  | { kind: 'download'; reason: string }
  | { kind: 'refused'; reason: string }

/** The entry as a matcher sees it: a file on a share page (no derivatives, no extracted text, no node). */
export function entryFile(name: string, size: number, surface: ViewerFile['surface'] = 'share', drive = false): ViewerFile {
  return { kind: 'file', name, ext: extension(name), mime: '', rawMime: '', size, signature: null, surface, large: true, features: {}, textAvailable: drive, hasDerivatives: drive }
}

export function planEntry(e: ArchiveEntry, registry: ViewerRegistry): EntryPlan {
  const refusal = entryRefusal(e)
  if (refusal) return { kind: 'refused', reason: refusal.message }
  const name = e.segments[e.segments.length - 1] ?? ''
  const ext = extension(name)
  if (ARCHIVES.has(ext)) return { kind: 'download', reason: 'Archives inside an archive aren’t opened automatically.' }
  if (e.size > PREVIEW_MAX_BYTES) return { kind: 'download', reason: 'Entries over 200 MB aren’t previewed in the browser.' }
  if (ext === 'pdf') return { kind: 'download', reason: PDF_IN_ARCHIVE }
  if (AS_TEXT.has(ext)) {
    const text = registry.get('drive.text')
    if (text) return { kind: 'preview', viewer: text, mime: TEXT_MIME, note: 'Shown as text: pages, drawings and scripts from an archive are never run here.' }
  }
  const allowed = (d: ViewerDefinition) => (ENTRY_VIEWERS as readonly string[]).includes(d.id)
  const def = registry.resolve(entryFile(name, e.size)).candidates.find(allowed)
  if (def) {
    const textual = def.id === 'drive.text' || def.id === 'drive.markdown' || def.id === 'drive.csv'
    const mime = textual ? TEXT_MIME : MIME[ext]
    if (mime) return { kind: 'preview', viewer: def, mime }
  }
  // Would a drive file of this type show? Then say what it needs.
  const inDrive = registry.resolve(entryFile(name, e.size, 'drive', true)).candidates.find((d) => NEEDS_DRIVE[d.id])
  if (inDrive) return { kind: 'download', reason: `${NEEDS_DRIVE[inDrive.id]} need the file in the drive, not inside an archive.` }
  return { kind: 'download', reason: 'There’s no preview for this kind of file.' }
}
