// What of docs/ leaves the repo, decided in one place from docs/docs.json:
// the pages the web app bundles (the virtual:drive-docs module), the raw
// Markdown at /docs/raw/<file>, and /llms.txt, which lists every page with a
// link to its raw Markdown. Only files listed in "groups" are published; files
// named in "internal" (and anything else in docs/) never are. vite.config.ts
// calls these (no bundler features here, so the config can import it).

export type Manifest = {
  groups: { title: string; docs: { slug: string; file: string; title: string; summary: string; optional?: boolean }[] }[]
  internal: string[]
}

/** A file that may be published: a top-level .md file in docs/, listed in a
 *  group, not named internal, and present. */
const publishable = (m: Manifest, exists: (file: string) => boolean) => (file: string) =>
  /^[\w-][\w.-]*\.md$/.test(file) && !m.internal.includes(file) && exists(file)

/** The published groups: listed docs that may be published, empty groups dropped. */
export function publishedGroups(m: Manifest, exists: (file: string) => boolean): Manifest['groups'] {
  const ok = publishable(m, exists)
  return m.groups.map((g) => ({ title: g.title, docs: g.docs.filter((d) => ok(d.file)) })).filter((g) => g.docs.length > 0)
}

/** The files the build publishes raw and the web app bundles. */
export function publishedFiles(m: Manifest, exists: (file: string) => boolean): string[] {
  return publishedGroups(m, exists).flatMap((g) => g.docs.map((d) => d.file))
}

/** The source of virtual:drive-docs, the only way docs reach the web bundle:
 *  the published groups and the text of each published file, nothing else
 *  (not the internal list, not other files in docs/). */
export function docsModule(m: Manifest, exists: (file: string) => boolean, read: (file: string) => string): string {
  const sources = Object.fromEntries(publishedFiles(m, exists).map((f) => [f, read(f)]))
  return `export const groups = ${JSON.stringify(publishedGroups(m, exists))}\nexport const sources = ${JSON.stringify(sources)}\n`
}

/** llms.txt. Links are relative to the site root, so one file serves every host. */
export function llmsIndex(m: Manifest, exists: (file: string) => boolean): string {
  const lines = [
    '# Pock Drive',
    '',
    '> Files, folders, search, share links, webhooks and transforms over an HTTP API, an MCP server (/mcp), a Finder mount and WebDAV. Each link below is one page of the docs as raw Markdown; the same pages are at /docs/<page> in the web app.',
    '',
    'Start with "Start here" (base URL, tokens, errors, paging, limits). The HTTP API reference lists every endpoint.',
    '',
  ]
  for (const g of publishedGroups(m, exists)) {
    lines.push(`## ${g.title}`, '')
    for (const d of g.docs) lines.push(`- [${d.title}](/docs/raw/${d.file}): ${d.summary}`)
    lines.push('')
  }
  return lines.join('\n')
}
