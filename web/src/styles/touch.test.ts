import { readFileSync } from 'node:fs'
import { describe, expect, it } from 'vitest'

const css = (f: string) => readFileSync(`${process.cwd()}/src/styles/${f}`, 'utf8').replace(/\s+/g, ' ')

describe('sidebar and touch styles', () => {
  it('touch-only screens hide keyboard hints', () => {
    expect(css('app.css')).toMatch(/@media \(hover: none\) and \(pointer: coarse\) \{ \.menu-shortcut, \.kbd, \.sidebar-foot \{ display: none; \}/)
  })

  it('a pin cover keeps its 18px box (the label grows, not the cover)', () => {
    expect(css('pins.css')).toContain('.pin .nav-item > span.pin-cover { flex: none; }')
  })

  it('toasts have an edge of their own over the navy sidebar', () => {
    expect(css('app.css')).toContain('outline: 1px solid color-mix(in srgb, var(--bg) 24%, transparent);')
  })
})
