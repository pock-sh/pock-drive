import { describe, expect, it } from 'vitest'
import { formatEta, formatRate, HISTORY_SECONDS, noThroughput, sample, secondsLeft, type Throughput } from './throughput'

const MB = 1024 * 1024

/** Samples one second apart, starting at t=1s. */
function run(loads: number[]): Throughput {
  return loads.reduce((t, loaded, i) => sample(t, loaded, (i + 1) * 1000), noThroughput)
}

describe('throughput', () => {
  it('turns byte counts into a per-second history', () => {
    const t = run([0, 2 * MB, 4 * MB, 7 * MB])
    expect(t.history).toEqual([2 * MB, 2 * MB, 3 * MB])
    expect(t.rate).toBeGreaterThan(2 * MB)
    expect(t.rate).toBeLessThan(3 * MB)
  })

  it('treats a drop (a canceled file) as no progress', () => {
    expect(run([0, 10 * MB, 4 * MB]).history).toEqual([10 * MB, 0])
  })

  it('keeps only the last minute', () => {
    const t = run(Array.from({ length: HISTORY_SECONDS + 20 }, (_, i) => i * MB))
    expect(t.history).toHaveLength(HISTORY_SECONDS)
  })

  it('ignores a repeated timestamp', () => {
    const t = run([0, MB])
    expect(sample(t, 5 * MB, t.lastAt)).toBe(t)
  })

  it('guesses time left only with enough history and recent progress', () => {
    expect(secondsLeft(run([0, MB, 2 * MB]), 100 * MB)).toBeNull()
    const steady = run([0, MB, 2 * MB, 3 * MB, 4 * MB])
    expect(secondsLeft(steady, 60 * MB)).toBeCloseTo(60, 0)
    expect(secondsLeft(steady, 0)).toBeNull()
    const stalled = run([0, MB, 2 * MB, 3 * MB, 3 * MB, 3 * MB, 3 * MB, 3 * MB, 3 * MB])
    expect(secondsLeft(stalled, 60 * MB)).toBeNull()
  })

  it('words the time left coarsely', () => {
    expect(formatEta(null)).toBeNull()
    expect(formatEta(4)).toBe('A few seconds left')
    expect(formatEta(41)).toBe('About 50 s left')
    expect(formatEta(185)).toBe('About 3 min left')
    expect(formatEta(3600)).toBe('About 1 h left')
    expect(formatEta(5000)).toBe('About 1 h 23 min left')
    expect(formatEta(3 * 86400)).toBe('About 3 days left')
    expect(formatRate(12.4 * MB)).toBe('12.4 MB/s')
  })
})
