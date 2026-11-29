import { describe, expect, it } from 'vitest'
import type { Generated } from '../api/types'
import { generatedSize, progressFraction, progressText, rowStateText, stateTitle, stepName, suggestedFiles, suggestedToast, takesChanges } from './generated'

describe('generated files: words and numbers', () => {
  it('names known operations and falls back to “Working”', () => {
    expect(stepName('magick.resize')).toBe('Resizing')
    expect(stepName('magick.convert')).toBe('Converting')
    expect(stepName('rosetta.convert')).toBe('Converting model')
    expect(stepName('test.upper')).toBe('Working')
    expect(stepName(undefined)).toBe('Working')
  })

  it('places the bar by finished steps plus the running step’s own percentage', () => {
    expect(progressFraction({ run_id: 'r', step: 2, steps: 3, label: 'x' })).toBeCloseTo(1 / 3)
    expect(progressFraction({ run_id: 'r', step: 2, steps: 4, label: 'x', percent: 50 })).toBeCloseTo(0.375)
    expect(progressFraction({ run_id: 'r', step: 1, steps: 1, label: 'x', percent: 120 })).toBe(1)
    expect(progressFraction({ run_id: 'r', step: 0, steps: 0, label: 'x' })).toBeNull()
    expect(progressFraction(undefined)).toBeNull()
  })

  it('says the step only when there is more than one', () => {
    expect(progressText({ run_id: 'r', step: 2, steps: 3, label: 'magick.resize' })).toBe('Step 2 of 3 · Resizing')
    expect(progressText({ run_id: 'r', step: 1, steps: 1, label: 'rosetta.convert', percent: 40 })).toBe('Converting model · 40%')
    expect(progressText(undefined)).toBe('Generating…')
  })

  it('marks an estimated size', () => {
    const base = { item_id: 'i', binding_id: 'b', path: 'p/a', built: false, state: 'not_built' as const }
    expect(generatedSize({ kind: 'file', size: 1_258_291, generated: { ...base, size_exact: false } })).toBe('~1.2 MB')
    expect(generatedSize({ kind: 'file', size: 1_258_291, generated: { ...base, size_exact: true } })).toBe('1.2 MB')
    // An estimate keeps two significant figures; an exact size keeps its own.
    expect(generatedSize({ kind: 'file', size: 123_456_789, generated: { ...base, size_exact: false } })).toBe('~120 MB')
    expect(generatedSize({ kind: 'file', size: 123_456_789, generated: { ...base, size_exact: true } })).toBe('118 MB')
    expect(generatedSize({ kind: 'file', size: 16_043_212, generated: { ...base, size_exact: false } })).toBe('~15 MB')
    expect(generatedSize({ kind: 'file', size: 1_500, generated: { ...base, size_exact: false } })).toBe('~1.5 KB')
    expect(generatedSize({ kind: 'file', size: 987, generated: { ...base, size_exact: false } })).toBe('~990 B')
  })
})

describe('a file that failed last time', () => {
  const base = { item_id: 'i', binding_id: 'b', path: 'p/a', built: false, size_exact: false }
  it('says so quietly once the back-off is over, and that opening tries again', () => {
    const g = { ...base, state: 'not_built' as const, last_error_step: 'magick.resize', last_failed_at: '2026-11-18T01:00:00Z' }
    expect(rowStateText(g)).toBe('Couldn’t be generated last time · opens will try again')
    expect(stateTitle(g)).toBe('Couldn’t be generated last time (resizing failed) · opens will try again')
    expect(rowStateText({ ...base, state: 'not_built' })).toBe('Made when opened')
    expect(rowStateText({ ...g, state: 'building' })).toBe('Generating…')
  })
})

describe('generated folders that take suggested changes (write-backs)', () => {
  const gen = (write_back?: Generated['write_back']) => ({ kind: 'folder' as const, generated: { write_back } as Generated })
  it('takes changes only when the rule keeps them and you may write', () => {
    expect(takesChanges(gen('capture'))).toBe(true)
    expect(takesChanges(gen('signal'))).toBe(false)
    expect(takesChanges(gen(undefined))).toBe(false)
    expect(takesChanges({ kind: 'file', generated: { write_back: 'capture' } as Generated })).toBe(false)
    expect(takesChanges({ kind: 'folder', generated: undefined })).toBe(false)
    expect(takesChanges(null)).toBe(false)
  })

  it('sends files at the top and says what was left out', () => {
    const files = [{ dirs: [] }, { dirs: ['sub'] }, { dirs: [] }]
    expect(suggestedFiles(files)).toEqual({ send: [files[0], files[2]], skipped: 1 })
    expect(suggestedToast(1, 0, 'revit-2048')).toBe('Sending a suggested change to revit-2048 for processing. The files shown here stay the generated ones.')
    expect(suggestedToast(2, 1, 'x')).toBe('Sending 2 suggested changes to x for processing. The files shown here stay the generated ones. One file in folders wasn’t sent: add files, not folders.')
    expect(suggestedToast(0, 3, 'x')).toBe('3 files in folders weren’t sent: add files, not folders.')
  })
})
