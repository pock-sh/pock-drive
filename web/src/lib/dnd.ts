// Drag-and-drop of files *and folders* (webkitGetAsEntry), plus folder
// planning: which folders to create before the files can be uploaded.
import type { ManagedTree } from '../api/types'
import { treeRefusal } from './managedTree'

export interface DroppedFile {
  file: File
  /** Folder segments relative to the drop target, e.g. ["Site photos", "North"]. */
  dirs: string[]
}

// Minimal structural types so this works (and is testable) without lib.dom's
// FileSystemEntry family, which differs across TS versions.
export interface EntryLike {
  isFile: boolean
  isDirectory: boolean
  name: string
}
export interface FileEntryLike extends EntryLike {
  file(success: (f: File) => void, error?: (e: unknown) => void): void
}
export interface DirectoryEntryLike extends EntryLike {
  createReader(): { readEntries(success: (entries: EntryLike[]) => void, error?: (e: unknown) => void): void }
}

const IGNORED = new Set(['.DS_Store', 'Thumbs.db', 'desktop.ini', '.git'])

function readFile(entry: FileEntryLike): Promise<File> {
  return new Promise((resolve, reject) => entry.file(resolve, reject))
}

async function readAll(dir: DirectoryEntryLike): Promise<EntryLike[]> {
  const reader = dir.createReader()
  const out: EntryLike[] = []
  // readEntries returns batches (Chrome: 100 at a time) until an empty batch.
  for (;;) {
    const batch = await new Promise<EntryLike[]>((resolve, reject) => reader.readEntries(resolve, reject))
    if (batch.length === 0) break
    out.push(...batch)
  }
  return out
}

export interface DropResult {
  files: DroppedFile[]
  /** Folders with nothing in them still get created. */
  emptyDirs: string[][]
}

export async function walkEntries(entries: EntryLike[], dirs: string[] = [], out: DropResult = { files: [], emptyDirs: [] }): Promise<DropResult> {
  for (const entry of entries) {
    if (IGNORED.has(entry.name)) continue
    if (entry.isFile) {
      try {
        out.files.push({ file: await readFile(entry as FileEntryLike), dirs })
      } catch {
        // unreadable (permissions, vanished): skip
      }
    } else if (entry.isDirectory) {
      const children = (await readAll(entry as DirectoryEntryLike)).filter((c) => !IGNORED.has(c.name))
      const path = [...dirs, entry.name]
      if (children.length === 0) out.emptyDirs.push(path)
      await walkEntries(children, path, out)
    }
  }
  return out
}

/**
 * Collect files from a drop. Must be called synchronously inside the drop
 * handler: DataTransferItems are only readable during the event.
 */
export function collectDrop(dt: DataTransfer): Promise<DropResult> {
  const items = Array.from(dt.items ?? [])
  const entries: EntryLike[] = []
  const plain: File[] = []
  for (const item of items) {
    if (item.kind !== 'file') continue
    const entry = (item as DataTransferItem & { webkitGetAsEntry?: () => EntryLike | null }).webkitGetAsEntry?.()
    if (entry) entries.push(entry)
    else {
      const f = item.getAsFile()
      if (f) plain.push(f)
    }
  }
  if (entries.length === 0 && plain.length === 0) {
    return Promise.resolve({ files: Array.from(dt.files ?? []).map((file) => ({ file, dirs: [] })), emptyDirs: [] })
  }
  return walkEntries(entries).then((out) => {
    for (const file of plain) out.files.push({ file, dirs: [] })
    return out
  })
}

/** Files picked through <input webkitdirectory> carry webkitRelativePath. */
export function fromFileInput(files: FileList | File[]): DroppedFile[] {
  return Array.from(files)
    .filter((f) => !IGNORED.has(f.name))
    .map((file) => {
      const rel = (file as File & { webkitRelativePath?: string }).webkitRelativePath ?? ''
      const segs = rel ? rel.split('/').slice(0, -1) : []
      return { file, dirs: segs }
    })
}

/** Every folder path that must exist, parents before children, deduplicated. */
export function folderPaths(files: DroppedFile[], extraDirs: string[][] = []): string[][] {
  const seen = new Set<string>()
  const out: string[][] = []
  const add = (dirs: string[]) => {
    for (let i = 1; i <= dirs.length; i++) {
      const p = dirs.slice(0, i)
      const key = p.join('/')
      if (!seen.has(key)) {
        seen.add(key)
        out.push(p)
      }
    }
  }
  for (const f of files) add(f.dirs)
  for (const d of extraDirs) add(d)
  return out.sort((a, b) => a.length - b.length)
}

/** Does this drag carry files (vs. text or an in-page element)? */
export function dragHasFiles(e: { dataTransfer: DataTransfer | null }): boolean {
  const types = e.dataTransfer?.types
  if (!types) return false
  return Array.from(types).includes('Files')
}

export interface FolderDeps {
  create(parentId: string, name: string): Promise<{ id: string }>
  /** Existing folder with this name in parent, if any. */
  findFolder(parentId: string, name: string): Promise<string | null>
  /** Create with conflict=rename when a *file* holds the name. */
  createRenamed(parentId: string, name: string): Promise<{ id: string }>
  isConflict(e: unknown): boolean
}

/**
 * Create the folder tree for a folder upload. Existing folders are reused
 * (dropping "Photos" onto a folder that already has "Photos" merges into it).
 * Returns path key ("a/b") → folder id; "" is the drop target.
 */
export async function ensureFolders(rootId: string, paths: string[][], deps: FolderDeps): Promise<Map<string, string>> {
  const ids = new Map<string, string>([['', rootId]])
  for (const p of paths) {
    const key = p.join('/')
    if (ids.has(key)) continue
    const parentId = ids.get(p.slice(0, -1).join('/'))
    if (!parentId) throw new Error(`Missing parent folder for ${key}`)
    const name = p[p.length - 1]!
    let id: string
    try {
      id = (await deps.create(parentId, name)).id
    } catch (e) {
      if (!deps.isConflict(e)) throw e
      const existing = await deps.findFolder(parentId, name)
      id = existing ?? (await deps.createRenamed(parentId, name)).id
    }
    ids.set(key, id)
  }
  return ids
}

/**
 * Why files dropped onto this folder can't go in, in the words of the quiet
 * toast that says so; null when nothing stops them here (permissions aside).
 */
export function dropRefusal(n: { name: string; sealed?: boolean; generated?: unknown; managed_tree?: ManagedTree }): string | null {
  if (n.generated) return 'Generated folders are read-only'
  if (n.sealed) return `${n.name} is sealed: nothing can be added.`
  return treeRefusal(n)
}
