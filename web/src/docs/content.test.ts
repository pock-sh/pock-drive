import { describe, expect, it } from 'vitest'
import manifest from '../../../docs/docs.json'
import { inlineText, type Block, type Inline } from '../lib/markdown'
import { docs, groups, outline, prepare, resolveDocLink, searchDocs, sections, sources } from './content'
import { endpointOf } from './DocMarkdown'
import { docsModule, llmsIndex, publishedFiles, type Manifest } from './llms'

// Every markdown file in docs/ with its text, published or not. Only this
// test reads them by path; the app gets the published ones from virtual:drive-docs.
const baseName = (k: string) => k.slice(k.lastIndexOf('/') + 1)
const allText = Object.fromEntries(
  Object.entries(import.meta.glob('../../../docs/*.md', { query: '?raw', import: 'default', eager: true }) as Record<string, string>).map(([k, v]) => [baseName(k), v]),
)
const allFiles = Object.keys(allText)
const m = manifest as Manifest
const internalFiles = m.internal
const listed = m.groups.flatMap((g) => g.docs)
const exists = (f: string) => allFiles.includes(f)
// Internal files, and any file in docs/ that no group lists: none of these may leave the repo.
const unpublished = allFiles.filter((f) => internalFiles.includes(f) || !listed.some((d) => d.file === f))
/** A mention of the file name on its own ('mount.md', not 'guide-mount.md'). */
const mentions = (f: string) => new RegExp(`(?<![\\w-])${f.replace(/\./g, '\\.')}`)

function linksIn(blocks: Block[]): string[] {
  const out: string[] = []
  const inl = (ns: Inline[]) => {
    for (const n of ns) {
      if (n.t === 'link') {
        if (!n.href && n.target) out.push(n.target)
        inl(n.c)
      } else if (n.t === 'strong' || n.t === 'em' || n.t === 'del') inl(n.c)
    }
  }
  const blk = (bs: Block[]) => {
    for (const b of bs) {
      if (b.t === 'h' || b.t === 'p') inl(b.c)
      else if (b.t === 'quote') blk(b.c)
      else if (b.t === 'list') b.items.forEach(blk)
      else if (b.t === 'table') [...b.head, ...b.rows.flat()].forEach(inl)
    }
  }
  blk(blocks)
  return out
}

describe('the docs set (docs/docs.json)', () => {
  it('lists every markdown file in docs/, or names it internal', () => {
    const known = new Set([...listed.map((d) => d.file), ...internalFiles])
    expect(allFiles.filter((f) => !known.has(f))).toEqual([])
  })

  it('has a file for every page it lists, unless the page is optional', () => {
    expect(listed.filter((d) => !d.optional && !allFiles.includes(d.file)).map((d) => d.file)).toEqual([])
  })

  it('names every page once', () => {
    const slugs = listed.map((d) => d.slug)
    expect(slugs.filter((s, i) => slugs.indexOf(s) !== i)).toEqual([])
    const files = listed.map((d) => d.file)
    expect(files.filter((f, i) => files.indexOf(f) !== i)).toEqual([])
  })

  it('never lists a file both in a group and as internal', () => {
    expect(listed.filter((d) => internalFiles.includes(d.file)).map((d) => d.file)).toEqual([])
  })

  it('gives every page a title and a summary', () => {
    for (const d of listed) {
      expect(d.title.length, d.slug).toBeGreaterThan(2)
      expect(d.summary.length, d.slug).toBeGreaterThan(10)
    }
  })
})

describe('what leaves the repo', () => {
  const published = publishedFiles(m, exists)

  it('has internal files to keep out, and publishes none of them', () => {
    expect(internalFiles.length).toBeGreaterThan(2)
    expect(unpublished).toEqual(expect.arrayContaining(internalFiles))
    for (const f of unpublished) expect(published, f).not.toContain(f)
  })

  it('bundles only the published pages (the content module)', () => {
    expect(Object.keys(sources).sort()).toEqual([...published].sort())
    expect(docs.map((d) => d.file).sort()).toEqual([...published].sort())
    expect(docs.every((d) => d.source.length > 100)).toBe(true)
    // Everything the module hands the bundle, as one string.
    const bundled = JSON.stringify({ groups, sources })
    for (const f of unpublished) {
      expect(bundled, f).not.toMatch(mentions(f))
      expect(Object.values(sources), f).not.toContain(allText[f])
    }
  })

  it('serves raw and lists in llms.txt only the published pages', () => {
    const txt = llmsIndex(m, exists)
    for (const f of published) expect(txt).toContain(`(/docs/raw/${f})`)
    for (const f of unpublished) expect(txt, f).not.toMatch(mentions(f))
  })

  it('keeps an internal file out even if a group lists it', () => {
    const f = internalFiles[0]!
    const leaky: Manifest = { ...m, groups: [...m.groups, { title: 'Oops', docs: [{ slug: 'oops', file: f, title: 'Oops', summary: 'Listed by mistake.' }] }] }
    expect(publishedFiles(leaky, exists)).not.toContain(f)
    expect(docsModule(leaky, exists, (x) => allText[x]!)).not.toMatch(mentions(f))
    expect(llmsIndex(leaky, exists)).not.toMatch(mentions(f))
  })

  it('publishes nothing outside the top of docs/', () => {
    const odd: Manifest = {
      groups: [{ title: 'Odd', docs: ['../README.md', 'superpowers/specs/x.md', 'docs.json', '.hidden.md'].map((file) => ({ slug: file, file, title: 'Odd', summary: 'Not a page.' })) }],
      internal: [],
    }
    expect(publishedFiles(odd, () => true)).toEqual([])
  })

  it('reaches docs/ only through virtual:drive-docs', () => {
    const app = import.meta.glob(['../**/*.{ts,tsx}', '!../**/*.test.{ts,tsx}'], { eager: true, query: '?raw', import: 'default' }) as Record<string, string>
    // '../../../docs/api.md', '../../docs/*.md', '../../../docs/docs.json': the repo's docs/ by path (not src/docs/).
    const byPath = Object.entries(app).filter(([, src]) => /['"`!](?:\.\.\/){2,}docs\/[\w.*{},-]*\.(?:md|json)/.test(src)).map(([file]) => file)
    expect(byPath).toEqual([])
  })
})

describe('links between docs', () => {
  it('resolve to a page that is in the docs and to a heading on it', () => {
    const broken: string[] = []
    for (const d of docs) {
      const { blocks } = outline(prepare(d.source, 'drive.example.com'))
      for (const target of linksIn(blocks)) {
        const path = target.split('#')[0]!
        // Source files and folders outside docs/ stay plain text; links to docs must work.
        const toDoc = path === '' || /^(\.\/)?(docs\/)?[\w.-]+\.md$/.test(path)
        if (!toDoc) continue
        const to = resolveDocLink(target, d)
        if (!to) {
          const file = path.replace(/^(\.\/)?(docs\/)?/, '')
          broken.push(`${d.file}: ${target} (${internalFiles.includes(file) ? 'internal: not published' : 'not a page'})`)
          continue
        }
        if (!to.hash) continue
        const dest = docs.find((x) => x.slug === to.slug)!
        const ids = outline(prepare(dest.source, 'drive.example.com')).headings.map((h) => h.id)
        if (!ids.includes(to.hash)) broken.push(`${d.file}: ${target} (no heading #${to.hash})`)
      }
    }
    expect(broken).toEqual([])
  })

  it('from the app (Connect, Tokens, Admin…) reach a page and a heading on it', () => {
    const app = import.meta.glob(['../**/*.tsx', '!../**/*.test.tsx', '!./**'], { eager: true, query: '?raw', import: 'default' }) as Record<string, string>
    const found: string[] = []
    const broken: string[] = []
    for (const [file, src] of Object.entries(app)) {
      for (const m of src.matchAll(/["'`]\/docs\/([a-z0-9-]+)(?:#([a-z0-9-]+))?["'`]/g)) {
        found.push(m[0])
        const dest = docs.find((x) => x.slug === m[1])
        if (!dest) broken.push(`${file}: ${m[0]} (not a page)`)
        else if (m[2] && !outline(prepare(dest.source, 'x')).headings.some((h) => h.id === m[2])) broken.push(`${file}: ${m[0]} (no heading)`)
      }
    }
    expect(found.length).toBeGreaterThan(3)
    expect(broken).toEqual([])
  })
})

describe('a page as shown', () => {
  it('drops its own title and editor comments, and shows this site’s host', () => {
    const md = prepare('# Title\n\n<!-- slot: databases -->\nText at https://drive.example.com/api/v1.\n', 'drive.example.com')
    expect(md).toBe('Text at https://drive.example.com/api/v1.\n')
  })

  it('gives repeated headings their own ids', () => {
    const { headings } = outline('## Errors\n\n### Errors\n\n## Errors\n')
    expect(headings.map((h) => h.id)).toEqual(['errors', 'errors-2', 'errors-3'])
  })

  it('has unique, stable section ids in the API reference', () => {
    const api = docs.find((d) => d.slug === 'api')!
    const ids = outline(prepare(api.source, 'x')).headings.filter((h) => h.level <= 3).map((h) => h.id)
    expect(ids.length).toBeGreaterThan(20)
    expect(ids).toContain('share-links')
    expect(ids).toContain('service-accounts')
  })
})

describe('docs search', () => {
  const index = sections('drive.example.com')

  it('finds a section by its heading first', () => {
    const hits = searchDocs(index, 'share links')
    expect(hits.length).toBeGreaterThan(0)
    expect(hits[0]!.heading.toLowerCase()).toContain('share link')
  })

  it('finds an endpoint by its path', () => {
    const hits = searchDocs(index, '/api/v1/uploads')
    expect(hits.some((h) => /upload/i.test(h.heading))).toBe(true)
  })

  it('needs every word and says nothing for an empty query', () => {
    expect(searchDocs(index, '')).toEqual([])
    expect(searchDocs(index, 'zzqx-not-a-word')).toEqual([])
  })
})

describe('endpoint lines', () => {
  it('read a method and a path', () => {
    expect(endpointOf('GET /api/v1/me')).toEqual({ methods: ['GET'], path: '/api/v1/me' })
    expect(endpointOf('PUT / DELETE /api/v1/pins/{id}')).toEqual({ methods: ['PUT', 'DELETE'], path: '/api/v1/pins/{id}' })
    expect(endpointOf('GET')).toBeNull()
    expect(endpointOf('getNode /x')).toBeNull()
  })
})

describe('llms.txt', () => {
  it('links every published page raw, and only those', () => {
    const txt = llmsIndex(m, exists)
    for (const f of publishedFiles(m, exists)) expect(txt).toContain(`(/docs/raw/${f})`)
    expect(txt.startsWith('# Pock Drive\n')).toBe(true)
  })

  it('leaves out an optional page until its file exists', () => {
    const withOptional: Manifest = {
      ...m,
      groups: [
        ...m.groups,
        { title: 'Later', docs: [{ slug: 'later', file: 'not-yet.md', title: 'Later', summary: 'Not written yet.', optional: true }] },
      ],
    }
    const txt = llmsIndex(withOptional, exists)
    expect(txt).not.toContain('not-yet.md')
    expect(txt).not.toContain('## Later')
  })
})

// inlineText is used for headings; a guard that it still flattens code spans.
it('flattens inline code in headings', () => {
  expect(inlineText([{ t: 'code', v: 'GET /x' }])).toBe('GET /x')
})
