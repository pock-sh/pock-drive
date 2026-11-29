import { describe, expect, it } from 'vitest'
import { shellShortcut } from './keys'

const key = (k: string, init: KeyboardEventInit = {}, target: EventTarget = document.body) => {
  const e = new KeyboardEvent('keydown', { key: k, ...init })
  Object.defineProperty(e, 'target', { value: target })
  return e
}

describe('shellShortcut', () => {
  it('opens search and the cheat sheet on the page', () => {
    expect(shellShortcut(key('/'), false)).toBe('search')
    expect(shellShortcut(key('?', { shiftKey: true }), false)).toBe('shortcuts')
  })

  it('opens the cheat sheet from inside a dialog, but not search behind it', () => {
    expect(shellShortcut(key('?', { shiftKey: true }), true)).toBe('shortcuts')
    expect(shellShortcut(key('/'), true)).toBeNull()
    expect(shellShortcut(key('k', { ctrlKey: true, metaKey: true }), true)).toBeNull()
  })

  it('leaves typing alone', () => {
    const input = document.createElement('input')
    expect(shellShortcut(key('?', { shiftKey: true }, input), true)).toBeNull()
    expect(shellShortcut(key('?', { shiftKey: true }, input), false)).toBeNull()
  })
})
