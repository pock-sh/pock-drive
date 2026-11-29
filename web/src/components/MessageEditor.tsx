import { useEffect, useRef, useState, type ReactNode } from 'react'
import { cleanMessage, messageIsEmpty, safeHref } from '../lib/richText'
import { Icon } from './Icon'
import { Button, TextInput } from './ui'

type Format = 'bold' | 'italic' | 'underline' | 'insertUnorderedList' | 'insertOrderedList'
const FORMATS: Format[] = ['bold', 'italic', 'underline', 'insertUnorderedList', 'insertOrderedList']

/** The link the caret is in, if any. */
function linkAt(root: HTMLElement | null): HTMLAnchorElement | null {
  let n: Node | null = document.getSelection()?.anchorNode ?? null
  while (n && n !== root) {
    if (n instanceof HTMLAnchorElement) return n
    n = n.parentNode
  }
  return null
}

function inside(root: HTMLElement | null): boolean {
  const n = document.getSelection()?.anchorNode ?? null
  return !!root && !!n && root.contains(n)
}

/**
 * A small editor for a share link's message: bold, italic, underline, a
 * heading, lists and links, typed or pasted (pasted formatting is cleaned to
 * those). It hands back HTML; the server cleans it again when it is saved.
 */
export function MessageEditor({ id, value, onChange, placeholder, label }: { id: string; value: string; onChange: (html: string) => void; placeholder?: string; label: string }) {
  const area = useRef<HTMLDivElement>(null)
  const [on, setOn] = useState<Partial<Record<Format | 'heading' | 'link', boolean>>>({})
  const [empty, setEmpty] = useState(messageIsEmpty(value))
  const [linking, setLinking] = useState<{ range: Range | null; url: string } | null>(null)

  // What it starts with is set once; after that the editor holds its own text.
  useEffect(() => {
    if (area.current) area.current.innerHTML = cleanMessage(value)
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [])

  const look = () => {
    if (!inside(area.current)) return
    const state: typeof on = {}
    for (const f of FORMATS) state[f] = document.queryCommandState(f)
    state.heading = /^h[23]$/i.test(String(document.queryCommandValue('formatBlock')))
    state.link = !!linkAt(area.current)
    setOn(state)
  }
  useEffect(() => {
    document.addEventListener('selectionchange', look)
    return () => document.removeEventListener('selectionchange', look)
  })

  const changed = () => {
    const html = area.current?.innerHTML ?? ''
    setEmpty(messageIsEmpty(html))
    onChange(html)
  }
  const run = (cmd: string, arg?: string) => {
    area.current?.focus()
    document.execCommand('defaultParagraphSeparator', false, 'p')
    document.execCommand(cmd, false, arg)
    changed()
    look()
  }

  const startLink = () => {
    const a = linkAt(area.current)
    if (a) {
      // In a link already: take it away (its words stay).
      const r = document.createRange()
      r.selectNodeContents(a)
      const sel = document.getSelection()
      sel?.removeAllRanges()
      sel?.addRange(r)
      run('unlink')
      return
    }
    const sel = document.getSelection()
    const range = sel && sel.rangeCount && inside(area.current) ? sel.getRangeAt(0).cloneRange() : null
    setLinking({ range, url: 'https://' })
  }
  const href = linking ? safeHref(linking.url) : null
  const addLink = () => {
    if (!linking || !href) return
    area.current?.focus()
    const sel = document.getSelection()
    if (linking.range) {
      sel?.removeAllRanges()
      sel?.addRange(linking.range)
    }
    if (!linking.range || linking.range.collapsed) {
      const a = document.createElement('a')
      a.href = href
      a.textContent = href.replace(/^mailto:/i, '')
      run('insertHTML', a.outerHTML)
    } else {
      run('createLink', href)
    }
    setLinking(null)
  }

  const tool = (name: string, active: boolean | undefined, act: () => void, glyph: ReactNode) => (
    <button
      type="button"
      className={`msg-tool ${active ? 'is-on' : ''}`}
      aria-label={name}
      aria-pressed={!!active}
      title={name}
      // Keep the selection in the text while the button is pressed.
      onMouseDown={(e) => e.preventDefault()}
      onClick={act}
    >
      {glyph}
    </button>
  )

  return (
    <div className="msg-editor">
      <div className="msg-toolbar" role="toolbar" aria-label="Formatting">
        {tool('Bold (⌘B)', on.bold, () => run('bold'), <b>B</b>)}
        {tool('Italic (⌘I)', on.italic, () => run('italic'), <i>I</i>)}
        {tool('Underline (⌘U)', on.underline, () => run('underline'), <u>U</u>)}
        <span className="msg-tool-gap" aria-hidden="true" />
        {tool('Heading', on.heading, () => run('formatBlock', on.heading ? 'p' : 'h3'), <span className="msg-tool-h">H</span>)}
        {tool('Bulleted list', on.insertUnorderedList, () => run('insertUnorderedList'), <Icon name="list" size={16} />)}
        {tool('Numbered list', on.insertOrderedList, () => run('insertOrderedList'), <span className="msg-tool-ol">1.</span>)}
        {tool(on.link ? 'Remove link' : 'Link (⌘K)', on.link, startLink, <Icon name={on.link ? 'link-broken' : 'link'} size={16} />)}
      </div>
      {linking && (
        <div className="msg-link-row">
          <TextInput
            aria-label="Link address"
            autoFocus
            value={linking.url}
            onChange={(e) => setLinking({ ...linking, url: e.target.value })}
            onKeyDown={(e) => {
              if (e.key === 'Enter') {
                e.preventDefault()
                addLink()
              } else if (e.key === 'Escape') {
                e.preventDefault()
                e.stopPropagation()
                setLinking(null)
                area.current?.focus()
              }
            }}
          />
          <Button size="s" variant="primary" disabled={!href} onClick={addLink}>
            Add link
          </Button>
          <Button size="s" variant="ghost" onClick={() => setLinking(null)}>
            Cancel
          </Button>
        </div>
      )}
      <div
        ref={area}
        id={id}
        className="msg-area link-message"
        contentEditable
        suppressContentEditableWarning
        role="textbox"
        aria-multiline="true"
        aria-label={label}
        data-empty={empty}
        data-placeholder={placeholder}
        onInput={changed}
        onFocus={() => document.execCommand('defaultParagraphSeparator', false, 'p')}
        onKeyDown={(e) => {
          if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === 'k') {
            e.preventDefault()
            startLink()
          }
        }}
        onPaste={(e) => {
          e.preventDefault()
          const html = e.clipboardData.getData('text/html')
          if (html) document.execCommand('insertHTML', false, cleanMessage(html))
          else document.execCommand('insertText', false, e.clipboardData.getData('text/plain'))
          changed()
        }}
        onDrop={(e) => {
          // Files dropped here are not part of a message.
          if (e.dataTransfer.files.length) e.preventDefault()
        }}
      />
    </div>
  )
}

/** A link's message as the people who open the link see it. */
export function LinkMessage({ html, className = '' }: { html: string | null | undefined; className?: string }) {
  if (messageIsEmpty(html)) return null
  return <div className={`link-message ${className}`} dangerouslySetInnerHTML={{ __html: cleanMessage(html!) }} />
}
