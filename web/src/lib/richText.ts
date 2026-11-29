/**
 * A share link's message: the little formatting the editor makes, and nothing
 * else. The server cleans it the same way when it is saved
 * (api/internal/core/linkmessage.go); this copy cleans what is pasted into the
 * editor and, once more, what the public page shows.
 */

const KEEP = new Set(['p', 'br', 'strong', 'em', 'u', 's', 'ul', 'ol', 'li', 'h2', 'h3', 'blockquote', 'a'])
const ALIAS: Record<string, string> = { b: 'strong', i: 'em', div: 'p', strike: 's', del: 's', h1: 'h2', h4: 'h3', h5: 'h3', h6: 'h3' }
const DROP = new Set(['script', 'style', 'template', 'iframe', 'object', 'embed', 'noscript', 'svg', 'math', 'head', 'title', 'textarea', 'select', 'button'])
/** These stand on their own; anything else at the top is gathered into paragraphs. */
const BLOCKS = new Set(['p', 'ul', 'ol', 'li', 'h2', 'h3', 'blockquote'])

/** A link's address, only when it is a whole http(s) or mailto one. */
export function safeHref(raw: string): string | null {
  const v = raw.trim()
  if (!/^(https?:\/\/|mailto:)/i.test(v)) return null
  try {
    new URL(v)
    return v
  } catch {
    return null
  }
}

const tagOf = (el: Element) => {
  const t = el.tagName.toLowerCase()
  return ALIAS[t] ?? t
}

const escapeText = (s: string) => s.replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;').replace(/\u00a0/g, '&nbsp;')
const escapeAttr = (s: string) => escapeText(s).replace(/"/g, '&quot;')

/** One node as kept, and whether it has any words. Elements with none (an empty paragraph or list item) go. */
function render(n: Node, inLink: boolean): [string, boolean] {
  if (n.nodeType === Node.TEXT_NODE) {
    const t = n.textContent ?? ''
    return [escapeText(t), t.trim() !== '']
  }
  if (n.nodeType !== Node.ELEMENT_NODE) return ['', false]
  const el = n as Element
  if (DROP.has(el.tagName.toLowerCase())) return ['', false]
  const tag = tagOf(el)
  let keep = KEEP.has(tag)
  const href = tag === 'a' ? safeHref(el.getAttribute('href') ?? '') : null
  // A link inside a link, or one with no address worth keeping, is its words.
  if (tag === 'a') keep = keep && !inLink && !!href
  if (!keep) return renderChildren(el, inLink)
  if (tag === 'br') return ['<br>', false]
  const [inner, words] = renderChildren(el, inLink || tag === 'a')
  if (!words) return ['', false]
  const open = tag === 'a' ? `<a href="${escapeAttr(href!)}" target="_blank" rel="noopener noreferrer nofollow">` : `<${tag}>`
  return [`${open}${inner}</${tag}>`, true]
}

function renderChildren(el: Node, inLink: boolean): [string, boolean] {
  let s = ''
  let words = false
  for (const c of Array.from(el.childNodes)) {
    const [cs, w] = render(c, inLink)
    s += cs
    words ||= w
  }
  return [s, words]
}

/** What stands at the top once wrappers that are not kept (a span, a font) are looked through. */
function topLevel(nodes: Node[], out: Node[] = []): Node[] {
  for (const n of nodes) {
    if (n.nodeType === Node.ELEMENT_NODE) {
      const el = n as Element
      if (DROP.has(el.tagName.toLowerCase())) continue
      if (!KEEP.has(tagOf(el))) {
        topLevel(Array.from(el.childNodes), out)
        continue
      }
    }
    out.push(n)
  }
  return out
}

/** Keeps the allowed tags (no attributes but a link's address); loose lines become paragraphs, empty ones go. */
export function cleanMessage(html: string): string {
  if (!html) return ''
  const doc = new DOMParser().parseFromString(`<body>${html}</body>`, 'text/html')
  let out = ''
  let para = ''
  let paraWords = false
  const flush = () => {
    if (paraWords) out += `<p>${para.trim()}</p>`
    para = ''
    paraWords = false
  }
  for (const n of topLevel(Array.from(doc.body.childNodes))) {
    const [s, w] = render(n, false)
    if (n.nodeType === Node.ELEMENT_NODE && BLOCKS.has(tagOf(n as Element))) {
      flush()
      out += s
    } else {
      para += s
      paraWords ||= w
    }
  }
  flush()
  return out
}

/** No words in it: the editor left with an empty line, say. Saved as no message. */
export function messageIsEmpty(html: string | null | undefined): boolean {
  return !html || cleanMessage(html) === ''
}
