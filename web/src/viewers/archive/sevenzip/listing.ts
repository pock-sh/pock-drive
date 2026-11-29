import { splitEntryName } from '../names'
import type { ArchiveEntry } from '../types'
import { ArchiveError } from '../types'
import { MAX_ENTRIES } from '../zip'

// 7-Zip's technical listing (`l -slt`), read into entries. 7-Zip prints
// control characters in names as "_", so a name can't break the
// "Key = value" lines; anything that still doesn't parse is refused.

export interface SzEntry extends ArchiveEntry {
  /** The path as 7-Zip prints it: what extraction asks for. */
  path: string
  /** 7z: the solid block (folder) the entry is in. */
  block: number | null
  /** The dictionary (or model memory) its method declares, in bytes. */
  dictionary: number | null
  /** RAR: this entry continues the solid stream of the ones before it. */
  solidContinues: boolean
}

export interface SzListing {
  /** "7z", "Rar5", "Rar". */
  type: string
  solid: boolean
  multivolume: boolean
  entries: SzEntry[]
}

const UNITS: Record<string, number> = { k: 1024, m: 1024 ** 2, g: 1024 ** 3 }

/**
 * The largest dictionary (or PPMd model) a method string declares: "LZMA2:24"
 * (2^24), "LZMA:3m", "PPMD:o6:mem24", RAR's "v6:m5:1M" or "m3:22".
 */
export function methodDictionary(method: string): number | null {
  let best: number | null = null
  const take = (n: number) => (best = Math.max(best ?? 0, n))
  for (const coder of method.split(/\s+/)) {
    const parts = coder.split(':')
    const head = parts[0]!.toLowerCase()
    const logs = head.startsWith('lzma') || /^m\d$/.test(head) || /^v\d$/.test(head)
    for (const p of parts.slice(1)) {
      let m = /^(\d+)([kmg])$/i.exec(p)
      if (m) {
        take(Number(m[1]) * UNITS[m[2]!.toLowerCase()]!)
        continue
      }
      m = /^mem(\d+)([kmg]?)$/i.exec(p)
      if (m) {
        take(m[2] ? Number(m[1]) * UNITS[m[2].toLowerCase()]! : 2 ** Number(m[1]))
        continue
      }
      if (logs && /^\d+$/.test(p) && Number(p) <= 40 && Number(p) >= 10) take(2 ** Number(p))
    }
  }
  return best
}

function parseDate(v: string): Date | null {
  const m = /^(\d{4})-(\d\d)-(\d\d) (\d\d):(\d\d):(\d\d)/.exec(v)
  if (!m) return null
  const d = new Date(Date.UTC(+m[1]!, +m[2]! - 1, +m[3]!, +m[4]!, +m[5]!, +m[6]!))
  return Number.isNaN(d.getTime()) ? null : d
}

const num = (v: string | undefined) => (v !== undefined && /^\d+$/.test(v) ? Number(v) : null)

export function parseSlt(lines: string[]): SzListing {
  const start = lines.indexOf('--')
  const sep = lines.indexOf('----------', start + 1)
  if (start < 0) throw new ArchiveError('inconsistent', 'The archive couldn’t be listed.')
  const props = new Map<string, string>()
  for (const l of lines.slice(start + 1, sep < 0 ? undefined : sep)) {
    const i = l.indexOf(' = ')
    if (i > 0 && !props.has(l.slice(0, i))) props.set(l.slice(0, i), l.slice(i + 3))
  }
  const blocks: Map<string, string>[] = []
  if (sep >= 0) {
    let cur: Map<string, string> | null = null
    for (const l of lines.slice(sep + 1)) {
      if (l === '') {
        cur = null
        continue
      }
      const i = l.indexOf(' = ')
      const key = i > 0 ? l.slice(0, i) : l.endsWith(' =') ? l.slice(0, -2) : null
      if (key === null) continue // a trailing summary line ("Errors: 1"…)
      const value = i > 0 ? l.slice(i + 3) : ''
      if (key === 'Path') {
        cur = new Map()
        blocks.push(cur)
      } else if (!cur) continue
      if (cur.has(key)) throw new ArchiveError('inconsistent', 'The archive’s listing doesn’t add up, so it isn’t shown.')
      cur.set(key, value)
    }
  }
  if (blocks.length > MAX_ENTRIES) throw new ArchiveError('too-large', `This archive has more than ${MAX_ENTRIES.toLocaleString('en')} entries, more than this viewer lists.`)

  const entries: SzEntry[] = blocks.map((b, index) => {
    const path = b.get('Path') ?? ''
    const attrs = b.get('Attributes') ?? ''
    const mode = /(?:^|\s)([-dlcbps])[-rwxsStT]{9}\b/.exec(attrs)?.[1]
    const chars = b.get('Characteristics') ?? ''
    const symlink = (b.get('Symbolic Link') ?? '') !== '' || mode === 'l' || /Link:(UnixSymLink|WinSymLink|Junction)/.test(chars)
    const hardlink = (b.get('Hard Link') ?? '') !== '' || /Link:HardLink/.test(chars)
    const isDir = b.get('Folder') === '+' || attrs.startsWith('D') || mode === 'd'
    const kind: SzEntry['kind'] = isDir ? 'dir' : symlink ? 'symlink' : hardlink ? 'hardlink' : mode === 'c' || mode === 'b' ? 'device' : mode === 'p' || mode === 's' ? 'other' : 'file'
    const split = splitEntryName(isDir && !/[/\\]$/.test(path) ? `${path}/` : path)
    const method = b.get('Method') ?? ''
    return {
      index,
      name: path,
      path,
      segments: split.segments,
      isDir,
      unsafe: split.unsafe,
      kind,
      linkTarget: symlink ? b.get('Symbolic Link') || undefined : hardlink ? b.get('Hard Link') || undefined : undefined,
      methodName: method || 'Stored',
      encrypted: b.get('Encrypted') === '+',
      compressedSize: num(b.get('Packed Size')),
      size: kind === 'file' ? (num(b.get('Size')) ?? 0) : 0,
      modified: parseDate(b.get('Modified') ?? ''),
      problems: [],
      block: num(b.get('Block')),
      dictionary: methodDictionary(method),
      solidContinues: b.get('Solid') === '+',
    }
  })
  // Extraction picks an entry by its name: two files with one name can't be told apart.
  const byPath = new Map<string, SzEntry[]>()
  for (const e of entries) if (!e.isDir) byPath.set(e.path, [...(byPath.get(e.path) ?? []), e])
  for (const same of byPath.values()) if (same.length > 1) for (const e of same) e.problems.push('duplicate')

  return {
    type: props.get('Type') ?? '',
    solid: props.get('Solid') === '+',
    multivolume: props.get('Multivolume') === '+' || (num(props.get('Volumes')) ?? 1) > 1,
    entries,
  }
}
