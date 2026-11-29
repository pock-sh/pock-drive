import { prefersDerivedPreview } from '../../lib/aec'
import { isDatabaseFile } from '../../lib/database'
import { rendererFor, type Renderer } from '../../lib/preview'
import type { ViewerFile } from '../types'

// Which built-in viewer a file gets: the rules the preview used before the
// registry, unchanged and in the same order, so each built-in is one registry
// entry and exactly one of them matches a file (no "view as" choice appears
// where there was none). New viewers match with their own rules instead.

export type BuiltinKind = Exclude<Renderer, 'none'> | 'database' | 'derived-image'

export function builtinKind(f: ViewerFile): BuiltinKind | null {
  const mime = f.rawMime
  // A SQLite file opens as a database in the big preview of a drive file when the drive has them on.
  if (f.surface === 'drive' && f.large && f.features.databases && f.kind === 'file' && isDatabaseFile(f.name, mime)) return 'database'
  const renderer = f.forced ?? rendererFor(f.kind, mime, f.name, { textAvailable: f.textAvailable, indexed: f.indexed })
  // HEIC, raw, TIFF, DXF/DWG: the worker's preview image, not the file itself.
  if (renderer !== 'pointcloud' && f.hasDerivatives && prefersDerivedPreview(f.name, mime)) return 'derived-image'
  return renderer === 'none' ? null : renderer
}

/** A match rule for one built-in. */
export function isBuiltin(kind: BuiltinKind) {
  return (f: ViewerFile) => builtinKind(f) === kind
}
