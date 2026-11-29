import type { IndexedState, NodeKind, TextChunk } from '../api/types'
import { extension, fileKind, locatorLabel, previewKind } from './format'
import { viewsDirectly, viewsNatively } from './viewer'

// Pure logic behind the preview modal: which renderer a file gets, stepping
// through a listing, CSV parsing and grouping extracted text. No React here.

export type Renderer = 'image' | 'video' | 'audio' | 'pdf' | 'markdown' | 'csv' | 'text' | 'model' | 'pointcloud' | 'extracted' | 'none'

const MARKDOWN_EXT = new Set(['md', 'markdown', 'mdown', 'mkd'])
const CSV_EXT = new Set(['csv', 'tsv'])

export interface RendererOptions {
  /** The extracted-text endpoint exists for this file (private drive, not share links). */
  textAvailable?: boolean
  /** Search status: 'text' / 'semantic' mean extracted text is there. */
  indexed?: IndexedState
}

/** Pick the renderer for a file. Office documents always try their extracted text. */
export function rendererFor(kind: NodeKind, mime: string | null | undefined, name: string, opts: RendererOptions = {}): Renderer {
  if (kind === 'folder') return 'none'
  const ext = extension(name)
  const m = (mime ?? '').toLowerCase()
  if (MARKDOWN_EXT.has(ext) || m === 'text/markdown' || m === 'text/x-markdown') return 'markdown'
  if (CSV_EXT.has(ext) || m === 'text/csv' || m === 'text/tab-separated-values') return 'csv'
  if (viewsDirectly(name) || m === 'model/gltf-binary' || m === 'model/gltf+json') return 'model'
  // USD and Revit: the model view, always (3D when it can, its Contents, and its text as a tab).
  if (viewsNatively(name)) return 'model'
  const direct = previewKind(kind, mime ?? '', name)
  if (direct) return direct
  if (!opts.textAvailable) return 'none'
  const k = fileKind(kind, mime, name)
  if (k === 'doc' || k === 'sheet' || k === 'slides') return 'extracted'
  return opts.indexed === 'text' || opts.indexed === 'semantic' ? 'extracted' : 'none'
}

/** The CSV delimiter: tab for .tsv, otherwise whichever of , ; tab the first line uses most. */
export function csvDelimiter(name: string, sample: string): string {
  if (extension(name) === 'tsv') return '\t'
  const first = sample.slice(0, sample.search(/\r?\n/) === -1 ? undefined : sample.search(/\r?\n/))
  let best = ','
  let bestCount = 0
  for (const d of [',', ';', '\t']) {
    const n = first.split(d).length - 1
    if (n > bestCount) {
      best = d
      bestCount = n
    }
  }
  return best
}

/**
 * RFC 4180-ish: quoted fields, "" escapes, CR/LF/CRLF line ends, a leading BOM.
 * Stops after `maxRows` rows and says so. A trailing newline doesn't add a row.
 */
export function parseCsv(text: string, opts: { delimiter?: string; maxRows?: number } = {}): { rows: string[][]; truncated: boolean } {
  const d = opts.delimiter ?? ','
  const max = opts.maxRows ?? Infinity
  const s = text.charCodeAt(0) === 0xfeff ? text.slice(1) : text
  const rows: string[][] = []
  let row: string[] = []
  let field = ''
  let quoted = false
  let i = 0
  const endRow = () => {
    row.push(field)
    rows.push(row)
    row = []
    field = ''
  }
  while (i < s.length) {
    const c = s[i]!
    if (quoted) {
      if (c === '"') {
        if (s[i + 1] === '"') {
          field += '"'
          i += 2
          continue
        }
        quoted = false
      } else field += c
      i++
      continue
    }
    if (c === '"' && field === '') quoted = true
    else if (c === d) {
      row.push(field)
      field = ''
    } else if (c === '\n' || c === '\r') {
      if (c === '\r' && s[i + 1] === '\n') i++
      endRow()
      if (rows.length >= max) return { rows, truncated: i + 1 < s.length }
    } else field += c
    i++
  }
  if (field !== '' || row.length > 0) endRow()
  return { rows, truncated: false }
}

export interface TextSection {
  key: string
  /** "Page 3", "Slide 2", "Sheet Budget"; null when the chunk has no locator. */
  label: string | null
  text: string
}

/** Extracted text in reading order, consecutive chunks with the same locator merged. */
export function groupChunks(chunks: readonly TextChunk[]): TextSection[] {
  const out: TextSection[] = []
  for (const c of [...chunks].sort((a, b) => a.ordinal - b.ordinal)) {
    const label = locatorLabel(c.locator)
    const last = out[out.length - 1]
    if (last && last.label === label) last.text += `\n${c.content}`
    else out.push({ key: `${c.ordinal}`, label, text: c.content })
  }
  return out
}

/** NUL bytes in the first few KB: binary data, not text. */
export function looksBinary(text: string): boolean {
  return text.slice(0, 8192).includes('\u0000')
}

export interface StepState {
  index: number
  count: number
  prev: string | null
  next: string | null
}

/** Where `current` sits in the listing and its neighbours. Doesn't wrap at the ends. */
export function stepState(ids: readonly string[], current: string): StepState {
  const index = ids.indexOf(current)
  if (index === -1) return { index, count: ids.length, prev: null, next: null }
  return { index, count: ids.length, prev: index > 0 ? ids[index - 1]! : null, next: index < ids.length - 1 ? ids[index + 1]! : null }
}
