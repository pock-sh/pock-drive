// The documentation set: docs/docs.json says what is published and in what
// order, docs/*.md holds the words. Nothing here is a second copy of the docs;
// the page renders the markdown as it is in the repo (with this site's host in
// the examples), and the build publishes the same files raw (vite.config.ts).
//
// virtual:drive-docs (vite.config.ts, from src/docs/llms.ts) carries only the
// published pages: files docs.json names internal, or does not list, are never
// in the bundle. Don't import docs/ by path or glob here.

import { groups as publishedGroups, sources as publishedSources } from 'virtual:drive-docs'
import { headingSlug, inlineText, parseMarkdown, type Block, type Inline } from '../lib/markdown'

export type DocEntry = { slug: string; file: string; title: string; summary: string; optional?: boolean }
export type DocGroup = { title: string; docs: DocEntry[] }

export type Doc = DocEntry & { group: string; source: string }

/** Each published file's text by file name: 'api.md' → '# HTTP API…'. */
export const sources: Record<string, string> = publishedSources

/** The published groups, in reading order (an optional doc shows up once its file exists). */
export const groups: DocGroup[] = publishedGroups

export const docs: Doc[] = groups.flatMap((g) => g.docs.map((d) => ({ ...d, group: g.title, source: sources[d.file]! })))

export const docBySlug = (slug: string) => docs.find((d) => d.slug === slug)
export const docByFile = (file: string) => docs.find((d) => d.file === file)

/** What a page shows: no HTML comments (slots and notes for editors), no
 *  leading title (the page has its own), and this site's host in examples. */
export function prepare(md: string, host: string): string {
  return md
    .replace(/<!--[\s\S]*?-->\n?/g, '')
    .replace(/^\s*# .*\n+/, '')
    .replaceAll('drive.example.com', host).replaceAll('drive.pock.test', host)
}

/** Heading ids, unique within a doc: a repeat gets -2, -3, … */
export function slugger() {
  const seen = new Map<string, number>()
  return (c: Inline[]) => {
    const base = headingSlug(c) || 'section'
    const n = (seen.get(base) ?? 0) + 1
    seen.set(base, n)
    return n === 1 ? base : `${base}-${n}`
  }
}

export type Heading = { level: number; id: string; text: string }

/** The doc's blocks with an id for each top-level heading. */
export function outline(md: string): { blocks: Block[]; headings: Heading[]; ids: Map<Block, string> } {
  const blocks = parseMarkdown(md)
  const slug = slugger()
  const ids = new Map<Block, string>()
  const headings: Heading[] = []
  for (const b of blocks) {
    if (b.t !== 'h') continue
    const id = slug(b.c)
    ids.set(b, id)
    headings.push({ level: b.level, id, text: inlineText(b.c) })
  }
  return { blocks, headings, ids }
}

/** Where a relative link in a doc goes inside the docs: 'api.md#search' →
 *  { slug: 'api', hash: 'search' }; '#errors' stays on the page. Links to files
 *  that aren't docs (source code, internal notes) resolve to null. */
export function resolveDocLink(target: string, from: Doc): { slug: string; hash: string } | null {
  if (/^[a-z][a-z0-9+.-]*:/i.test(target)) return null
  const [path = '', hash = ''] = target.split('#', 2)
  if (!path) return { slug: from.slug, hash }
  const file = path.replace(/^\.\//, '').replace(/^docs\//, '')
  const doc = docByFile(file)
  return doc ? { slug: doc.slug, hash } : null
}

export type Section = { slug: string; docTitle: string; id: string; heading: string; text: string }

function blockText(b: Block): string {
  switch (b.t) {
    case 'h':
    case 'p':
      return inlineText(b.c)
    case 'code':
      return b.v
    case 'quote':
      return b.c.map(blockText).join(' ')
    case 'list':
      return b.items.map((item) => item.map(blockText).join(' ')).join(' ')
    case 'table':
      return [...b.head, ...b.rows.flat()].map(inlineText).join(' ')
    case 'hr':
      return ''
  }
}

/** Every doc cut at its headings, for search. The text before the first
 *  heading is the doc's own section. */
export function sections(host: string): Section[] {
  const out: Section[] = []
  for (const d of docs) {
    const { blocks, ids } = outline(prepare(d.source, host))
    let cur: Section = { slug: d.slug, docTitle: d.title, id: '', heading: d.title, text: d.summary }
    for (const b of blocks) {
      if (b.t === 'h' && b.level <= 3) {
        out.push(cur)
        cur = { slug: d.slug, docTitle: d.title, id: ids.get(b)!, heading: inlineText(b.c), text: '' }
        continue
      }
      cur.text += ' ' + blockText(b)
    }
    out.push(cur)
  }
  return out
}

export type Hit = Section & { score: number; snippet: string }

const words = (s: string) => s.toLowerCase().match(/[a-z0-9_]+|[{}/]/g)?.filter((w) => w !== '{' && w !== '}') ?? []

/** Sections holding every word of the query, best first: a word in the
 *  heading counts most, then the doc's title, then the text. */
export function searchDocs(index: Section[], query: string, limit = 12): Hit[] {
  const q = [...new Set(words(query).filter((w) => w !== '/'))]
  if (!q.length) return []
  const hits: Hit[] = []
  for (const s of index) {
    const heading = s.heading.toLowerCase()
    const title = s.docTitle.toLowerCase()
    const text = s.text.toLowerCase()
    let score = 0
    let all = true
    for (const w of q) {
      const inHeading = heading.includes(w)
      const inTitle = title.includes(w)
      const count = text.split(w).length - 1
      if (!inHeading && !inTitle && !count) {
        all = false
        break
      }
      score += (inHeading ? 10 : 0) + (inTitle ? 3 : 0) + Math.min(count, 5)
    }
    if (!all) continue
    if (heading === query.trim().toLowerCase()) score += 20
    hits.push({ ...s, score, snippet: snippet(s.text, q) })
  }
  return hits.sort((a, b) => b.score - a.score).slice(0, limit)
}

function snippet(text: string, q: string[]): string {
  const flat = text.replace(/\s+/g, ' ').trim()
  const lower = flat.toLowerCase()
  const at = Math.min(...q.map((w) => lower.indexOf(w)).filter((i) => i >= 0), flat.length)
  const start = Math.max(0, at - 50)
  const out = flat.slice(start, start + 160)
  return (start > 0 ? '…' : '') + out + (start + 160 < flat.length ? '…' : '')
}
