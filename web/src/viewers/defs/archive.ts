import { defineViewer, type ViewerFile } from '../types'
import { builtinKind } from './builtinKind'

// Archives open as their contents, read in the browser (zip, 7z, RAR, tar,
// tar.gz, gzip): nothing is unpacked on the server. The viewer tells the
// format by the file's first bytes; the extension only picks it as a candidate.

/** Extensions the archive viewer opens (a .tar.gz is "gz" here). */
export const ARCHIVE_EXTS = ['zip', '7z', 'rar', 'tar', 'tgz', 'taz', 'gz']

const ARCHIVE_MIMES = ['application/zip', 'application/x-zip-compressed', 'application/x-zip', 'application/x-7z-compressed', 'application/vnd.rar', 'application/x-rar-compressed', 'application/x-rar', 'application/x-tar', 'application/gzip', 'application/x-gzip', 'application/x-compressed-tar']

/** An archive, or a file with no extension whose type says it is one. Never a format built on zip. */
export function isArchiveFile(f: ViewerFile): boolean {
  return f.kind === 'file' && (ARCHIVE_EXTS.includes(f.ext) || (f.ext === '' && ARCHIVE_MIMES.includes(f.mime)))
}

/**
 * Formats that are zip archives inside. They keep their own viewer; when they
 * have one, "Archive" is offered next to it in the "View as" switch. Without
 * one they get the file card, not the archive (a .jar or .3mf is not "a zip"
 * to the person opening it).
 */
export const ZIP_CONTAINERS = ['docx', 'docm', 'dotx', 'xlsx', 'xlsm', 'xltx', 'pptx', 'pptm', 'potx', 'odt', 'ods', 'odp', 'odg', 'epub', 'usdz', '3mf', 'kmz', 'jar', 'war', 'apk', 'xpi', 'idml', 'sketch', 'pages', 'numbers', 'key', 'cbz', 'vsix', 'nupkg', 'whl']

const surfaces: ViewerFile['surface'][] = ['drive', 'share', 'embed']
const load = () => import('../archive/ArchiveViewer')

export default defineViewer({
  id: 'drive.archive',
  label: 'Archive',
  icon: 'archive',
  match: { test: isArchiveFile },
  // Above the built-ins: an archive whose MIME type says text (mislabelled on upload) still opens as an archive; if it isn't one, the host falls back to the next match.
  priority: 250,
  surfaces,
  small: 'picture',
  capabilities: { fullStage: true },
  load,
})

export const archiveContents = defineViewer({
  id: 'drive.archive-contents',
  label: 'Archive',
  icon: 'archive',
  match: { test: (f) => f.kind === 'file' && ZIP_CONTAINERS.includes(f.ext) && builtinKind(f) !== null },
  priority: 1,
  surfaces,
  small: 'skip',
  capabilities: { fullStage: true },
  load,
})
