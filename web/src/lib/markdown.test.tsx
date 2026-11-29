import { renderToStaticMarkup } from 'react-dom/server'
import { describe, expect, it } from 'vitest'
import { Markdown, parseInline, parseMarkdown, safeHref } from './markdown'

const html = (src: string) => renderToStaticMarkup(<Markdown source={src} />)

describe('Markdown safety', () => {
  it('shows raw HTML as text, never as markup', () => {
    const out = html('Hello <script>alert(1)</script> <img src=x onerror=alert(1)>')
    expect(out).not.toContain('<script')
    expect(out).not.toContain('<img')
    expect(out).toContain('&lt;script&gt;alert(1)&lt;/script&gt;')
    expect(out).toContain('&lt;img src=x onerror=alert(1)&gt;')
  })
  it('escapes HTML inside code, headings, tables and link text', () => {
    const out = html('# <b>x</b>\n\n`<i>`\n\n```\n</pre><script>\n```\n\n| <u>a</u> |\n| - |\n| <s>b</s> |\n\n[<em>t</em>](https://ok.example)')
    expect(out).not.toMatch(/<(b|i|u|s|script)>/)
    expect(out).toContain('&lt;/pre&gt;&lt;script&gt;')
    expect(out).toContain('<a href="https://ok.example"')
  })
  it('drops dangerous link targets but keeps the text', () => {
    for (const bad of ['javascript:alert(1)', 'JaVaScRiPt:alert(1)', ' java\tscript:alert(1)', 'data:text/html,<script>', 'vbscript:x', '/relative', '#frag']) {
      expect(safeHref(bad)).toBeNull()
    }
    const out = html('[click](javascript:alert(1))')
    expect(out).not.toContain('href')
    expect(out).toContain('click')
  })
  it('keeps http(s) and mailto links and opens them safely', () => {
    expect(safeHref('https://pock.example/x?y=1')).toBe('https://pock.example/x?y=1')
    expect(safeHref('mailto:a@pock.example')).toBe('mailto:a@pock.example')
    const out = html('See https://pock.example/docs.')
    expect(out).toContain('<a href="https://pock.example/docs" target="_blank" rel="noopener noreferrer nofollow">https://pock.example/docs</a>.')
  })
  it('renders images as links, without loading them', () => {
    const out = html('![Site plan](https://example.com/plan.png)')
    expect(out).not.toContain('<img')
    expect(out).toContain('<a href="https://example.com/plan.png"')
    expect(out).toContain('Site plan')
  })
  it('escapes attribute-breaking characters in URLs', () => {
    const out = html('[x](https://a.example/"onmouseover="alert(1))')
    expect(out).not.toContain('" onmouseover')
    expect(out).not.toMatch(/href="[^"]*"onmouseover/)
  })
})

describe('parseMarkdown', () => {
  it('parses headings, paragraphs, rules and code fences', () => {
    const b = parseMarkdown('# Title\n\nSome *em* and **strong**.\n\n---\n\n```ts\nconst a = 1\n```')
    expect(b.map((x) => x.t)).toEqual(['h', 'p', 'hr', 'code'])
    expect(b[0]).toMatchObject({ t: 'h', level: 1 })
    expect(b[3]).toEqual({ t: 'code', lang: 'ts', v: 'const a = 1' })
  })
  it('parses setext headings', () => {
    expect(parseMarkdown('Title\n=====\nSub\n---')).toMatchObject([
      { t: 'h', level: 1 },
      { t: 'h', level: 2 },
    ])
  })
  it('parses nested lists and ordered starts', () => {
    const [list] = parseMarkdown('3. one\n4. two\n   - a\n   - b\n')
    expect(list).toMatchObject({ t: 'list', ordered: true, start: 3 })
    if (list?.t !== 'list') throw new Error('not a list')
    expect(list.items).toHaveLength(2)
    expect(list.items[1]!.map((x) => x.t)).toEqual(['p', 'list'])
  })
  it('parses block quotes and tables', () => {
    const b = parseMarkdown('> quoted\n> more\n\n| a | b |\n|:--|--:|\n| 1 | 2 |')
    expect(b[0]).toMatchObject({ t: 'quote' })
    expect(b[1]).toMatchObject({ t: 'table', align: ['left', 'right'] })
  })
  it('survives deep nesting without blowing the stack', () => {
    expect(() => parseMarkdown('>'.repeat(5000) + ' x')).not.toThrow()
    expect(() => parseInline('*'.repeat(5000))).not.toThrow()
  })
})

describe('parseInline', () => {
  it('handles code spans, emphasis, strikethrough and escapes', () => {
    expect(parseInline('a `b*c*` d')).toEqual([{ t: 'text', v: 'a ' }, { t: 'code', v: 'b*c*' }, { t: 'text', v: ' d' }])
    expect(parseInline('**x** _y_ ~~z~~')).toEqual([
      { t: 'strong', c: [{ t: 'text', v: 'x' }] },
      { t: 'text', v: ' ' },
      { t: 'em', c: [{ t: 'text', v: 'y' }] },
      { t: 'text', v: ' ' },
      { t: 'del', c: [{ t: 'text', v: 'z' }] },
    ])
    expect(parseInline('\\*not em\\*')).toEqual([{ t: 'text', v: '*not em*' }])
    expect(parseInline('snake_case_name')).toEqual([{ t: 'text', v: 'snake_case_name' }])
  })
})
