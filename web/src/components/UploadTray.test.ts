import { describe, expect, it } from 'vitest'
import { finishedTitle } from './UploadTray'

describe('finishedTitle', () => {
  it('names every outcome of a batch, so no file is left out silently', () => {
    expect(finishedTitle({ done: 3, already: 0, failed: 0 })).toBe('3 uploaded')
    expect(finishedTitle({ done: 3, already: 2, failed: 1 })).toBe('3 uploaded, 2 already here, 1 failed')
    expect(finishedTitle({ done: 0, already: 5, failed: 0 }, 2)).toBe('0 uploaded, 5 already here, 2 kept as they were')
  })
})
