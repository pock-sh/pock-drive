import type { BaseRole, DriveEvent, ItemRole, NodeKind } from '../api/types'

const UNITS = ['B', 'KB', 'MB', 'GB', 'TB', 'PB']

/** Binary sizes with decimal-ish labels, the way Finder/Dropbox show them. */
export function formatBytes(bytes: number | null | undefined): string {
  if (bytes === null || bytes === undefined || !Number.isFinite(bytes) || bytes < 0) return '—'
  if (bytes < 1024) return `${bytes} B`
  let v = bytes
  let i = 0
  while (v >= 1024 && i < UNITS.length - 1) {
    v /= 1024
    i++
  }
  const digits = v >= 100 ? 0 : v >= 10 ? 1 : 1
  return `${v.toFixed(digits).replace(/\.0$/, '')} ${UNITS[i]}`
}

/** A size to two significant figures, for estimates: "~120 MB" rather than "118 MB". */
export function formatBytesRough(bytes: number | null | undefined): string {
  if (bytes === null || bytes === undefined || !Number.isFinite(bytes) || bytes < 0) return '—'
  let v = bytes
  let i = 0
  while (v >= 1024 && i < UNITS.length - 1) {
    v /= 1024
    i++
  }
  return `${v === 0 ? 0 : Number(v.toPrecision(2))} ${UNITS[i]}`
}

export function formatCount(n: number | null | undefined): string {
  if (n === null || n === undefined || !Number.isFinite(n)) return '—'
  return new Intl.NumberFormat('en-AU').format(n)
}

/** A count the server may have capped: "1,000+" when there are more. */
export function countText(n: number, more?: boolean): string {
  return `${formatCount(n)}${more ? '+' : ''}`
}

const MIN = 60_000
const HOUR = 60 * MIN
const DAY = 24 * HOUR

/** "just now", "5 min ago", "3 h ago", "Yesterday", "Mon", "12 Mar", "12 Mar 2024". */
/**
 * How long ago (or until) a time is. Pass `{ past: true }` for a time
 * something happened: a server clock a little ahead of this one can put it
 * up to five minutes in the future, which reads as "just now", not "in 1 min".
 * Leave it off for expiries and other times that really are ahead.
 */
export function formatRelative(iso: string | null | undefined, now: Date = new Date(), opts: { past?: boolean } = {}): string {
  if (!iso) return '—'
  const d = new Date(iso)
  if (Number.isNaN(d.getTime())) return '—'
  const diff = now.getTime() - d.getTime()
  if (opts.past && diff < 0 && diff > -CLOCK_SKEW) return 'just now'
  if (diff < 0) {
    // Future dates (expiries): "in 3 days"
    const ahead = -diff
    if (ahead < HOUR) return `in ${Math.max(1, Math.round(ahead / MIN))} min`
    if (ahead < DAY) return `in ${Math.round(ahead / HOUR)} h`
    const days = Math.round(ahead / DAY)
    return days === 1 ? 'tomorrow' : `in ${days} days`
  }
  if (diff < 45_000) return 'just now'
  if (diff < HOUR) return `${Math.max(1, Math.round(diff / MIN))} min ago`
  if (diff < DAY && sameDay(d, now)) return `${Math.round(diff / HOUR)} h ago`
  const yesterday = new Date(now)
  yesterday.setDate(now.getDate() - 1)
  if (sameDay(d, yesterday)) return 'Yesterday'
  if (diff < 6 * DAY) return d.toLocaleDateString('en-AU', { weekday: 'short' })
  if (d.getFullYear() === now.getFullYear()) return d.toLocaleDateString('en-AU', { day: 'numeric', month: 'short' })
  return d.toLocaleDateString('en-AU', { day: 'numeric', month: 'short', year: 'numeric' })
}

/** How far ahead a past event's time may be and still be clock drift. */
const CLOCK_SKEW = 5 * 60_000

function sameDay(a: Date, b: Date) {
  return a.getFullYear() === b.getFullYear() && a.getMonth() === b.getMonth() && a.getDate() === b.getDate()
}

/** A calendar day with its year: "3 Nov 2026". */
export function formatDate(iso: string | null | undefined): string {
  if (!iso) return '—'
  const d = new Date(iso)
  if (Number.isNaN(d.getTime())) return '—'
  return d.toLocaleDateString('en-AU', { day: 'numeric', month: 'short', year: 'numeric' })
}

export function formatDateTime(iso: string | null | undefined): string {
  if (!iso) return '—'
  const d = new Date(iso)
  if (Number.isNaN(d.getTime())) return '—'
  return d.toLocaleString('en-AU', {
    day: 'numeric',
    month: 'short',
    year: 'numeric',
    hour: 'numeric',
    minute: '2-digit',
  })
}

export function plural(n: number, one: string, many = `${one}s`) {
  return `${formatCount(n)} ${n === 1 ? one : many}`
}

/** Split "Plans v2.final.pdf" into ["Plans v2.final", ".pdf"]. Dotfiles keep their name. */
export function splitName(name: string): [string, string] {
  const i = name.lastIndexOf('.')
  if (i <= 0 || i === name.length - 1) return [name, '']
  return [name.slice(0, i), name.slice(i)]
}

export function extension(name: string): string {
  return splitName(name)[1].slice(1).toLowerCase()
}

export type FileKind =
  | 'folder'
  | 'image'
  | 'pdf'
  | 'video'
  | 'audio'
  | 'text'
  | 'code'
  | 'sheet'
  | 'doc'
  | 'slides'
  | 'archive'
  | 'model'
  | 'pointcloud'
  | 'cad'
  | 'file'

const EXT_KIND: Record<string, FileKind> = {
  pdf: 'pdf',
  png: 'image', jpg: 'image', jpeg: 'image', gif: 'image', webp: 'image', avif: 'image', svg: 'image', heic: 'image', tif: 'image', tiff: 'image', bmp: 'image', exr: 'image', hdr: 'image', psd: 'image',
  mp4: 'video', mov: 'video', m4v: 'video', webm: 'video', mkv: 'video', avi: 'video',
  mp3: 'audio', wav: 'audio', m4a: 'audio', aac: 'audio', flac: 'audio', ogg: 'audio',
  txt: 'text', md: 'text', csv: 'sheet', tsv: 'sheet', log: 'text', rtf: 'doc',
  json: 'code', yaml: 'code', yml: 'code', xml: 'code', html: 'code', css: 'code', js: 'code', ts: 'code', py: 'code', go: 'code', sh: 'code', toml: 'code', sql: 'code',
  xls: 'sheet', xlsx: 'sheet', numbers: 'sheet', ods: 'sheet',
  doc: 'doc', docx: 'doc', pages: 'doc', odt: 'doc',
  ppt: 'slides', pptx: 'slides', key: 'slides', odp: 'slides',
  zip: 'archive', rar: 'archive', '7z': 'archive', tar: 'archive', gz: 'archive', tgz: 'archive',
  usd: 'model', usda: 'model', usdc: 'model', usdz: 'model', glb: 'model', gltf: 'model', obj: 'model', fbx: 'model', blend: 'model', '3dm': 'model', skp: 'model', max: 'model', c4d: 'model',
  e57: 'pointcloud', las: 'pointcloud', laz: 'pointcloud', ply: 'pointcloud', splat: 'pointcloud', spz: 'pointcloud', ksplat: 'pointcloud',
  dwg: 'cad', dxf: 'cad', rvt: 'cad', rfa: 'cad', ifc: 'cad', pln: 'cad', step: 'cad', stp: 'cad', nwd: 'cad',
}

export function fileKind(kind: NodeKind, mime: string | null | undefined, name: string): FileKind {
  if (kind === 'folder') return 'folder'
  const byExt = EXT_KIND[extension(name)]
  if (byExt) return byExt
  const m = (mime ?? '').toLowerCase()
  if (m === 'application/pdf') return 'pdf'
  if (m.startsWith('image/')) return 'image'
  if (m.startsWith('video/')) return 'video'
  if (m.startsWith('audio/')) return 'audio'
  if (m.startsWith('model/')) return 'model'
  if (m.includes('zip') || m.includes('compressed') || m.includes('x-tar')) return 'archive'
  if (m.includes('spreadsheet') || m.includes('excel') || m === 'text/csv') return 'sheet'
  if (m.includes('presentation') || m.includes('powerpoint')) return 'slides'
  if (m.includes('wordprocessing') || m.includes('msword')) return 'doc'
  if (m === 'application/json' || m.includes('javascript') || m.includes('xml') || m.includes('yaml')) return 'code'
  if (m.startsWith('text/')) return 'text'
  return 'file'
}

export const KIND_LABEL: Record<FileKind, string> = {
  folder: 'Folder',
  image: 'Image',
  pdf: 'PDF document',
  video: 'Video',
  audio: 'Audio',
  text: 'Text',
  code: 'Code',
  sheet: 'Spreadsheet',
  doc: 'Document',
  slides: 'Presentation',
  archive: 'Archive',
  model: '3D model',
  pointcloud: 'Point cloud',
  cad: 'Drawing',
  file: 'File',
}

/** Formats whose kind alone undersells them ("Drawing" for a Revit family). */
const FORMAT_LABEL: Record<string, string> = {
  e57: 'E57 point cloud', las: 'LAS point cloud', laz: 'LAZ point cloud', ply: 'PLY', splat: 'Gaussian splats', spz: 'Gaussian splats', ksplat: 'Gaussian splats',
  rfa: 'Revit family',
  rvt: 'Revit project',
  rte: 'Revit template',
  rft: 'Revit family template',
  ifc: 'IFC model',
  usd: 'USD model',
  usda: 'USD model',
  usdc: 'USD model',
  usdz: 'USD model',
}

/** What the details panel calls a file: its format when that says more than its kind. */
export function kindLabel(kind: NodeKind, mime: string | null | undefined, name: string): string {
  return (kind === 'file' && FORMAT_LABEL[extension(name)]) || KIND_LABEL[fileKind(kind, mime, name)]
}

export type PreviewKind ='image' | 'pdf' | 'video' | 'audio' | 'text' | 'pointcloud' | null

/** What the browser can render directly from the signed URL. */
export function previewKind(kind: NodeKind, mime: string, name: string): PreviewKind {
  const k = fileKind(kind, mime, name)
  const ext = extension(name)
  if (kind === 'file' && ['e57', 'las', 'laz', 'ply', 'splat', 'spz', 'ksplat'].includes(ext)) return 'pointcloud'
  if (k === 'image') return ['psd', 'exr', 'hdr', 'tif', 'tiff', 'heic'].includes(ext) ? null : 'image'
  if (k === 'pdf') return 'pdf'
  if (k === 'video') return ['mkv', 'avi'].includes(ext) ? null : 'video'
  if (k === 'audio') return 'audio'
  if (k === 'text' || k === 'code' || ext === 'csv' || ext === 'tsv') return 'text'
  return null
}

export const ROLE_LABEL: Record<ItemRole, string> = {
  viewer: 'Viewer',
  contributor: 'Contributor',
  editor: 'Editor',
  manager: 'Manager',
}

export const ROLE_HINT: Record<ItemRole, string> = {
  viewer: 'Can view, download and search',
  contributor: 'Can also upload new files',
  editor: 'Can also edit, rename, move and delete',
  manager: 'Can also share and change access',
}

export const ROLES: ItemRole[] = ['viewer', 'contributor', 'editor', 'manager']

export const BASE_ROLE_LABEL: Record<BaseRole, string> = { admin: 'Admin', member: 'Member', guest: 'Guest' }

const ROLE_RANK: Record<ItemRole, number> = { viewer: 0, contributor: 1, editor: 2, manager: 3 }

/** Rule 4: the base role caps the item role. A Guest granted Manager acts as Editor. */
export function cappedRole(role: ItemRole, baseRole: BaseRole | undefined): ItemRole {
  if (baseRole === 'guest' && ROLE_RANK[role] > ROLE_RANK.editor) return 'editor'
  return role
}

export function roleAtLeast(role: ItemRole, min: ItemRole) {
  return ROLE_RANK[role] >= ROLE_RANK[min]
}

/** Turn a search snippet locator into a short chip label. */
export function locatorLabel(locator: Record<string, unknown> | null | undefined): string | null {
  if (!locator) return null
  const num = (k: string) => (typeof locator[k] === 'number' ? (locator[k] as number) : typeof locator[k] === 'string' ? Number(locator[k]) : NaN)
  if (Number.isFinite(num('page'))) return `Page ${num('page')}`
  if (Number.isFinite(num('slide'))) return `Slide ${num('slide')}`
  for (const k of ['seconds', 'time', 'start', 't']) {
    if (Number.isFinite(num(k))) return `At ${formatDuration(num(k))}`
  }
  if (typeof locator.sheet === 'string') return `Sheet ${locator.sheet}`
  if (Number.isFinite(num('line'))) return `Line ${num('line')}`
  if (Number.isFinite(num('row'))) return `Row ${num('row')}`
  // Anything else (a character or paragraph offset, a filename marker) is
  // the extractor's bookkeeping and tells a reader nothing.
  return null
}

/**
 * The short citation for a search snippet or passage: "p. 12", "Slide 4",
 * "Sheet Costs, row 12", "1:23". Null when the position means nothing to a
 * reader (a character or paragraph offset).
 */
export function citeLabel(locator: Record<string, unknown> | null | undefined): string | null {
  if (!locator) return null
  const num = (k: string) => (typeof locator[k] === 'number' ? (locator[k] as number) : typeof locator[k] === 'string' ? Number(locator[k]) : NaN)
  if (Number.isFinite(num('page'))) return `p. ${num('page')}`
  if (Number.isFinite(num('slide'))) return `Slide ${num('slide')}`
  for (const k of ['seconds', 'time', 'start', 't']) {
    if (Number.isFinite(num(k))) return formatDuration(num(k))
  }
  if (typeof locator.sheet === 'string') return Number.isFinite(num('row')) && num('row') > 1 ? `Sheet ${locator.sheet}, row ${num('row')}` : `Sheet ${locator.sheet}`
  if (Number.isFinite(num('line'))) return `Line ${num('line')}`
  return null
}

export type RelevanceLevel = 'strong' | 'good' | 'weak'

/** How a search hit's absolute relevance (0-1) reads; bands match docs/search.md. */
export function relevanceLevel(relevance: number | undefined): { level: RelevanceLevel; label: string } | null {
  if (relevance === undefined || !(relevance > 0)) return null
  if (relevance >= 0.7) return { level: 'strong', label: 'Strong match' }
  if (relevance >= 0.4) return { level: 'good', label: 'Good match' }
  return { level: 'weak', label: 'Partial match' }
}

/** Fragment to deep-link a preview to a locator (#page=3 for PDF, #t=83 for media). */
export function locatorFragment(locator: Record<string, unknown> | null | undefined): string {
  if (!locator) return ''
  if (typeof locator.page === 'number') return `page=${locator.page}`
  for (const k of ['seconds', 'time', 'start', 't']) {
    if (typeof locator[k] === 'number') return `t=${Math.floor(locator[k] as number)}`
  }
  return ''
}

/** A video shot or an audio window that matched a search: no words, a time and maybe a still. */
export interface MediaMatch {
  kind: 'video' | 'audio'
  /** "Scene 0:42–0:48", "Sound 1:00–1:30". */
  label: string
  /** Where the player starts: "0:42" (empty without a start). */
  at: string
  /** The shot's still: its frame-<S> derivative. */
  frame: number | null
  /** Opens the player at the start ("t=42"); empty without a start. */
  fragment: string
}

/** "0:42–0:48"; just "0:42" without a later end. The end rounds up so a shot's last second shows. */
export function formatTimeRange(start: number, end?: number | null): string {
  if (typeof end !== 'number' || !(Math.ceil(end) > Math.floor(start))) return formatDuration(start)
  return `${formatDuration(start)}–${formatDuration(Math.ceil(end))}`
}

/** What a video or audio search snippet shows in place of text; null for text snippets. */
export function mediaMatch(snippet: { modality?: string; locator: Record<string, unknown> | null | undefined }): MediaMatch | null {
  const kind = snippet.modality
  if (kind !== 'video' && kind !== 'audio') return null
  const loc = snippet.locator ?? {}
  const num = (k: string) => (typeof loc[k] === 'number' && Number.isFinite(loc[k]) ? (loc[k] as number) : null)
  const start = num('start')
  const end = num('end')
  const frame = num('frame')
  const at = start === null ? '' : formatDuration(start)
  const word = kind === 'video' ? 'Scene' : 'Sound'
  return {
    kind,
    label: start === null ? word : `${word} ${formatTimeRange(start, end)}`,
    at,
    frame: kind === 'video' && frame !== null && frame >= 0 ? Math.floor(frame) : null,
    fragment: locatorFragment(loc),
  }
}

export function formatDuration(totalSeconds: number): string {
  const s = Math.max(0, Math.floor(totalSeconds))
  const h = Math.floor(s / 3600)
  const m = Math.floor((s % 3600) / 60)
  const sec = s % 60
  const pad = (n: number) => String(n).padStart(2, '0')
  return h > 0 ? `${h}:${pad(m)}:${pad(sec)}` : `${m}:${pad(sec)}`
}

const CHANNEL_LABEL: Record<string, string> = {
  web: 'Web',
  api: 'API',
  mcp: 'MCP',
  link: 'Share link',
  mount: 'Mounted drive',
  system: 'System',
}

export function channelLabel(c: string) {
  return CHANNEL_LABEL[c] ?? c
}

function str(v: unknown): string | null {
  return typeof v === 'string' && v ? v : typeof v === 'number' ? String(v) : null
}

/** `“a”, “b”, “c” and 2 more`: a tagging event's tags, kept short. */
function tagList(v: unknown): string {
  const tags = Array.isArray(v) ? v.filter((t): t is string => typeof t === 'string') : []
  const shown = tags.slice(0, 3).map((t) => `“${t}”`)
  return tags.length > 3 ? `${shown.join(', ')} and ${tags.length - 3} more` : shown.join(', ')
}

function changedCount(v: unknown): string {
  return typeof v === 'number' ? ` (${v} ${v === 1 ? 'item' : 'items'})` : ''
}

/**
 * One-line description of an event, without the actor (the UI renders the
 * actor separately). Event `data` payloads aren't specified in the contract,
 * so the common keys are read defensively and the type is the fallback.
 */
export function describeEvent(e: Pick<DriveEvent, 'type' | 'data' | 'node_name'>, opts: { withNode?: boolean } = {}): string {
  const d = e.data ?? {}
  const node = opts.withNode && e.node_name ? ` ${e.node_name}` : ''
  const principal = str(d.principal_name) ?? str((d.principal as { name?: string } | undefined)?.name) ?? (d.principal_type === 'all_staff' ? 'All staff' : null)
  const role = str(d.role)
  switch (e.type) {
    case 'folder.sealed':
      return `sealed${node || ' this folder'}`
    case 'folder.unsealed':
      return `unsealed${node || ' this folder'}`
    case 'folder.created':
      return `created folder${node}`
    case 'file.created':
      return `uploaded${node}`
    case 'file.updated': {
      const v = str(d.version) ?? str(d.number) ?? str(d.version_number)
      return `uploaded a new version${v ? ` (v${v})` : ''}${node ? ` of${node}` : ''}`
    }
    case 'node.renamed': {
      const from = str(d.from) ?? str(d.old_name)
      const to = str(d.to) ?? str(d.name) ?? str(d.new_name)
      return from && to ? `renamed “${from}” to “${to}”` : `renamed${node}`
    }
    case 'node.moved': {
      const to = str(d.to_name) ?? str(d.parent_name)
      return `moved${node}${to ? ` to ${to}` : ''}`
    }
    case 'shortcut.retargeted': {
      // The server names a target only for people who can open it.
      const named = (id: unknown, name: unknown) => (str(name) ? `“${str(name)}”` : id ? 'an item you can’t open' : null)
      const to = named(d.to_target_id, d.to_name) ?? 'another item'
      const from = named(d.from_target_id, d.from_name)
      return `pointed${node || ' this shortcut'} at ${to}${from ? ` instead of ${from}` : ''}`
    }
    case 'node.copied': {
      const files = Number(d.files ?? 0)
      return `made${node || ' this'} as a copy${files > 1 ? ` (${files} files)` : ''}`
    }
    case 'node.trashed':
      return `moved${node || ' this'} to trash`
    case 'node.restored':
      return `restored${node}`
    case 'node.purged':
      return `deleted${node} permanently`
    case 'node.restricted':
      return `restricted access to${node || ' this folder'}`
    case 'node.unrestricted':
      return `removed the restriction on${node || ' this folder'}`
    case 'node.managed':
      return `${d.previous ? 'took over managing' : 'started managing'}${node || ' this file'}`
    case 'node.unmanaged': {
      const by = str((d.managed_by as { name?: string } | undefined)?.name)
      return `stopped${node || ' this file'} being managed${by ? ` by ${by}` : ''}`
    }
    case 'node.managed_override': {
      const by = str((d.managed_by as { name?: string } | undefined)?.name)
      const act = str(d.action)
      return `overrode ${by ?? 'automation'}${act ? ` (${act})` : ''}${node ? ` on${node}` : ''}`
    }
    case 'folder.managed':
      return d.updated ? `changed the note on${node || ' this folder'}` : `started managing the structure of${node || ' this folder'}`
    case 'folder.unmanaged': {
      const by = str((d.managed_by as { name?: string } | undefined)?.name)
      return `stopped${by ? ` ${by}` : ' the service'} managing${node || ' this folder'}`
    }
    case 'node.tagged':
      return `tagged${node || ' this'} ${tagList(d.tags)}`.trimEnd()
    case 'node.untagged':
      return `removed ${tagList(d.tags) || 'tags'} from${node || ' this'}`
    case 'tags.renamed':
      return `renamed tag “${str(d.from) ?? '?'}” to “${str(d.to) ?? '?'}”${changedCount(d.changed)}`
    case 'tags.deleted': {
      const name = str(d.name) ?? '?'
      const value = str(d.value)
      return `deleted tag “${value ? `${name}:${value}` : name}”${changedCount(d.changed)}`
    }
    case 'archive.set': {
      const name = e.node_name ?? str(d.name)
      const what = name ? ` “${name}”` : ' this'
      return d.tier === 'deep' ? `moved${what} to deep archive` : `archived${what}`
    }
    case 'archive.restore_requested': {
      const name = e.node_name ?? str(d.name)
      return `asked to restore${name ? ` “${name}”` : ' this'}`
    }
    case 'archive.restored': {
      const name = e.node_name ?? str(d.name)
      return `${name ? `“${name}”` : 'This file'} was restored`
    }
    case 'archive.cleared': {
      const name = e.node_name ?? str(d.name)
      return `moved${name ? ` “${name}”` : ' this'} back to Standard`
    }
    case 'folder.archive_policy_set': {
      const name = e.node_name ?? str(d.name)
      return `changed archive settings on${name ? ` “${name}”` : ' this folder'}`
    }
    case 'tag_rule.changed':
      return `${d.deleted ? 'removed' : 'set'} the tag rule for “${str(d.prefix) ?? '?'}”`
    case 'access.granted':
      return `gave ${principal ?? 'someone'}${role ? ` ${role}` : ''} access${node ? ` to${node}` : ''}`
    case 'access.changed':
      return `changed ${principal ?? 'someone'}’s access${role ? ` to ${role}` : ''}${node ? ` on${node}` : ''}`
    case 'access.revoked':
      return `removed ${principal ?? 'someone'}’s access${node ? ` to${node}` : ''}`
    case 'link.created':
      return `created a ${str(d.mode) ?? ''}${str(d.mode) ? ' ' : ''}share link${node ? ` for${node}` : ''}`
    case 'link.revoked':
      return `revoked a share link${node ? ` for${node}` : ''}`
    case 'link.used':
      return `opened a share link${node ? ` for${node}` : ''}`
    case 'file.downloaded':
      return `downloaded${node}`
    case 'transform.write_back':
      return `${d.mode === 'capture' ? 'sent a change to' : 'tried to change'} a generated folder${node ? ` of${node}` : ''}`
    case 'file.indexed':
      return `indexed${node} for search`
    case 'file.previewed':
      return `previewed${node}`
    case 'folder.listed':
      return `opened${node || ' this folder'}`
    case 'search.performed':
      return `searched${str(d.q) ? ` for “${str(d.q)}”` : ''}`
    case 'auth.signed_in':
      return 'signed in'
    case 'token.created':
      return `created API token${str(d.name) ? ` “${str(d.name)}”` : ''}${str(d.service_name) ? ` for ${str(d.service_name)}` : ''}`
    case 'token.revoked':
      return `revoked API token${str(d.name) ? ` “${str(d.name)}”` : ''}${str(d.service_name) ? ` of ${str(d.service_name)}` : ''}`
    case 'service.created':
      return `created service account ${str(d.name) ?? ''}`.trim()
    case 'service.updated':
      return d.disabled === true
        ? `turned off service account ${str(d.name) ?? ''}`.trim()
        : d.disabled === false
          ? `turned on service account ${str(d.name) ?? ''}`.trim()
          : `updated service account ${str(d.name) ?? ''}`.trim()
    case 'folder.auto_thumbnail_set':
      return `${d.enabled ? 'turned on' : 'turned off'} the thumbnail.png cover${node ? ` for${node}` : ''}`
    case 'user.invited':
      return `invited ${str(d.email) ?? str(d.name) ?? 'someone'}`
    case 'user.updated':
      return `updated ${str(d.name) ?? str(d.email) ?? 'a person'}’s access`
    case 'user.removed':
      return `removed ${str(d.email) ?? str(d.name) ?? 'someone'}’s access`
    case 'group.created':
      return `created group ${str(d.name) ?? ''}`.trim()
    case 'group.updated':
      return `updated group ${str(d.name) ?? ''}`.trim()
    case 'group.deleted':
      return `deleted group ${str(d.name) ?? ''}`.trim()
    case 'webhook.created':
      return `added a webhook${node ? ` on${node}` : ''}`
    case 'webhook.deleted':
      return `removed a webhook${node ? ` from${node}` : ''}`
    default:
      return e.type.replace(/[._]/g, ' ')
  }
}

export const EVENT_TYPES = [
  'folder.created', 'folder.sealed', 'folder.unsealed', 'file.created', 'file.updated', 'node.renamed', 'node.moved', 'node.copied', 'shortcut.retargeted', 'node.trashed', 'node.restored',
  'node.purged', 'node.restricted', 'node.unrestricted', 'node.managed', 'node.unmanaged', 'node.managed_override', 'folder.managed', 'folder.unmanaged', 'node.tagged', 'node.untagged',
  'tags.renamed', 'tags.deleted', 'tag_rule.changed', 'archive.set', 'archive.restore_requested', 'archive.restored', 'archive.cleared',
  'folder.archive_policy_set', 'access.granted', 'access.changed', 'access.revoked',
  'link.created', 'link.revoked', 'link.used', 'file.downloaded', 'file.indexed', 'webhook.created', 'webhook.deleted',
  'user.updated', 'user.invited', 'user.removed', 'group.created', 'group.updated', 'group.deleted', 'auth.signed_in', 'token.created',
  'token.revoked', 'service.created', 'service.updated', 'folder.listed', 'file.previewed', 'search.performed',
  'transform.write_back',
] as const

export function actorName(e: Pick<DriveEvent, 'actor'>): string {
  switch (e.actor.kind) {
    case 'link':
      return e.actor.name ?? 'Someone with a share link'
    case 'system':
      return 'Pock Drive'
    case 'admin_override':
      return `${e.actor.name ?? 'An admin'} (admin override)`
    case 'service':
      return `${e.actor.name ?? 'A service'} (service)`
    default:
      return e.actor.name ?? 'Someone'
  }
}

export function initials(name: string | null | undefined): string {
  if (!name) return '?'
  // Letters only: "Harrison (admin)" → "HA", not "H(".
  const parts = name
    .replace(/\([^)]*\)/g, ' ')
    .split(/\s+/)
    .map((p) => p.replace(/[^\p{L}\p{N}]/gu, ''))
    .filter(Boolean)
  if (parts.length === 0) return '?'
  if (parts.length === 1) return parts[0]!.slice(0, 2).toUpperCase()
  return (parts[0]![0]! + parts[parts.length - 1]![0]!).toUpperCase()
}

/** Validate a single path segment the way a filesystem would. */
export function validateName(name: string): string | null {
  const n = name.trim()
  if (!n) return 'Enter a name.'
  if (n === '.' || n === '..') return 'That name is reserved.'
  if (/[/\\]/.test(n)) return 'Names can’t contain / or \\.'
  if (n.length > 255) return 'Names can be at most 255 characters.'
  return null
}

/** Convert a date input value (yyyy-mm-dd) to an end-of-day RFC 3339 timestamp. */
export function endOfDayIso(dateValue: string): string | undefined {
  if (!dateValue) return undefined
  const d = new Date(`${dateValue}T23:59:59`)
  if (Number.isNaN(d.getTime())) return undefined
  return d.toISOString()
}
