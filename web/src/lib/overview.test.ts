import { describe, expect, it } from 'vitest'
import type { OverviewDay, OverviewHealth } from '../api/types'
import { byteTicks, compact, dateRange, fillDaily, fillStorage, formatAge, healthItems, niceTicks, peakOf, pivotJobs, sumOf } from './overview'

const day = (date: string, p: Partial<OverviewDay> = {}): OverviewDay => ({ date, uploads: 0, upload_bytes: 0, downloads: 0, active_users: 0, searches: 0, link_uses: 0, ...p })

describe('dateRange / fillDaily', () => {
  it('lists consecutive UTC days ending at the given one, across a month end', () => {
    expect(dateRange('2026-11-02', 4)).toEqual(['2026-10-30', '2026-10-31', '2026-11-01', '2026-11-02'])
    expect(dateRange('nope', 3)).toEqual([])
  })
  it('zero-fills gaps, sorts, and keeps exactly `days` rows', () => {
    const out = fillDaily([day('2026-10-05', { uploads: 3 }), day('2026-10-03', { downloads: 2 })], 5)
    expect(out.map((d) => d.date)).toEqual(['2026-10-01', '2026-10-02', '2026-10-03', '2026-10-04', '2026-10-05'])
    expect(out.map((d) => d.uploads)).toEqual([0, 0, 0, 0, 3])
    expect(out[2]!.downloads).toBe(2)
    expect(out[0]).toEqual(day('2026-10-01'))
  })
  it('ends today when the server sent nothing', () => {
    const out = fillDaily([], 3, new Date('2026-10-26T15:00:00Z'))
    expect(out.map((d) => d.date)).toEqual(['2026-10-24', '2026-10-25', '2026-10-26'])
  })
  it('sums and peaks', () => {
    const rows = [day('a', { uploads: 2, active_users: 4 }), day('b', { uploads: 5, active_users: 3 })]
    expect(sumOf(rows, 'uploads')).toBe(7)
    expect(peakOf(rows, 'active_users')).toBe(4)
  })
})

describe('fillStorage', () => {
  it('carries the cumulative total forward over gaps', () => {
    const dates = ['2026-10-01', '2026-10-02', '2026-10-03', '2026-10-04']
    expect(fillStorage([{ date: '2026-10-02', bytes: 10 }, { date: '2026-10-04', bytes: 30 }], dates).map((d) => d.bytes)).toEqual([0, 10, 10, 30])
  })
  it('starts from a point before the window', () => {
    expect(fillStorage([{ date: '2026-09-01', bytes: 7 }], ['2026-10-01', '2026-10-02']).map((d) => d.bytes)).toEqual([7, 7])
  })
})

const health = (p: Partial<OverviewHealth> = {}, jobs: Partial<OverviewHealth['jobs']> = {}): OverviewHealth => ({
  db: 'ok',
  s3: 'ok',
  embedder: 'ok',
  ...p,
  jobs: { queued: 0, running: 0, failed_24h: 0, oldest_queued_seconds: 0, last_finished_at: null, ...jobs },
})

describe('healthItems', () => {
  const state = (h: OverviewHealth) => Object.fromEntries(healthItems(h).map((i) => [i.key, i.state]))
  it('is all ok when everything is reachable and the queue is idle', () => {
    expect(state(health())).toEqual({ db: 'ok', s3: 'ok', embedder: 'ok', jobs: 'ok' })
    expect(healthItems(health()).find((i) => i.key === 'jobs')!.status).toBe('Idle')
  })
  it('marks unreachable services bad and a disabled embedder off', () => {
    expect(state(health({ s3: 'unreachable', embedder: 'disabled' }))).toMatchObject({ s3: 'bad', embedder: 'off' })
    expect(state(health({ embedder: 'unreachable' })).embedder).toBe('bad')
  })
  it('grades the job queue by its oldest wait and recent failures', () => {
    expect(state(health({}, { queued: 3, oldest_queued_seconds: 30 })).jobs).toBe('ok')
    expect(state(health({}, { queued: 3, oldest_queued_seconds: 600 })).jobs).toBe('warn')
    expect(state(health({}, { queued: 3, oldest_queued_seconds: 7200 })).jobs).toBe('bad')
    expect(state(health({}, { failed_24h: 2 })).jobs).toBe('warn')
    expect(state(health({}, { failed_24h: 12 })).jobs).toBe('bad')
    // A stale "oldest" with nothing queued doesn't count.
    expect(state(health({}, { queued: 0, oldest_queued_seconds: 99999 })).jobs).toBe('ok')
  })
  it('says why in words', () => {
    const j = healthItems(health({}, { queued: 4, running: 1, failed_24h: 1, oldest_queued_seconds: 600 })).find((i) => i.key === 'jobs')!
    expect(j.status).toBe('Oldest waiting 10 min')
    expect(j.detail).toBe('4 queued, 1 running, oldest 10 min, 1 failed in 24 h')
    expect(healthItems(health({}, { failed_24h: 3 })).find((i) => i.key === 'jobs')!.status).toBe('3 failures in 24 h')
  })
})

describe('pivotJobs', () => {
  it('builds a kind × status table with lifecycle order and totals', () => {
    const p = pivotJobs([
      { kind: 'embed', status: 'failed', count: 2 },
      { kind: 'extract', status: 'done', count: 120 },
      { kind: 'embed', status: 'done', count: 80 },
      { kind: 'extract', status: 'queued', count: 3 },
      { kind: 'thumb', status: 'weird', count: 1 },
    ])
    expect(p.statuses).toEqual(['queued', 'done', 'failed', 'weird'])
    expect(p.rows.map((r) => [r.kind, r.total])).toEqual([
      ['embed', 82],
      ['extract', 123],
      ['thumb', 1],
    ])
    expect(p.rows[0]!.counts).toEqual({ failed: 2, done: 80 })
    expect(p.totals).toEqual({ failed: 2, done: 200, queued: 3, weird: 1 })
  })
  it('is empty for no jobs', () => {
    expect(pivotJobs([])).toEqual({ statuses: [], rows: [], totals: {} })
  })
})

describe('axis ticks and formatting', () => {
  it('makes clean ticks covering the max', () => {
    expect(niceTicks(9, 3)).toEqual([0, 5, 10])
    expect(niceTicks(40, 4)).toEqual([0, 10, 20, 30, 40])
    expect(niceTicks(0)).toEqual([0, 1])
    expect(niceTicks(1, 4)).toEqual([0, 0.25, 0.5, 0.75, 1])
  })
  it('makes byte ticks on binary units', () => {
    const t = byteTicks(700 * 1024 ** 2, 3)
    expect(t[0]).toBe(0)
    expect(t[t.length - 1]! >= 700 * 1024 ** 2).toBe(true)
    expect(t.every((v) => (v / 1024 ** 2) % 50 === 0)).toBe(true)
  })
  it('compacts counts', () => {
    expect(compact(1284)).toBe('1,284')
    expect(compact(12_900)).toBe('12.9K')
    expect(compact(4_200_000)).toBe('4.2M')
    expect(compact(250_000)).toBe('250K')
  })
  it('formats ages', () => {
    expect(formatAge(12)).toBe('12 s')
    expect(formatAge(300)).toBe('5 min')
    expect(formatAge(3 * 3600)).toBe('3 h')
    expect(formatAge(2 * 86400)).toBe('2 d')
    expect(formatAge(null)).toBe('—')
  })
})
