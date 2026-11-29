// The project page's data, read from a project database (OPRJ, schema level
// 1.x) by project.sql, as typed records. Everything in the file is untrusted:
// anyone who can upload can make a file that claims to be a project. So every
// value is checked here, strings are cut to a sane length, lists are capped,
// numbers must be finite, and nothing is ever rendered as HTML.

export type Storage = 'drive' | 's3' | 'https'

export interface Locator {
  storage: Storage
  nodeId: string | null
  versionId: string | null
  uri: string | null
}

export interface ProjectFloor {
  id: string
  name: string
  number: number | null
  sort: number | null
  position: number
  elevationM: number | null
  nla: number | null
  gfa: number | null
  band: { minY: number; maxY: number } | null
}

export interface ProjectSpace {
  id: string
  name: string
  position: number
  nla: number | null
  floors: string[]
}

export type DeliverableState = 'pendingCamera' | 'needsBinding' | 'needsPreflight' | 'ready' | 'retired'

export interface ProjectMedia extends Locator {
  id: string
  deliverableId: string
  role: string
  createdAt: string | null
  reviews: { stage: string; decision: string | null }[]
}

export interface ProjectDeliverable {
  id: string
  name: string
  kind: 'still' | 'tour' | 'other'
  purpose: string
  state: DeliverableState | 'unknown'
  position: number
  spaceId: string | null
  /** Newest first. */
  media: ProjectMedia[]
}

export interface ProjectReference extends Locator {
  key: string
  role: string
  name: string
  position: number
  floors: string[]
  spaces: string[]
}

export interface ProjectChange {
  revision: number
  type: string
  collection: string
  at: string | null
}

export interface ProjectPage {
  revision: number | null
  updatedAt: string | null
  name: string
  description: string | null
  grade: string | null
  areaSqm: number | null
  /** Address lines in order, empty parts left out. */
  address: string[]
  tags: string[]
  folderId: string | null
  model: (Locator & { sha256: string | null }) | null
  /** Top of the building first. */
  floors: ProjectFloor[]
  spaces: ProjectSpace[]
  deliverables: ProjectDeliverable[]
  references: ProjectReference[]
  changes: ProjectChange[]
}

export class NotAProjectError extends Error {
  constructor(message: string) {
    super(message)
    this.name = 'NotAProjectError'
  }
}

/** Longest string kept from the file. */
export const MAX_TEXT = 300
/** Most items of one kind kept from the file. */
export const MAX_ITEMS = 5000

type Obj = Record<string, unknown>

const isObj = (v: unknown): v is Obj => typeof v === 'object' && v !== null && !Array.isArray(v)

function str(v: unknown, max = MAX_TEXT): string | null {
  if (typeof v === 'number' && Number.isFinite(v)) return String(v)
  if (typeof v !== 'string') return null
  const t = v.trim()
  if (!t) return null
  return t.length > max ? `${t.slice(0, max - 1)}…` : t
}

function num(v: unknown): number | null {
  return typeof v === 'number' && Number.isFinite(v) ? v : null
}

function int(v: unknown, fallback = 0): number {
  const n = num(v)
  return n === null ? fallback : Math.trunc(n)
}

function list(v: unknown): unknown[] {
  // json() in SQL makes these arrays; a string here would be a JSON text that slipped through.
  if (typeof v === 'string') {
    try {
      v = JSON.parse(v)
    } catch {
      return []
    }
  }
  return Array.isArray(v) ? v.slice(0, MAX_ITEMS) : []
}

function obj(v: unknown): Obj | null {
  if (typeof v === 'string') {
    try {
      v = JSON.parse(v)
    } catch {
      return null
    }
  }
  return isObj(v) ? v : null
}

const STORAGE = new Set<Storage>(['drive', 's3', 'https'])
const STATES = new Set<DeliverableState>(['pendingCamera', 'needsBinding', 'needsPreflight', 'ready', 'retired'])
/** A drive id as the drive makes them (UUIDs); anything else is never put in a URL. */
const NODE_ID = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i

export function driveId(v: unknown): string | null {
  return typeof v === 'string' && NODE_ID.test(v) ? v.toLowerCase() : null
}

function locator(o: Obj): Locator | null {
  const storage = o.storage
  if (typeof storage !== 'string' || !STORAGE.has(storage as Storage)) return null
  return { storage: storage as Storage, nodeId: driveId(o.node_id), versionId: driveId(o.version_id), uri: str(o.uri, 2000) }
}

function ids(v: unknown): string[] {
  return list(v)
    .map((x) => str(x, 200))
    .filter((x): x is string => x !== null)
}

/** The project page from project.sql's one JSON value. Throws NotAProjectError when it isn't one at all. */
export function parseProject(raw: unknown): ProjectPage {
  const page = obj(raw)
  if (!page) throw new NotAProjectError('the file didn’t answer with project data')
  const manifest = obj(page.manifest)
  const project = obj(page.project)

  const bands = new Map<string, { minY: number; maxY: number }>()
  for (const b of list(page.bands)) {
    if (!isObj(b)) continue
    const id = str(b.floor_id, 200)
    const minY = num(b.min_y)
    const maxY = num(b.max_y)
    if (id && minY !== null && maxY !== null && minY < maxY && !bands.has(id)) bands.set(id, { minY, maxY })
  }
  const floors: ProjectFloor[] = []
  const seenFloors = new Set<string>()
  for (const f of list(page.floors)) {
    if (!isObj(f)) continue
    const id = str(f.id, 200)
    if (!id || seenFloors.has(id)) continue
    seenFloors.add(id)
    floors.push({
      id,
      name: str(f.name) ?? id,
      number: num(f.number),
      sort: num(f.sort),
      position: int(f.position),
      elevationM: num(f.elevation_m),
      nla: num(f.nla),
      gfa: num(f.gfa),
      band: bands.get(id) ?? null,
    })
  }
  floors.sort(floorOrder)

  const spaces: ProjectSpace[] = []
  const seenSpaces = new Set<string>()
  for (const s of list(page.spaces)) {
    if (!isObj(s)) continue
    const id = str(s.id, 200)
    if (!id || seenSpaces.has(id)) continue
    seenSpaces.add(id)
    spaces.push({ id, name: str(s.name) ?? id, position: int(s.position), nla: num(s.nla), floors: ids(s.floors) })
  }
  spaces.sort((a, b) => a.position - b.position || a.name.localeCompare(b.name))

  const reviews = new Map<string, { stage: string; decision: string | null }[]>()
  for (const r of list(page.reviews)) {
    if (!isObj(r)) continue
    const id = str(r.media_version_id, 200)
    const stage = str(r.stage, 60)
    if (!id || !stage) continue
    reviews.set(id, [...(reviews.get(id) ?? []), { stage, decision: str(r.decision, 200) }])
  }
  const media = new Map<string, ProjectMedia[]>()
  for (const m of list(page.media)) {
    if (!isObj(m)) continue
    const id = str(m.id, 200)
    const deliverableId = str(m.deliverable_id, 200)
    const loc = locator(m)
    if (!id || !deliverableId || !loc) continue
    const item: ProjectMedia = { ...loc, id, deliverableId, role: str(m.role, 60) ?? 'media', createdAt: str(m.created_at, 60), reviews: reviews.get(id) ?? [] }
    media.set(deliverableId, [...(media.get(deliverableId) ?? []), item])
  }
  const deliverables: ProjectDeliverable[] = []
  for (const d of list(page.deliverables)) {
    if (!isObj(d)) continue
    const id = str(d.id, 200)
    if (!id) continue
    const state = typeof d.state === 'string' && STATES.has(d.state as DeliverableState) ? (d.state as DeliverableState) : 'unknown'
    const kind = d.kind === 'still' || d.kind === 'tour' ? d.kind : 'other'
    const mine = (media.get(id) ?? []).slice().sort((a, b) => (b.createdAt ?? '').localeCompare(a.createdAt ?? ''))
    deliverables.push({ id, name: str(d.name) ?? id, kind, purpose: str(d.purpose, 60) ?? '', state, position: int(d.position), spaceId: str(d.space_id, 200), media: mine })
  }
  deliverables.sort((a, b) => a.position - b.position)

  const references: ProjectReference[] = []
  for (const r of list(page.references)) {
    if (!isObj(r)) continue
    const loc = locator(r)
    const name = str(r.name)
    if (!loc || !name) continue
    references.push({ ...loc, key: str(r.key, 200) ?? `${references.length}`, role: str(r.role, 80) ?? 'reference', name, position: int(r.position), floors: ids(r.floors), spaces: ids(r.spaces) })
  }
  references.sort((a, b) => a.position - b.position)

  const changes: ProjectChange[] = []
  for (const c of list(page.changes)) {
    if (!isObj(c)) continue
    const revision = num(c.revision)
    if (revision === null) continue
    changes.push({ revision, type: str(c.type, 80) ?? 'change', collection: str(c.collection, 80) ?? '', at: str(c.at, 60) })
  }
  changes.sort((a, b) => b.revision - a.revision)

  const model = obj(page.model)
  const modelLoc = model ? locator(model) : null
  const address = project ? list(project.address).map((x) => str(x)).filter((x): x is string => x !== null) : []
  return {
    revision: manifest ? num(manifest.revision) : null,
    updatedAt: manifest ? str(manifest.updated_at, 60) : null,
    name: (project && str(project.name)) || 'Untitled project',
    description: project ? str(project.description, 2000) : null,
    grade: project ? str(project.grade, 60) : null,
    areaSqm: project ? num(project.area_sqm) : null,
    address,
    tags: project ? ids(project.tags).slice(0, 50) : [],
    folderId: driveId(page.folder_id),
    model: modelLoc && model ? { ...modelLoc, sha256: str(model.sha256, 128) } : null,
    floors,
    spaces,
    deliverables,
    references,
    changes,
  }
}

/** A building stack: by sort order, else floor number, highest first; then the file's order. */
export function floorOrder(a: ProjectFloor, b: ProjectFloor): number {
  if (a.sort !== null && b.sort !== null && a.sort !== b.sort) return b.sort - a.sort
  if (a.number !== null && b.number !== null && a.number !== b.number) return b.number - a.number
  return a.position - b.position
}

/** Attention first: work that is stuck, then in progress, then done, retired last. */
const STATE_ORDER: Record<ProjectDeliverable['state'], number> = { pendingCamera: 0, needsBinding: 1, needsPreflight: 2, unknown: 3, ready: 4, retired: 5 }

export function byAttention(a: ProjectDeliverable, b: ProjectDeliverable): number {
  return STATE_ORDER[a.state] - STATE_ORDER[b.state] || a.position - b.position
}

export const STATE_LABEL: Record<ProjectDeliverable['state'], string> = {
  pendingCamera: 'Needs a camera',
  needsBinding: 'Needs binding',
  needsPreflight: 'Needs preflight',
  ready: 'Ready',
  retired: 'Retired',
  unknown: 'Unknown state',
}

/** A file's machine word as words: "overviewModel" → "Overview model", "floor.updated" → "Floor updated". */
export function plainLabel(s: string): string {
  const t = s
    .replace(/([a-z0-9])([A-Z])/g, '$1 $2')
    .replace(/[._-]+/g, ' ')
    .trim()
    .toLowerCase()
  return t ? t[0]!.toUpperCase() + t.slice(1) : s
}

/** Schema level of an OPRJ file: user_version = MAJOR*10000 + MINOR*100. */
export function schemaLevel(userVersion: number): { major: number; minor: number; label: string } {
  const major = Math.floor(userVersion / 10000)
  const minor = Math.floor((userVersion % 10000) / 100)
  return { major, minor, label: `${major}.${minor}` }
}

/** The schema level this page was written for. */
export const READS_MAJOR = 1
export const READS_MINOR = 0
