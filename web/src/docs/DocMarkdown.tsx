// Renders one doc for /docs: the safe Markdown tree from lib/markdown, with
// what a reference needs on top. Still no HTML pass-through anywhere.
//
//   `GET /api/v1/me`           a method badge and the path (a paragraph of just
//                              that becomes an endpoint header with a copy button)
//   | GET | `/api/v1/me` |     a method cell becomes a badge
//   ```sh / ```js / ```python  side by side become one block with language tabs
//   > **Permission:** …        a callout (Permission, Limit, Note, Warning, Tip)
//   [text](api.md#search)      a link inside the docs

import { createContext, Fragment, useContext, useState, type ReactNode } from 'react'
import { Link } from 'react-router'
import { copy } from '../components/ConnectBlocks'
import { Icon } from '../components/Icon'
import type { Block, Inline } from '../lib/markdown'
import { resolveDocLink, type Doc } from './content'

export const METHODS = ['GET', 'HEAD', 'POST', 'PUT', 'PATCH', 'DELETE', 'PROPFIND', 'MKCOL', 'MOVE', 'COPY', 'LOCK', 'UNLOCK', 'OPTIONS'] as const
const ENDPOINT = new RegExp(`^((?:${METHODS.join('|')})(?:\\s*[,/]\\s*(?:${METHODS.join('|')}))*)\\s+(/\\S*)$`)
const METHOD_CELL = new RegExp(`^(?:${METHODS.join('|')})(?:\\s*[,/]\\s*(?:${METHODS.join('|')}))*$`)

/** `GET /api/v1/me` → { methods: ['GET'], path: '/api/v1/me' }. */
export function endpointOf(code: string): { methods: string[]; path: string } | null {
  const m = ENDPOINT.exec(code.trim())
  return m ? { methods: m[1]!.split(/\s*[,/]\s*/), path: m[2]! } : null
}

function MethodBadge({ method }: { method: string }) {
  return <span className={`docs-method is-${method.toLowerCase()}`}>{method}</span>
}

function EndpointInline({ methods, path }: { methods: string[]; path: string }) {
  return (
    <span className="docs-ep">
      {methods.map((m) => (
        <MethodBadge key={m} method={m} />
      ))}
      <code>{path}</code>
    </span>
  )
}

// --- code blocks and language tabs --------------------------------------

type Family = 'shell' | 'js' | 'python'
const FAMILY: Record<string, Family> = { sh: 'shell', bash: 'shell', shell: 'shell', curl: 'shell', zsh: 'shell', js: 'js', javascript: 'js', ts: 'js', typescript: 'js', mjs: 'js', python: 'python', py: 'python' }

function langLabel(lang: string, code: string): string {
  const f = FAMILY[lang]
  if (f === 'shell') return /^\s*curl\b/m.test(code) ? 'curl' : 'Shell'
  if (f === 'js') return lang === 'ts' || lang === 'typescript' ? 'TypeScript' : 'JavaScript'
  if (f === 'python') return 'Python'
  const named: Record<string, string> = { json: 'JSON', jsonc: 'JSON', http: 'HTTP', go: 'Go', yaml: 'YAML', yml: 'YAML', toml: 'TOML', xml: 'XML', text: 'Text', txt: 'Text' }
  return named[lang] ?? (lang ? lang : '')
}

const LANG_KEY = 'drive.docs.lang'
function storedLang(): Family {
  try {
    const v = localStorage.getItem(LANG_KEY)
    if (v === 'shell' || v === 'js' || v === 'python') return v
  } catch {
    // private mode: the default
  }
  return 'shell'
}

/** The language a reader picked, shared by every tab set on the page. */
const LangContext = createContext<{ lang: Family; setLang: (f: Family) => void }>({ lang: 'shell', setLang: () => {} })

export function LangProvider({ children }: { children: ReactNode }) {
  const [lang, set] = useState<Family>(storedLang)
  const setLang = (f: Family) => {
    set(f)
    try {
      localStorage.setItem(LANG_KEY, f)
    } catch {
      // not remembered; still switched
    }
  }
  return <LangContext.Provider value={{ lang, setLang }}>{children}</LangContext.Provider>
}

function CodeBlock({ lang, code }: { lang: string; code: string }) {
  const label = langLabel(lang, code)
  return (
    <div className="docs-code">
      <div className="docs-code-bar">
        <span className="docs-code-lang">{label}</span>
        <CopyButton text={code} what="Code" />
      </div>
      <pre data-lang={lang || undefined}>
        <code>{code}</code>
      </pre>
    </div>
  )
}

function CopyButton({ text, what, label = 'Copy' }: { text: string; what: string; label?: string }) {
  return (
    <button type="button" className="docs-copy" onClick={() => void copy(text, what)} aria-label={`Copy ${what.toLowerCase()}`}>
      <Icon name="copy" size={14} />
      <span>{label}</span>
    </button>
  )
}

function CodeTabs({ blocks }: { blocks: { lang: string; v: string }[] }) {
  const { lang, setLang } = useContext(LangContext)
  const shown = blocks.find((b) => FAMILY[b.lang] === lang) ?? blocks[0]!
  return (
    <div className="docs-code">
      <div className="docs-code-bar" role="tablist" aria-label="Language">
        {blocks.map((b, i) => {
          const on = b === shown
          return (
            <button key={i} type="button" role="tab" aria-selected={on} className={`docs-tab ${on ? 'is-on' : ''}`} onClick={() => setLang(FAMILY[b.lang]!)}>
              {langLabel(b.lang, b.v)}
            </button>
          )
        })}
        <span className="docs-code-gap" />
        <CopyButton text={shown.v} what="Code" />
      </div>
      <pre data-lang={shown.lang}>
        <code>{shown.v}</code>
      </pre>
    </div>
  )
}

// --- callouts -------------------------------------------------------------

const CALLOUTS: Record<string, string> = {
  permission: 'permission',
  permissions: 'permission',
  needs: 'permission',
  limit: 'limit',
  limits: 'limit',
  note: 'note',
  warning: 'warning',
  careful: 'warning',
  tip: 'tip',
}

function calloutKind(b: Block): string | null {
  if (b.t !== 'quote') return null
  const first = b.c[0]
  if (first?.t !== 'p') return null
  const lead = first.c[0]
  if (lead?.t !== 'strong') return null
  const word = lead.c
    .map((n) => (n.t === 'text' ? n.v : ''))
    .join('')
    .replace(/[:.]\s*$/, '')
    .trim()
    .toLowerCase()
  return CALLOUTS[word] ?? null
}

// --- rendering --------------------------------------------------------------

type Ctx = { doc: Doc; ids: Map<Block, string> }

function renderInline(nodes: Inline[], ctx: Ctx): ReactNode {
  return nodes.map((n, i) => {
    switch (n.t) {
      case 'text':
        return <Fragment key={i}>{n.v}</Fragment>
      case 'code': {
        const ep = endpointOf(n.v)
        return ep ? <EndpointInline key={i} {...ep} /> : <code key={i}>{n.v}</code>
      }
      case 'strong':
        return <strong key={i}>{renderInline(n.c, ctx)}</strong>
      case 'em':
        return <em key={i}>{renderInline(n.c, ctx)}</em>
      case 'del':
        return <del key={i}>{renderInline(n.c, ctx)}</del>
      case 'br':
        return <br key={i} />
      case 'link': {
        const inner = renderInline(n.c, ctx)
        if (n.href) {
          return (
            <a key={i} href={n.href} target="_blank" rel="noopener noreferrer nofollow">
              {inner}
            </a>
          )
        }
        const to = n.target ? resolveDocLink(n.target, ctx.doc) : null
        if (to) {
          return (
            <Link key={i} to={`/docs/${to.slug}${to.hash ? `#${to.hash}` : ''}`}>
              {inner}
            </Link>
          )
        }
        return <Fragment key={i}>{inner}</Fragment>
      }
    }
  })
}

/** A cell that is only a method ("GET", "PUT / DELETE") shows as badges. */
function renderCell(c: Inline[], ctx: Ctx): ReactNode {
  if (c.length === 1 && c[0]!.t === 'text' && METHOD_CELL.test(c[0]!.v.trim())) {
    return c[0]!.v
      .trim()
      .split(/\s*[,/]\s*/)
      .map((m) => <MethodBadge key={m} method={m} />)
  }
  return renderInline(c, ctx)
}

function Heading({ b, ctx }: { b: Extract<Block, { t: 'h' }>; ctx: Ctx }) {
  const id = ctx.ids.get(b)
  const H = `h${Math.min(b.level, 6)}` as 'h2'
  return (
    <H id={id} className="docs-h">
      {renderInline(b.c, ctx)}
      {id && b.level <= 4 ? (
        <a
          className="docs-anchor"
          href={`#${id}`}
          aria-label="Link to this section"
          onClick={() => void copy(`${window.location.origin}${window.location.pathname}#${id}`, 'Link')}
        >
          #
        </a>
      ) : null}
    </H>
  )
}

function renderBlocks(blocks: Block[], ctx: Ctx, tight = false): ReactNode[] {
  const out: ReactNode[] = []
  for (let i = 0; i < blocks.length; i++) {
    const b = blocks[i]!
    switch (b.t) {
      case 'h':
        out.push(<Heading key={i} b={b} ctx={ctx} />)
        break
      case 'p': {
        const only = b.c.length === 1 && b.c[0]!.t === 'code' ? endpointOf(b.c[0]!.v) : null
        if (only) {
          out.push(
            <div key={i} className="docs-endpoint">
              {only.methods.map((m) => (
                <MethodBadge key={m} method={m} />
              ))}
              <code>{only.path}</code>
              <CopyButton text={only.path} what="Path" label="" />
            </div>,
          )
        } else out.push(tight ? <Fragment key={i}>{renderInline(b.c, ctx)}</Fragment> : <p key={i}>{renderInline(b.c, ctx)}</p>)
        break
      }
      case 'code': {
        // Side-by-side examples of one thing in different languages: tabs.
        const run: { lang: string; v: string }[] = [{ lang: b.lang, v: b.v }]
        while (FAMILY[b.lang] && blocks[i + run.length]?.t === 'code') {
          const next = blocks[i + run.length] as Extract<Block, { t: 'code' }>
          const fam = FAMILY[next.lang]
          if (!fam || run.some((r) => FAMILY[r.lang] === fam)) break
          run.push({ lang: next.lang, v: next.v })
        }
        if (run.length > 1) {
          out.push(<CodeTabs key={i} blocks={run} />)
          i += run.length - 1
        } else out.push(<CodeBlock key={i} lang={b.lang} code={b.v} />)
        break
      }
      case 'quote': {
        const kind = calloutKind(b)
        out.push(
          kind ? (
            <aside key={i} className={`docs-callout is-${kind}`}>
              <Icon name={kind === 'permission' ? 'shield' : kind === 'limit' ? 'ruler' : kind === 'warning' ? 'alert' : 'info'} size={16} />
              <div>{renderBlocks(b.c, ctx)}</div>
            </aside>
          ) : (
            <blockquote key={i}>{renderBlocks(b.c, ctx)}</blockquote>
          ),
        )
        break
      }
      case 'hr':
        out.push(<hr key={i} />)
        break
      case 'list': {
        const items = b.items.map((item, k) => <li key={k}>{renderBlocks(item, ctx, item.length === 1 && item[0]!.t === 'p')}</li>)
        out.push(
          b.ordered ? (
            <ol key={i} start={b.start !== 1 ? b.start : undefined}>
              {items}
            </ol>
          ) : (
            <ul key={i}>{items}</ul>
          ),
        )
        break
      }
      case 'table': {
        const params = /^(field|param|parameter|name|query|header)s?$/i.test(b.head[0] ? b.head[0].map((n) => (n.t === 'text' ? n.v : '')).join('') : '')
        out.push(
          <div key={i} className={`md-table ${params ? 'is-params' : ''}`}>
            <table>
              <thead>
                <tr>
                  {b.head.map((c, k) => (
                    <th key={k} style={b.align[k] ? { textAlign: b.align[k]! } : undefined}>
                      {renderInline(c, ctx)}
                    </th>
                  ))}
                </tr>
              </thead>
              <tbody>
                {b.rows.map((r, k) => (
                  <tr key={k}>
                    {r.map((c, j) => (
                      <td key={j} style={b.align[j] ? { textAlign: b.align[j]! } : undefined}>
                        {renderCell(c, ctx)}
                      </td>
                    ))}
                  </tr>
                ))}
              </tbody>
            </table>
          </div>,
        )
        break
      }
    }
  }
  return out
}

export function DocMarkdown({ doc, blocks, ids }: { doc: Doc; blocks: Block[]; ids: Map<Block, string> }) {
  return <div className="md docs-md">{renderBlocks(blocks, { doc, ids })}</div>
}
