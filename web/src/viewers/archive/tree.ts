import { visibleName } from './names'
import type { ArchiveEntry } from './types'

// The archive as a folder tree (folders implied by paths are made up), and
// the rows on screen for a set of open folders and a filter. Built once per
// listing; rows are recomputed per change and drawn virtualised.

/** Paths deeper than this keep the rest as one name (a hostile name can have thousands of segments). */
export const MAX_DEPTH = 64

export interface TreeNode {
  id: number
  /** The segment as shown (escaped). */
  name: string
  isDir: boolean
  depth: number
  parent: TreeNode | null
  children: TreeNode[]
  /** A file's entry, or a folder's own directory entry when the archive has one. */
  entry: ArchiveEntry | null
  /** A file's size; a folder's total. */
  size: number
  /** Bytes stored; null where the format doesn't say (inside a compressed stream or a solid block). */
  compressed: number | null
  /** Files at or under this node. */
  files: number
  /** Lower-case path, for the filter. */
  path: string
  /** Something about it is suspicious (problems, unsafe name), at or under this node. */
  flagged: boolean
}

export interface Tree {
  root: TreeNode
  /** Every node, by id (parents before children). */
  nodes: TreeNode[]
  files: number
  folders: number
}

const collator = new Intl.Collator(undefined, { numeric: true, sensitivity: 'base' })

function make(nodes: TreeNode[], parent: TreeNode | null, name: string, isDir: boolean): TreeNode {
  const n: TreeNode = {
    id: nodes.length,
    name: visibleName(name),
    isDir,
    depth: parent ? parent.depth + 1 : -1,
    parent,
    children: [],
    entry: null,
    size: 0,
    compressed: 0,
    files: 0,
    path: parent && parent.depth >= 0 ? `${parent.path}/${name.toLowerCase()}` : name.toLowerCase(),
    flagged: false,
  }
  nodes.push(n)
  parent?.children.push(n)
  return n
}

export function buildTree(entries: readonly ArchiveEntry[]): Tree {
  const nodes: TreeNode[] = []
  const root = make(nodes, null, '', true)
  // Folder lookup per parent: "id/name" -> folder node.
  const folders = new Map<string, TreeNode>()
  let fileCount = 0
  for (const e of entries) {
    let segs = e.segments
    if (segs.length > MAX_DEPTH) segs = [...segs.slice(0, MAX_DEPTH - 1), segs.slice(MAX_DEPTH - 1).join('/')]
    if (segs.length === 0) segs = [e.isDir ? '(unnamed folder)' : '(unnamed)']
    let at = root
    const dirCount = e.isDir ? segs.length : segs.length - 1
    for (let i = 0; i < dirCount; i++) {
      const key = `${at.id}/${segs[i]}`
      let f = folders.get(key)
      if (!f) {
        f = make(nodes, at, segs[i]!, true)
        folders.set(key, f)
      }
      at = f
    }
    const bad = e.problems.length > 0 || e.unsafe !== null
    if (e.isDir) {
      // A folder's own entry: kept for its date; a second one for the same folder is a duplicate and flagged.
      if (!at.entry) at.entry = e
      if (bad) at.flagged = true
      continue
    }
    const f = make(nodes, at, segs[segs.length - 1]!, false)
    f.entry = e
    f.size = e.size
    f.compressed = e.compressedSize
    f.files = 1
    f.flagged = bad
    fileCount++
  }
  // Totals and flags upwards (children always have higher ids than their parents).
  for (let i = nodes.length - 1; i > 0; i--) {
    const n = nodes[i]!
    const p = n.parent!
    p.size += n.size
    p.compressed = p.compressed === null || n.compressed === null ? null : p.compressed + n.compressed
    p.files += n.files
    if (n.flagged) p.flagged = true
  }
  for (const n of nodes) if (n.children.length > 1) n.children.sort((a, b) => (a.isDir === b.isDir ? collator.compare(a.name, b.name) || a.id - b.id : a.isDir ? -1 : 1))
  return { root, nodes, files: fileCount, folders: nodes.length - 1 - fileCount }
}

export interface Row {
  node: TreeNode
  expanded: boolean
}

/** Folders to open first: the top level, and a lone top folder (the usual "everything in one folder" archive). */
export function initialExpanded(tree: Tree): Set<number> {
  const open = new Set<number>()
  const top = tree.root.children
  if (top.length === 1 && top[0]!.isDir) open.add(top[0]!.id)
  return open
}

/**
 * The rows on screen, in order. Without a filter: the open folders' contents.
 * With one: every file and folder whose path contains it, inside its
 * folders (shown open).
 */
export function visibleRows(tree: Tree, expanded: ReadonlySet<number>, filter: string): Row[] {
  const q = filter.trim().toLowerCase()
  const rows: Row[] = []
  let keep: Uint8Array | null = null
  if (q) {
    keep = new Uint8Array(tree.nodes.length)
    for (const n of tree.nodes) {
      if (n.depth < 0 || !n.path.includes(q)) continue
      for (let a: TreeNode | null = n; a && !keep[a.id]; a = a.parent) keep[a.id] = 1
    }
  }
  // Depth-first without recursion.
  const stack: TreeNode[] = [...tree.root.children].reverse()
  while (stack.length) {
    const n = stack.pop()!
    if (keep && !keep[n.id]) continue
    const open = n.isDir && (keep ? n.children.some((c) => keep![c.id]) : expanded.has(n.id))
    rows.push({ node: n, expanded: open })
    if (open) for (let i = n.children.length - 1; i >= 0; i--) stack.push(n.children[i]!)
  }
  return rows
}
