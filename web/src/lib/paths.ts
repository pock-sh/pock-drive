// Path URLs and the editable path bar.
//
// Drive folders live at /drive/<segment>/<segment>, each segment URL-encoded
// (spaces as %20). The drive root stays at "/". Pure helpers: no React, no
// fetching.
import type { PathSegment } from '../api/types'

/** Where a typed or pasted path points in the drive: segments are plain names (decoded). */
export interface PathTarget {
  segments: string[]
}

export type ParsedPath = { ok: true; target: PathTarget } | { ok: false; error: string }

const enc = (s: string) => encodeURIComponent(s)

/** "%20" → " "; a malformed escape keeps the text as typed. */
function decodeSegment(s: string): string {
  try {
    return decodeURIComponent(s)
  } catch {
    return s
  }
}

/** The URL of a drive folder from its names under the root ([] is the root). */
export function driveUrl(segments: readonly string[]): string {
  return segments.length === 0 ? '/' : `/drive/${segments.map(enc).join('/')}`
}

/** "/a/b/" → ["a", "b"]; empty segments dropped. */
export function splitPath(path: string): string[] {
  return path.split('/').filter((s) => s !== '')
}

/** ["a", "b"] → "/a/b"; [] → "/". */
export function joinPath(segments: readonly string[]): string {
  return `/${segments.join('/')}`
}

export function parentPath(path: string): string {
  const s = splitPath(path)
  return joinPath(s.slice(0, -1))
}

export function baseName(path: string): string {
  const s = splitPath(path)
  return s[s.length - 1] ?? ''
}

/** A child path: joinChild("/a", "b c") → "/a/b c". */
export function joinChild(folder: string, name: string): string {
  return joinPath([...splitPath(folder), name])
}

function checkSegments(segments: string[]): ParsedPath {
  if (segments.some((s) => s === '.' || s === '..')) return { ok: false, error: '“.” and “..” can’t be used in a path.' }
  if (segments.some((s) => s.includes('\\'))) return { ok: false, error: 'Use / between folders, not \\.' }
  return { ok: true, target: { segments } }
}

/** Split an already-URL-shaped path (/drive/…) into decoded names. */
function urlSegments(rest: string): string[] {
  return rest
    .split('/')
    .filter((s) => s !== '')
    .map(decodeSegment)
}

/**
 * The location's pathname as a target, or null when it's another page.
 * "/" and "/drive" are the drive root.
 */
export function locationTarget(pathname: string): PathTarget | null {
  if (pathname === '/' || pathname === '') return { segments: [] }
  const m = /^\/drive(?:\/(.*))?$/.exec(pathname)
  if (!m) return null
  return { segments: urlSegments(m[1] ?? '') }
}

/**
 * What someone typed or pasted in the path bar:
 * - a drive path, "/Projects/435 Bourke" (taken literally: a name may hold "%")
 * - the drive's own URLs, "/drive/Projects/435%20Bourke" (decoded)
 * - a full https URL of this app (its path is used)
 * - a path in the mounted drive: Finder's "/Volumes/dav/Projects", Windows'
 *   "W:\Projects" or "\\drive.pock.example@SSL\dav\Projects"
 */
export function parsePathInput(raw: string): ParsedPath {
  const input = raw.trim()
  if (!input) return { ok: false, error: 'Type a path, like /Projects' }

  const mounted = mountSegments(input)
  if (mounted) return checkSegments(mounted)

  let p = input
  const web = /^https?:\/\/[^/]+(\/[^?#]*)?/i.exec(input)
  if (web) p = web[1] ?? '/'
  else if (/^[a-z][a-z0-9+.-]*:\/\//i.test(input)) return { ok: false, error: 'Use a drive path, like /Projects.' }

  if (!p.startsWith('/')) p = `/${p}`
  const m = /^\/drive(\/.*)?$/i.exec(p)
  if (m) return checkSegments(urlSegments(m[1] ?? ''))
  // A pasted web URL is encoded; a typed drive path is literal.
  return checkSegments(web ? urlSegments(p) : splitPath(p))
}

/** The names under the mount's root in a Finder or Windows path to the WebDAV share, or null. */
function mountSegments(input: string): string[] | null {
  const m =
    /^\/Volumes\/dav(?:-\d+)?(?=\/|$)(.*)$/.exec(input) ??
    /^[a-z]:(?=[\\/]|$)(.*)$/i.exec(input) ??
    /^\\\\[^\\/]+(?:\\DavWWWRoot)?\\dav(?=[\\/]|$)(.*)$/i.exec(input)
  return m ? m[1]!.split(/[\\/]/).filter((s) => s !== '') : null
}

/** What the path bar shows when it turns editable. */
export function editText(target: PathTarget): string {
  return joinPath(target.segments)
}

// --- breadcrumbs -------------------------------------------------------------

export interface Crumb {
  key: string
  label: string
  /** Absent for folders the viewer can't open. */
  href?: string
  /** Drive folder id (a move drop target). */
  driveId?: string
  current?: boolean
}

/**
 * Drive crumbs from GET /nodes/{id}: `path` is root→parent (hidden folders
 * come as {id:null}), then the folder itself. Past a hidden folder the names
 * aren't known, so later links use the folder's permalink (/f/<id>).
 */
export function driveCrumbs(path: readonly PathSegment[], folder: { id: string; name: string } | null, rootId: string): Crumb[] {
  const out: Crumb[] = [{ key: 'drive', label: 'Drive', href: '/', driveId: rootId, current: !folder || folder.id === rootId }]
  if (!folder || folder.id === rootId) return out
  const names: string[] = []
  let known = true
  const segs = path[0] && (path[0].id === rootId || path[0].id === null) ? path.slice(1) : path
  segs.forEach((seg, i) => {
    if (!seg.id) {
      known = false
      out.push({ key: `hidden-${i}`, label: seg.name || '…' })
      return
    }
    names.push(seg.name)
    out.push({ key: seg.id, label: seg.name, driveId: seg.id, href: known ? driveUrl(names) : `/f/${seg.id}` })
  })
  names.push(folder.name)
  out.push({ key: folder.id, label: folder.name, driveId: folder.id, href: known ? driveUrl(names) : `/f/${folder.id}`, current: true })
  return out
}

/** The canonical URL of a drive folder, or null when a folder above it is hidden. */
export function driveFolderUrl(path: readonly PathSegment[], folder: { id: string; name: string; parent_id: string | null }, rootId: string): string | null {
  if (folder.id === rootId || !folder.parent_id) return '/'
  const segs = path[0] && (path[0].id === rootId || path[0].id === null) ? path.slice(1) : path
  if (segs.some((s) => !s.id)) return null
  return driveUrl([...segs.map((s) => s.name), folder.name])
}

/** The URL of an item named `name` in the folder at `folderUrl` (a drive path URL, "/" for the root). */
export function childUrl(folderUrl: string, name: string): string {
  const segs = locationTarget(folderUrl)?.segments ?? []
  return driveUrl([...segs, name])
}

/** The URL of the folder an item is in, from its root→parent `path`; null past a hidden folder. */
export function driveParentUrl(path: readonly PathSegment[], rootId: string): string | null {
  const segs = path[0] && (path[0].id === rootId || path[0].id === null) ? path.slice(1) : path
  if (segs.some((s) => !s.id)) return null
  return driveUrl(segs.map((s) => s.name))
}
