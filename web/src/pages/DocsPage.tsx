// /docs and /docs/:slug: the drive's documentation, rendered from docs/*.md
// at build time (src/docs/content.ts). Sectioned navigation on the left, the
// page's contents on the right, search across every page, deep links to
// every heading. The same files are served raw at /docs/raw/<file> and
// indexed at /llms.txt for agents.

import { useEffect, useMemo, useRef, useState, type KeyboardEvent } from 'react'
import { Link, Navigate, useLocation, useNavigate, useParams } from 'react-router'
import { copy } from '../components/ConnectBlocks'
import { Icon } from '../components/Icon'
import { docBySlug, docs, groups, outline, prepare, searchDocs, sections, type Doc, type Heading } from '../docs/content'
import { DocMarkdown, LangProvider } from '../docs/DocMarkdown'
import '../styles/docs.css'

export function DocsPage() {
  const { slug = 'start' } = useParams()
  const doc = docBySlug(slug)
  if (!doc) return <Navigate to="/docs/start" replace />
  return (
    <LangProvider>
      <DocView key={doc.slug} doc={doc} />
    </LangProvider>
  )
}

function DocView({ doc }: { doc: Doc }) {
  const host = window.location.host
  const origin = window.location.origin
  const { blocks, headings, ids } = useMemo(() => outline(prepare(doc.source, host)), [doc, host])
  const toc = headings.filter((h) => h.level === 2 || h.level === 3)
  const scroller = useRef<HTMLDivElement>(null)
  const active = useActiveHeading(toc, scroller)
  useHashScroll(scroller)
  const [menu, setMenu] = useState(false)

  const at = docs.indexOf(doc)
  const prev = docs[at - 1]
  const next = docs[at + 1]

  useEffect(() => {
    const was = document.title
    document.title = `${doc.title} · Drive docs`
    return () => {
      document.title = was
    }
  }, [doc])

  return (
    <div className="page docs" ref={scroller}>
      <div className="docs-layout">
        <aside className={`docs-nav ${menu ? 'is-open' : ''}`} aria-label="Documentation">
          <DocsSearch host={host} />
          <button type="button" className="docs-nav-toggle" aria-expanded={menu} onClick={() => setMenu((m) => !m)}>
            <Icon name="menu" size={16} />
            <span>{doc.group} · {doc.title}</span>
            <Icon name={menu ? 'chevron-up' : 'chevron-down'} size={16} />
          </button>
          <nav className="docs-nav-groups" onClick={(e) => (e.target as HTMLElement).closest('a') && setMenu(false)}>
            {groups.map((g) => (
              <div key={g.title} className="docs-nav-group">
                <div className="docs-nav-title">{g.title}</div>
                <ul>
                  {g.docs.map((d) => (
                    <li key={d.slug}>
                      <Link to={`/docs/${d.slug}`} className={d.slug === doc.slug ? 'is-current' : ''} aria-current={d.slug === doc.slug ? 'page' : undefined}>
                        {d.title}
                      </Link>
                      {d.slug === doc.slug && toc.some((h) => h.level === 2) ? (
                        <ul className="docs-nav-sections">
                          {toc
                            .filter((h) => h.level === 2)
                            .map((h) => (
                              <li key={h.id}>
                                <a href={`#${h.id}`} className={sectionOf(toc, active) === h.id ? 'is-current' : ''}>
                                  {h.text}
                                </a>
                              </li>
                            ))}
                        </ul>
                      ) : null}
                    </li>
                  ))}
                </ul>
              </div>
            ))}
          </nav>
        </aside>

        <main className="docs-main">
          <header className="docs-head">
            <div className="docs-crumb">{doc.group}</div>
            <h1 className="docs-title">{doc.title}</h1>
            <p className="docs-summary">{doc.summary}</p>
            <div className="docs-context">
              <span className="docs-context-item">
                <span className="docs-context-label">Base URL</span>
                <code>{origin}/api/v1</code>
                <button type="button" className="docs-copy" onClick={() => void copy(`${origin}/api/v1`, 'Base URL')} aria-label="Copy base URL">
                  <Icon name="copy" size={14} />
                </button>
              </span>
              <span className="docs-context-item">
                <span className="docs-context-label">Token</span>
                <code>$DRIVE_TOKEN</code>
                <Link to="/tokens">Create one</Link>
                <span aria-hidden>·</span>
                <Link to="/connect">Connect an app</Link>
              </span>
              <a className="docs-context-raw" href={`/docs/raw/${doc.file}`} target="_blank" rel="noopener">
                <Icon name="text" size={14} />
                <span>Markdown</span>
              </a>
            </div>
          </header>
          <article className="docs-article">
            <DocMarkdown doc={doc} blocks={blocks} ids={ids} />
          </article>
          <footer className="docs-pager">
            {prev ? (
              <Link to={`/docs/${prev.slug}`} className="docs-pager-link">
                <span className="docs-pager-dir">
                  <Icon name="chevron-left" size={14} /> Previous
                </span>
                <span>{prev.title}</span>
              </Link>
            ) : (
              <span />
            )}
            {next ? (
              <Link to={`/docs/${next.slug}`} className="docs-pager-link is-next">
                <span className="docs-pager-dir">
                  Next <Icon name="chevron-right" size={14} />
                </span>
                <span>{next.title}</span>
              </Link>
            ) : null}
          </footer>
        </main>

        {toc.length > 1 ? (
          <nav className="docs-toc" aria-label="On this page">
            <div className="docs-nav-title">On this page</div>
            <ul>
              {toc.map((h) => (
                <li key={h.id} className={h.level === 3 ? 'is-sub' : ''}>
                  <a href={`#${h.id}`} className={active === h.id ? 'is-current' : ''}>
                    {h.text}
                  </a>
                </li>
              ))}
            </ul>
          </nav>
        ) : null}
      </div>
    </div>
  )
}

/** The h2 an h3 sits under (for the left navigation). */
function sectionOf(toc: Heading[], id: string | null): string | null {
  if (!id) return null
  let last: string | null = null
  for (const h of toc) {
    if (h.level === 2) last = h.id
    if (h.id === id) return last
  }
  return null
}

/** The heading the reader is in: the last one above the top fifth of the page. */
function useActiveHeading(toc: Heading[], scroller: React.RefObject<HTMLDivElement | null>): string | null {
  const [active, setActive] = useState<string | null>(toc[0]?.id ?? null)
  useEffect(() => {
    const el = scroller.current
    if (!el) return
    let frame = 0
    const update = () => {
      frame = 0
      const line = el.getBoundingClientRect().top + el.clientHeight * 0.2
      let cur: string | null = toc[0]?.id ?? null
      for (const h of toc) {
        const node = document.getElementById(h.id)
        if (!node) continue
        if (node.getBoundingClientRect().top <= line) cur = h.id
        else break
      }
      // At the very bottom the last short sections can't reach the line.
      if (el.scrollTop + el.clientHeight >= el.scrollHeight - 2 && toc.length) cur = toc[toc.length - 1]!.id
      setActive(cur)
    }
    const onScroll = () => {
      if (!frame) frame = requestAnimationFrame(update)
    }
    update()
    el.addEventListener('scroll', onScroll, { passive: true })
    return () => {
      el.removeEventListener('scroll', onScroll)
      if (frame) cancelAnimationFrame(frame)
    }
  }, [toc, scroller])
  return active
}

/** Opening /docs/api#share-links (or following an in-page link) scrolls the
 *  page's own scroller to the heading; a new page starts at the top. */
function useHashScroll(scroller: React.RefObject<HTMLDivElement | null>) {
  const { hash, pathname } = useLocation()
  useEffect(() => {
    const el = scroller.current
    if (!el) return
    const id = decodeURIComponent(hash.replace(/^#/, ''))
    if (!id) {
      el.scrollTop = 0
      return
    }
    const target = document.getElementById(id)
    if (target) target.scrollIntoView({ block: 'start' })
  }, [hash, pathname, scroller])
}

function DocsSearch({ host }: { host: string }) {
  const index = useMemo(() => sections(host), [host])
  const [q, setQ] = useState('')
  const [open, setOpen] = useState(false)
  const [sel, setSel] = useState(0)
  const input = useRef<HTMLInputElement>(null)
  const navigate = useNavigate()
  const hits = useMemo(() => searchDocs(index, q), [index, q])

  // On the docs, "/" searches the docs rather than the drive (the shell's
  // own "/" handler runs later and is stopped). Cmd/Ctrl-K still searches the drive.
  useEffect(() => {
    const onKey = (e: globalThis.KeyboardEvent) => {
      const t = e.target as HTMLElement | null
      const typing = t && (t.tagName === 'INPUT' || t.tagName === 'TEXTAREA' || t.isContentEditable)
      if (e.key === '/' && !typing && !e.metaKey && !e.ctrlKey && !e.altKey) {
        e.preventDefault()
        e.stopImmediatePropagation()
        input.current?.focus()
        input.current?.select()
      }
    }
    window.addEventListener('keydown', onKey, { capture: true })
    return () => window.removeEventListener('keydown', onKey, { capture: true })
  }, [])

  const go = (i: number) => {
    const h = hits[i]
    if (!h) return
    navigate(`/docs/${h.slug}${h.id ? `#${h.id}` : ''}`)
    setOpen(false)
    input.current?.blur()
  }
  const onKey = (e: KeyboardEvent<HTMLInputElement>) => {
    if (e.key === 'ArrowDown') {
      e.preventDefault()
      setSel((s) => Math.min(s + 1, hits.length - 1))
    } else if (e.key === 'ArrowUp') {
      e.preventDefault()
      setSel((s) => Math.max(s - 1, 0))
    } else if (e.key === 'Enter') {
      e.preventDefault()
      go(sel)
    } else if (e.key === 'Escape') {
      setOpen(false)
      input.current?.blur()
    }
  }

  return (
    <div className="docs-search" role="search">
      <div className="docs-search-box">
        <Icon name="search" size={15} />
        <input
          ref={input}
          type="search"
          placeholder="Search the docs"
          aria-label="Search the docs"
          aria-controls="docs-search-results"
          aria-expanded={open && !!q}
          value={q}
          onChange={(e) => {
            setQ(e.target.value)
            setSel(0)
            setOpen(true)
          }}
          onFocus={() => setOpen(true)}
          onBlur={() => window.setTimeout(() => setOpen(false), 150)}
          onKeyDown={onKey}
        />
        <kbd>/</kbd>
      </div>
      {open && q.trim() ? (
        <ul id="docs-search-results" className="docs-search-results" role="listbox">
          {hits.length ? (
            hits.map((h, i) => (
              <li key={`${h.slug}#${h.id}`} role="option" aria-selected={i === sel}>
                <button type="button" className={i === sel ? 'is-sel' : ''} onMouseEnter={() => setSel(i)} onMouseDown={(e) => e.preventDefault()} onClick={() => go(i)}>
                  <span className="docs-hit-where">{h.docTitle}</span>
                  <span className="docs-hit-head">{h.heading}</span>
                  <span className="docs-hit-text">{h.snippet}</span>
                </button>
              </li>
            ))
          ) : (
            <li className="docs-search-none">Nothing in the docs matches “{q.trim()}”.</li>
          )}
        </ul>
      ) : null}
    </div>
  )
}
