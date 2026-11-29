import { describe, expect, it } from 'vitest'
import { cleanMessage, messageIsEmpty, safeHref } from './richText'

describe('cleanMessage', () => {
  it('keeps the formatting the editor makes', () => {
    expect(cleanMessage('<p>Hi <b>Sam</b> and <i>Jo</i></p><ul><li>one</li></ul>')).toBe('<p>Hi <strong>Sam</strong> and <em>Jo</em></p><ul><li>one</li></ul>')
    expect(cleanMessage('<div>One</div><div>Two<br></div>')).toBe('<p>One</p><p>Two<br></p>')
  })

  it('drops attributes, scripts and anything not allowed', () => {
    expect(cleanMessage('<p style="color:red" onclick="x()">Hi</p>')).toBe('<p>Hi</p>')
    expect(cleanMessage('<script>alert(1)</script><img src=x onerror="alert(1)"><p>ok</p>')).toBe('<p>ok</p>')
    expect(cleanMessage('<span class="x">plain</span> <font>text</font>')).toBe('<p>plain text</p>')
  })

  it('keeps only whole http(s) and mailto links, opened in a new tab', () => {
    expect(cleanMessage('<a href="https://pock.example" onclick="x()">site</a>')).toBe('<p><a href="https://pock.example" target="_blank" rel="noopener noreferrer nofollow">site</a></p>')
    expect(cleanMessage('<a href="javascript:alert(1)">bad</a>')).toBe('<p>bad</p>')
    expect(cleanMessage('<a href="/api/v1/admin">rel</a>')).toBe('<p>rel</p>')
  })
})

describe('cleanMessage on what the editor leaves', () => {
  it('puts a bare first line in a paragraph and drops empty ones', () => {
    expect(cleanMessage('Hi Sam, <strong>please</strong>&nbsp;send.<p></p><ul><li>Plans</li><li><br></li></ul><p>Questions</p><p><br></p>')).toBe(
      '<p>Hi Sam, <strong>please</strong>&nbsp;send.</p><ul><li>Plans</li></ul><p>Questions</p>',
    )
    expect(cleanMessage('one<br>two<div>three</div>')).toBe('<p>one<br>two</p><p>three</p>')
    expect(cleanMessage('<p>a &lt;b&gt; &amp; "c"</p>')).toBe('<p>a &lt;b&gt; &amp; "c"</p>')
  })
})

describe('messageIsEmpty', () => {
  it('treats an editor with no words as no message', () => {
    expect(messageIsEmpty('')).toBe(true)
    expect(messageIsEmpty('<p><br></p>')).toBe(true)
    expect(messageIsEmpty('<p> </p><ul><li></li></ul>')).toBe(true)
    expect(messageIsEmpty('<p>Hello</p>')).toBe(false)
  })
})

describe('safeHref', () => {
  it('accepts whole web and mail addresses only', () => {
    expect(safeHref(' https://pock.example/a ')).toBe('https://pock.example/a')
    expect(safeHref('mailto:hi@pock.example')).toBe('mailto:hi@pock.example')
    expect(safeHref('pock.example')).toBeNull()
    expect(safeHref('data:text/html,hi')).toBeNull()
  })
})
