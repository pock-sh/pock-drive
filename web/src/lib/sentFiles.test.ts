import { act, renderHook } from '@testing-library/react'
import { beforeEach, describe, expect, it } from 'vitest'
import { readSent, sentKey, SENT_LIMIT, useSentFiles, withDone, withStarted } from './sentFiles'

const file = (name: string, size: number, lastModified = 1_700_000_000_000) => new File([new Uint8Array(size)], name, { lastModified })

describe('sent files', () => {
  beforeEach(() => localStorage.clear())

  it('gives the same file the same key, and a changed one another', () => {
    expect(sentKey(file('a.pdf', 10), 'a.pdf')).toBe(sentKey(file('a.pdf', 10), 'a.pdf'))
    expect(sentKey(file('a.pdf', 11), 'a.pdf')).not.toBe(sentKey(file('a.pdf', 10), 'a.pdf'))
    expect(sentKey(file('a.pdf', 10, 1_700_000_000_001), 'a.pdf')).not.toBe(sentKey(file('a.pdf', 10), 'a.pdf'))
  })

  it('puts new files first, moves a file sent again to the top and keeps to the limit', () => {
    let list = withStarted([], [{ key: 'a', name: 'a', size: 1 }])
    list = withDone(list, 'a')
    list = withStarted(list, [{ key: 'b', name: 'b', size: 2 }])
    expect(list.map((f) => [f.key, f.done])).toEqual([
      ['b', false],
      ['a', true],
    ])
    list = withStarted(list, [{ key: 'a', name: 'a', size: 1 }])
    expect(list.map((f) => [f.key, f.done])).toEqual([
      ['a', false],
      ['b', false],
    ])
    const many = Array.from({ length: SENT_LIMIT + 20 }, (_, i) => ({ key: `k${i}`, name: `n${i}`, size: i }))
    expect(withStarted(list, many)).toHaveLength(SENT_LIMIT)
  })

  it('keeps one list per link in storage, and forgets it on clear', () => {
    const { result } = renderHook(() => useSentFiles('tok'))
    act(() => result.current.started([{ key: 'a', name: 'a.pdf', size: 5 }]))
    act(() => result.current.finished('a'))
    expect(result.current.sent).toMatchObject([{ key: 'a', name: 'a.pdf', size: 5, done: true }])
    expect(readSent('tok')).toHaveLength(1)
    expect(readSent('other')).toEqual([])
    act(() => result.current.clear())
    expect(result.current.sent).toEqual([])
    expect(localStorage.getItem('drive.sent.tok')).toBeNull()
  })

  it('adds to what another tab wrote instead of overwriting it', () => {
    const { result } = renderHook(() => useSentFiles('tok'))
    localStorage.setItem('drive.sent.tok', JSON.stringify([{ key: 'x', name: 'x', size: 1, at: new Date().toISOString(), done: true }]))
    act(() => result.current.started([{ key: 'y', name: 'y', size: 2 }]))
    expect(readSent('tok').map((f) => f.key)).toEqual(['y', 'x'])
  })

  it('reads damaged storage as an empty list', () => {
    localStorage.setItem('drive.sent.tok', '{not json')
    expect(readSent('tok')).toEqual([])
    localStorage.setItem('drive.sent.tok', JSON.stringify([{ key: 1 }, 'x', null]))
    expect(readSent('tok')).toEqual([])
  })
})
