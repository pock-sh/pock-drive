import { describe, expect, it } from 'vitest'
import { batchOutcome, names, thanksDetail, thanksHeadline } from './uploadOutcome'
import type { UploadTask } from './upload'

const task = (name: string, status: UploadTask['status']) => ({ id: name, name, size: 1, mime: '', parentId: 'p', status, loaded: 0, attempts: 1 }) as UploadTask

describe('the thank-you after an upload link batch', () => {
  it('thanks plainly when everything went', () => {
    const o = batchOutcome([task('a.png', 'done'), task('b.png', 'done')])
    expect(thanksHeadline(o)).toBe('Thank you. 2 files sent.')
    expect(thanksDetail(o)).toEqual(['They’re with us now. Add more below, or close this page.'])
  })

  it('says how many of the batch went and names the ones that did not', () => {
    const o = batchOutcome([task('photo-1.png', 'done'), task('photo-2.png', 'done'), task('photo-3.png', 'canceled'), task('photo-4.png', 'done'), task('photo-5.png', 'error')])
    expect(thanksHeadline(o)).toBe('Thank you. 3 of 5 files sent.')
    expect(thanksDetail(o)).toEqual([
      '“photo-5.png” didn’t go. Try it again below.',
      'You stopped “photo-3.png”, so it wasn’t sent.',
      'The files that went are with us now.',
    ])
  })

  it('keeps long lists of names short', () => {
    expect(names(['a', 'b'])).toBe('“a” and “b”')
    expect(names(['a', 'b', 'c'])).toBe('“a”, “b” and “c”')
    expect(names(['a', 'b', 'c', 'd', 'e'])).toBe('“a”, “b” and 3 more')
  })
})
