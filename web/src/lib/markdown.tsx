import { Fragment, type ReactNode } from 'react'

// A tiny, safe Markdown renderer for previews. It parses into a small tree and
// renders React elements, so every piece of text goes through React's escaping:
// there is no HTML pass-through and never dangerouslySetInnerHTML. Raw HTML in
// the source shows up as literal text. Links keep only http(s) and mailto
// targets; images render as links (no remote loads from a preview).
//
// Covers what notes and READMEs use: ATX/setext headings, paragraphs, fenced
// code, block quotes, nested lists, rules, GFM tables, and inline code,
// strong, emphasis, strikethrough, links and autolinks.

export type Inline =
  | { t: 'text'; v: string }
  | { t: 'code'; v: string }
  | { t: 'strong' | 'em' | 'del'; c: Inline[] }
  | { t: 'link'; href: string | null; c: Inline[]; target?: string } // target: as written, for renderers that resolve relative links themselves
  | { t: 'br' }

export type Align = 'left' | 'center' | 'right' | null

export type Block =
  | { t: 'h'; level: number; c: Inline[] }
  | { t: 'p'; c: Inline[] }
  | { t: 'code'; lang: string; v: string }
  | { t: 'quote'; c: Block[] }
  | { t: 'list'; ordered: boolean; start: number; items: Block[][] }
  | { t: 'hr' }
  | { t: 'table'; align: Align[]; head: Inline[][]; rows: Inline[][][] }

const MAX_DEPTH = 8

/** Only these URL schemes become clickable. Everything else is plain text. */
export function safeHref(raw: string): string | null {
  // Browsers ignore whitespace and control characters inside a scheme.
  // eslint-disable-next-line no-control-regex
  const url = raw.trim().replace(/[\u0000- \u007f]/g, '')
  if (/^(https?:\/\/|mailto:)/i.test(url)) return url
  return null
}

const FENCE = /^ {0,3}(`{3,}|~{3,})\s*([^`\s]*)/
const HEADING = /^ {0,3}(#{1,6})(?:\s+(.*?))?\s*$/
const HR = /^ {0,3}([-*_])(?:[ \t]*\1){2,}[ \t]*$/
const QUOTE = /^ {0,3}> ?/
const LIST = /^( {0,3})([-*+]|\d{1,9}[.)])(?:[ \t]+(.*))?$/
const TABLE_RULE = /^\s*\|?\s*:?-+:?\s*(\|\s*:?-+:?\s*)*\|?\s*$/

function indentOf(line: string) {
  return line.length - line.trimStart().length
}

function startsBlock(line: string) {
  return FENCE.test(line) || HEADING.test(line) || HR.test(line) || QUOTE.test(line) || LIST.test(line)
}

export function parseMarkdown(src: string): Block[] {
  return parseBlocks(src.replace(/\r\n?/g, '\n').replace(/\t/g, '    ').split('\n'), 0)
}

function parseBlocks(lines: string[], depth: number): Block[] {
  const out: Block[] = []
  let i = 0
  while (i < lines.length) {
    const line = lines[i]!
    if (!line.trim()) {
      i++
      continue
    }

    const fence = FENCE.exec(line)
    if (fence) {
      const mark = fence[1]!
      const body: string[] = []
      i++
      while (i < lines.length) {
        const l = lines[i]!
        const close = /^ {0,3}(`{3,}|~{3,})\s*$/.exec(l)
        if (close && close[1]![0] === mark[0] && close[1]!.length >= mark.length) break
        body.push(l)
        i++
      }
      i++ // closing fence (or end of input)
      out.push({ t: 'code', lang: fence[2] ?? '', v: body.join('\n') })
      continue
    }

    const h = HEADING.exec(line)
    if (h) {
      out.push({ t: 'h', level: h[1]!.length, c: parseInline((h[2] ?? '').replace(/\s+#+\s*$/, ''), depth) })
      i++
      continue
    }

    if (HR.test(line)) {
      out.push({ t: 'hr' })
      i++
      continue
    }

    if (QUOTE.test(line)) {
      const inner: string[] = []
      while (i < lines.length && QUOTE.test(lines[i]!)) inner.push(lines[i++]!.replace(QUOTE, ''))
      out.push(depth >= MAX_DEPTH ? { t: 'p', c: [{ t: 'text', v: inner.join(' ') }] } : { t: 'quote', c: parseBlocks(inner, depth + 1) })
      continue
    }

    const li = LIST.exec(line)
    if (li) {
      const r = parseList(lines, i, depth)
      out.push(r.block)
      i = r.next
      continue
    }

    const next = lines[i + 1]
    if (line.includes('|') && next !== undefined && TABLE_RULE.test(next) && next.includes('-')) {
      const r = parseTable(lines, i, depth)
      out.push(r.block)
      i = r.next
      continue
    }

    // Paragraph, possibly a setext heading.
    const para: string[] = [line.trim()]
    i++
    while (i < lines.length) {
      const l = lines[i]!
      if (!l.trim()) break
      if (/^ {0,3}=+\s*$/.test(l) || /^ {0,3}-+\s*$/.test(l)) {
        out.push({ t: 'h', level: l.trim()[0] === '=' ? 1 : 2, c: parseInline(para.join('\n'), depth) })
        para.length = 0
        i++
        break
      }
      if (startsBlock(l)) break
      para.push(l.trim())
      i++
    }
    if (para.length) out.push({ t: 'p', c: parseInline(para.join('\n'), depth) })
  }
  return out
}

function parseList(lines: string[], start: number, depth: number): { block: Block; next: number } {
  const first = LIST.exec(lines[start]!)!
  const ordered = /\d/.test(first[2]!)
  const base = first[1]!.length
  const items: Block[][] = []
  let i = start
  while (i < lines.length) {
    // Blank lines between items: keep going only if a sibling follows.
    if (!lines[i]!.trim()) {
      let j = i
      while (j < lines.length && !lines[j]!.trim()) j++
      const m = j < lines.length ? LIST.exec(lines[j]!) : null
      if (!m || /\d/.test(m[2]!) !== ordered || m[1]!.length > base + 1) break
      i = j
    }
    const m = LIST.exec(lines[i]!)
    if (!m || /\d/.test(m[2]!) !== ordered || m[1]!.length > base + 1) break
    const contentIndent = m[1]!.length + m[2]!.length + 1
    const body: string[] = [m[3] ?? '']
    i++
    while (i < lines.length) {
      const l = lines[i]!
      if (!l.trim()) {
        let j = i
        while (j < lines.length && !lines[j]!.trim()) j++
        if (j < lines.length && indentOf(lines[j]!) >= contentIndent) {
          body.push('')
          i++
          continue
        }
        break
      }
      if (indentOf(l) >= contentIndent) {
        body.push(l.slice(contentIndent))
        i++
        continue
      }
      if (startsBlock(l)) break
      body.push(l.trim()) // lazy continuation of the item's paragraph
      i++
    }
    items.push(depth >= MAX_DEPTH ? [{ t: 'p', c: [{ t: 'text', v: body.join(' ') }] }] : parseBlocks(body, depth + 1))
  }
  return { block: { t: 'list', ordered, start: ordered ? parseInt(first[2]!, 10) : 1, items }, next: i }
}

function splitRow(line: string): string[] {
  let s = line.trim()
  if (s.startsWith('|')) s = s.slice(1)
  if (s.endsWith('|') && !s.endsWith('\\|')) s = s.slice(0, -1)
  const cells: string[] = []
  let cur = ''
  for (let i = 0; i < s.length; i++) {
    if (s[i] === '\\' && s[i + 1] === '|') {
      cur += '|'
      i++
    } else if (s[i] === '|') {
      cells.push(cur.trim())
      cur = ''
    } else cur += s[i]
  }
  cells.push(cur.trim())
  return cells
}

function parseTable(lines: string[], start: number, depth: number): { block: Block; next: number } {
  const head = splitRow(lines[start]!)
  const align: Align[] = splitRow(lines[start + 1]!).map((c) => {
    const l = c.startsWith(':')
    const r = c.endsWith(':')
    return l && r ? 'center' : r ? 'right' : l ? 'left' : null
  })
  const rows: Inline[][][] = []
  let i = start + 2
  while (i < lines.length && lines[i]!.trim() && lines[i]!.includes('|')) {
    const cells = splitRow(lines[i]!)
    rows.push(head.map((_, k) => parseInline(cells[k] ?? '', depth)))
    i++
  }
  return { block: { t: 'table', align: head.map((_, k) => align[k] ?? null), head: head.map((c) => parseInline(c, depth)), rows }, next: i }
}

const PUNCT = /[!-/:-@[-`{-~]/
const AUTOLINK = /^https?:\/\/[^\s<>()]*[^\s<>().,;:!?'"]/i

/** Inline spans. Unmatched markers stay literal text. */
export function parseInline(src: string, depth = 0): Inline[] {
  const out: Inline[] = []
  let text = ''
  const flush = () => {
    if (text) out.push({ t: 'text', v: text })
    text = ''
  }
  const push = (n: Inline) => {
    flush()
    out.push(n)
  }
  const inner = (s: string) => (depth >= MAX_DEPTH ? [{ t: 'text' as const, v: s }] : parseInline(s, depth + 1))

  let i = 0
  while (i < src.length) {
    const c = src[i]!
    const rest = src.slice(i)

    if (c === '\\' && i + 1 < src.length && PUNCT.test(src[i + 1]!)) {
      text += src[i + 1]
      i += 2
      continue
    }
    if (c === '\\' && src[i + 1] === '\n') {
      push({ t: 'br' })
      i += 2
      continue
    }
    if (c === '\n') {
      // Two trailing spaces make a hard break; otherwise a soft one.
      if (text.endsWith('  ')) {
        text = text.replace(/ +$/, '')
        push({ t: 'br' })
      } else {
        text = text.replace(/ +$/, '') + ' '
      }
      i++
      continue
    }
    if (c === '`') {
      const run = /^`+/.exec(rest)![0]
      const end = find(src, run, i + run.length)
      if (end !== -1) {
        let v = src.slice(i + run.length, end).replace(/\n/g, ' ')
        if (v.startsWith(' ') && v.endsWith(' ') && v.trim()) v = v.slice(1, -1)
        push({ t: 'code', v })
        i = end + run.length
        continue
      }
      text += run
      i += run.length
      continue
    }
    if ((c === '*' || c === '_') && src[i + 1] === c) {
      const end = find(src, c + c, i + 2)
      if (end > i + 2 && !(c === '_' && /\w/.test(src[i - 1] ?? ''))) {
        push({ t: 'strong', c: inner(src.slice(i + 2, end)) })
        i = end + 2
        continue
      }
    }
    if ((c === '*' || c === '_') && src[i + 1] !== c && src[i + 1] !== ' ' && src[i + 1] !== undefined) {
      if (!(c === '_' && /\w/.test(src[i - 1] ?? ''))) {
        let end = -1
        for (let j = i + 2, lim = Math.min(src.length, i + LOOKAHEAD); j < lim; j++) {
          if (src[j] === '\\') {
            j++
            continue
          }
          if (src[j] !== c) continue
          if (src[j + 1] === c) {
            j++ // a ** / __ pair belongs to strong, not to this emphasis
            continue
          }
          if (src[j - 1] === ' ' || (c === '_' && /\w/.test(src[j + 1] ?? ''))) continue
          end = j
          break
        }
        if (end !== -1) {
          push({ t: 'em', c: inner(src.slice(i + 1, end)) })
          i = end + 1
          continue
        }
      }
    }
    if (c === '~' && src[i + 1] === '~') {
      const end = find(src, '~~', i + 2)
      if (end > i + 2) {
        push({ t: 'del', c: inner(src.slice(i + 2, end)) })
        i = end + 2
        continue
      }
    }
    if (c === '[' || (c === '!' && src[i + 1] === '[')) {
      const image = c === '!'
      const open = image ? i + 1 : i
      const close = matchBracket(src, open)
      if (close !== -1 && src[close + 1] === '(') {
        const end = find(src, ')', close + 2)
        if (end !== -1) {
          const target = src.slice(close + 2, end).trim().split(/\s+/)[0] ?? ''
          const label = src.slice(open + 1, close)
          const written = target.replace(/^<|>$/g, '')
          const href = safeHref(written)
          const content: Inline[] = image ? [{ t: 'text', v: label || 'Image' }] : inner(label)
          push({ t: 'link', href, c: content, target: written })
          i = end + 1
          continue
        }
      }
    }
    if (c === '<') {
      const m = /^<((?:https?:\/\/|mailto:)[^\s<>]+)>/i.exec(rest)
      if (m) {
        push({ t: 'link', href: safeHref(m[1]!), c: [{ t: 'text', v: m[1]!.replace(/^mailto:/i, '') }] })
        i += m[0].length
        continue
      }
    }
    if ((c === 'h' || c === 'H') && !/\w/.test(src[i - 1] ?? '')) {
      const m = AUTOLINK.exec(rest)
      if (m) {
        push({ t: 'link', href: safeHref(m[0]), c: [{ t: 'text', v: m[0] }] })
        i += m[0].length
        continue
      }
    }
    text += c
    i++
  }
  flush()
  return out
}

// Markers only pair up within this many characters, so a long paragraph full
// of unmatched * or ` stays linear instead of rescanning to the end each time.
const LOOKAHEAD = 2000

function find(s: string, needle: string, from: number): number {
  const k = s.slice(from, from + LOOKAHEAD).indexOf(needle)
  return k === -1 ? -1 : from + k
}

function matchBracket(s: string, open: number): number {
  let depth = 0
  for (let i = open, lim = Math.min(s.length, open + LOOKAHEAD); i < lim; i++) {
    if (s[i] === '\\') {
      i++
      continue
    }
    if (s[i] === '[') depth++
    else if (s[i] === ']' && --depth === 0) return i
  }
  return -1
}

// --- rendering -------------------------------------------------------------

function renderInline(nodes: Inline[]): ReactNode {
  return nodes.map((n, i) => {
    switch (n.t) {
      case 'text':
        return <Fragment key={i}>{n.v}</Fragment>
      case 'code':
        return <code key={i}>{n.v}</code>
      case 'strong':
        return <strong key={i}>{renderInline(n.c)}</strong>
      case 'em':
        return <em key={i}>{renderInline(n.c)}</em>
      case 'del':
        return <del key={i}>{renderInline(n.c)}</del>
      case 'br':
        return <br key={i} />
      case 'link':
        return n.href ? (
          <a key={i} href={n.href} target="_blank" rel="noopener noreferrer nofollow">
            {renderInline(n.c)}
          </a>
        ) : (
          <Fragment key={i}>{renderInline(n.c)}</Fragment>
        )
    }
  })
}

/** The plain text of inline content (headings' anchors, tables of contents). */
export function inlineText(nodes: Inline[]): string {
  return nodes.map((n) => (n.t === 'text' || n.t === 'code' ? n.v : n.t === 'br' ? ' ' : inlineText(n.c))).join('')
}

/** A heading's anchor: lower case, words joined by hyphens. */
export function headingSlug(nodes: Inline[]): string {
  return inlineText(nodes)
    .toLowerCase()
    .replace(/[^a-z0-9]+/g, '-')
    .replace(/^-|-$/g, '')
}

function renderBlocks(blocks: Block[], tight = false, anchors = false): ReactNode {
  return blocks.map((b, i) => {
    switch (b.t) {
      case 'h': {
        const H = `h${b.level}` as 'h1'
        return (
          <H key={i} id={anchors ? headingSlug(b.c) : undefined}>
            {renderInline(b.c)}
          </H>
        )
      }
      case 'p':
        return tight ? <Fragment key={i}>{renderInline(b.c)}</Fragment> : <p key={i}>{renderInline(b.c)}</p>
      case 'code':
        return (
          <pre key={i} data-lang={b.lang || undefined}>
            <code>{b.v}</code>
          </pre>
        )
      case 'quote':
        return <blockquote key={i}>{renderBlocks(b.c)}</blockquote>
      case 'hr':
        return <hr key={i} />
      case 'list': {
        const items = b.items.map((item, k) => <li key={k}>{renderBlocks(item, item.length === 1 && item[0]!.t === 'p')}</li>)
        return b.ordered ? (
          <ol key={i} start={b.start !== 1 ? b.start : undefined}>
            {items}
          </ol>
        ) : (
          <ul key={i}>{items}</ul>
        )
      }
      case 'table':
        return (
          <div key={i} className="md-table">
            <table>
              <thead>
                <tr>
                  {b.head.map((c, k) => (
                    <th key={k} style={b.align[k] ? { textAlign: b.align[k]! } : undefined}>
                      {renderInline(c)}
                    </th>
                  ))}
                </tr>
              </thead>
              <tbody>
                {b.rows.map((r, k) => (
                  <tr key={k}>
                    {r.map((c, j) => (
                      <td key={j} style={b.align[j] ? { textAlign: b.align[j]! } : undefined}>
                        {renderInline(c)}
                      </td>
                    ))}
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )
    }
  })
}

/** `anchors` gives top-level headings ids (headingSlug), for documents with a table of contents. */
export function Markdown({ source, className = '', anchors = false }: { source: string; className?: string; anchors?: boolean }) {
  return <div className={`md ${className}`}>{renderBlocks(parseMarkdown(source), false, anchors)}</div>
}
