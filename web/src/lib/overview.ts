import type { Overview, OverviewDay, OverviewHealth } from '../api/types'
import { plural } from './format'

// Shapes GET /admin/overview for the Overview tab. Pure: the charts and tiles
// only draw what these return.

const DAY_MS = 86_400_000

function isoDay(d: Date) {
  return d.toISOString().slice(0, 10)
}

/** `days` consecutive dates (yyyy-mm-dd, UTC) ending at `end`. */
export function dateRange(end: string, days: number): string[] {
  const last = Date.parse(`${end}T00:00:00Z`)
  if (!Number.isFinite(last) || days <= 0) return []
  return Array.from({ length: days }, (_, i) => isoDay(new Date(last - (days - 1 - i) * DAY_MS)))
}

const ZERO_DAY: Omit<OverviewDay, 'date'> = { uploads: 0, upload_bytes: 0, downloads: 0, active_users: 0, searches: 0, link_uses: 0 }

/**
 * One row per day, oldest first, exactly `days` long. The contract says the
 * server zero-fills; this makes the charts hold their shape if it doesn't.
 */
export function fillDaily(rows: readonly OverviewDay[], days: number, today: Date = new Date()): OverviewDay[] {
  const sorted = [...rows].sort((a, b) => a.date.localeCompare(b.date))
  const end = sorted.length ? sorted[sorted.length - 1]!.date.slice(0, 10) : isoDay(today)
  const byDate = new Map(sorted.map((r) => [r.date.slice(0, 10), r]))
  return dateRange(end, days).map((date) => ({ ...ZERO_DAY, ...byDate.get(date), date }))
}

/** Cumulative stored bytes on each date; gaps carry the previous total forward. */
export function fillStorage(rows: readonly { date: string; bytes: number }[], dates: readonly string[]): { date: string; bytes: number }[] {
  const byDate = new Map(rows.map((r) => [r.date.slice(0, 10), r.bytes]))
  const sorted = [...rows].sort((a, b) => a.date.localeCompare(b.date))
  let last = 0
  // Days before the first point take the value of the earliest point at or before them (0 if none).
  for (const r of sorted) if (r.date.slice(0, 10) <= (dates[0] ?? '')) last = r.bytes
  return dates.map((date) => {
    const v = byDate.get(date)
    if (v !== undefined) last = v
    return { date, bytes: last }
  })
}

export type HealthState = 'ok' | 'warn' | 'bad' | 'off'

export interface HealthItem {
  key: 'db' | 's3' | 'embedder' | 'jobs'
  label: string
  state: HealthState
  status: string
  detail?: string
}

/** "12 s", "5 min", "3 h", "2 d". */
export function formatAge(seconds: number | null | undefined): string {
  if (seconds === null || seconds === undefined || !Number.isFinite(seconds) || seconds < 0) return '—'
  if (seconds < 60) return `${Math.round(seconds)} s`
  if (seconds < 3600) return `${Math.round(seconds / 60)} min`
  if (seconds < 86_400) return `${Math.round(seconds / 3600)} h`
  return `${Math.round(seconds / 86_400)} d`
}

// Queue thresholds: a job waiting more than 5 minutes is worth a look, an hour means the worker is stuck.
export const JOB_WAIT_WARN_S = 300
export const JOB_WAIT_BAD_S = 3600
export const JOB_FAILED_BAD = 10

export function healthItems(h: OverviewHealth): HealthItem[] {
  const svc = (key: 'db' | 's3', label: string, v: string): HealthItem =>
    v === 'ok' ? { key, label, state: 'ok', status: 'Reachable' } : { key, label, state: 'bad', status: 'Unreachable' }
  const embedder: HealthItem =
    h.embedder === 'ok'
      ? { key: 'embedder', label: 'Semantic search', state: 'ok', status: 'Reachable' }
      : h.embedder === 'disabled'
        ? { key: 'embedder', label: 'Semantic search', state: 'off', status: 'Turned off', detail: 'Search matches keywords only' }
        : { key: 'embedder', label: 'Semantic search', state: 'bad', status: 'Unreachable', detail: 'Search falls back to keywords' }

  const j = h.jobs
  const wait = j.oldest_queued_seconds ?? 0
  const jobState: HealthState =
    (j.queued > 0 && wait >= JOB_WAIT_BAD_S) || j.failed_24h >= JOB_FAILED_BAD ? 'bad' : (j.queued > 0 && wait >= JOB_WAIT_WARN_S) || j.failed_24h > 0 ? 'warn' : 'ok'
  const jobStatus =
    jobState === 'ok'
      ? j.queued + j.running === 0
        ? 'Idle'
        : 'Keeping up'
      : j.failed_24h > 0 && !(j.queued > 0 && wait >= JOB_WAIT_WARN_S)
        ? `${plural(j.failed_24h, 'failure')} in 24 h`
        : `Oldest waiting ${formatAge(wait)}`
  const parts = [`${j.queued} queued`, `${j.running} running`]
  if (j.queued > 0) parts.push(`oldest ${formatAge(j.oldest_queued_seconds)}`)
  parts.push(`${j.failed_24h} failed in 24 h`)

  return [svc('db', 'Database', h.db), svc('s3', 'File storage', h.s3), embedder, { key: 'jobs', label: 'Background jobs', state: jobState, status: jobStatus, detail: parts.join(', ') }]
}

const STATUS_ORDER = ['queued', 'running', 'done', 'failed']

export interface JobsPivot {
  statuses: string[]
  rows: { kind: string; counts: Record<string, number>; total: number }[]
  totals: Record<string, number>
}

/** kind × status table, known statuses in lifecycle order, unknown ones after. */
export function pivotJobs(jobs: Overview['jobs']): JobsPivot {
  const statusSet = new Set(jobs.map((j) => j.status))
  const statuses = [...STATUS_ORDER.filter((s) => statusSet.has(s)), ...[...statusSet].filter((s) => !STATUS_ORDER.includes(s)).sort()]
  const byKind = new Map<string, Record<string, number>>()
  const totals: Record<string, number> = {}
  for (const j of jobs) {
    const row = byKind.get(j.kind) ?? {}
    row[j.status] = (row[j.status] ?? 0) + j.count
    byKind.set(j.kind, row)
    totals[j.status] = (totals[j.status] ?? 0) + j.count
  }
  const rows = [...byKind.entries()]
    .map(([kind, counts]) => ({ kind, counts, total: Object.values(counts).reduce((a, b) => a + b, 0) }))
    .sort((a, b) => a.kind.localeCompare(b.kind))
  return { statuses, rows, totals }
}

/** Clean axis ticks from 0 to a round maximum at or above `max`. */
export function niceTicks(max: number, count = 4): number[] {
  if (!Number.isFinite(max) || max <= 0) return [0, 1]
  const raw = max / count
  const mag = 10 ** Math.floor(Math.log10(raw))
  const step = [1, 2, 2.5, 5, 10].map((m) => m * mag).find((s) => s >= raw)!
  const n = Math.ceil(max / step)
  return Array.from({ length: n + 1 }, (_, i) => Math.round(i * step * 1e6) / 1e6)
}

/** Byte axis ticks on binary boundaries so labels read "0, 256 MB, 512 MB". */
export function byteTicks(max: number, count = 4): number[] {
  if (!Number.isFinite(max) || max <= 0) return [0, 1024]
  const unit = 1024 ** Math.max(0, Math.floor(Math.log(max) / Math.log(1024)))
  return niceTicks(max / unit, count).map((t) => t * unit)
}

/** 1,284 / 12.9K / 4.2M: auto-compact counts for tiles and axes. */
export function compact(n: number): string {
  if (!Number.isFinite(n)) return '—'
  const a = Math.abs(n)
  if (a < 10_000) return new Intl.NumberFormat('en-AU').format(Math.round(n))
  for (const [div, s] of [
    [1e9, 'B'],
    [1e6, 'M'],
    [1e3, 'K'],
  ] as const) {
    if (a >= div) {
      const v = n / div
      return `${v >= 100 ? Math.round(v) : v.toFixed(1).replace(/\.0$/, '')}${s}`
    }
  }
  return String(n)
}

export type DailyMetric = 'uploads' | 'downloads' | 'searches' | 'active_users'

export const DAILY_METRICS: { key: DailyMetric; label: string; unit: [string, string] }[] = [
  { key: 'uploads', label: 'Uploads', unit: ['upload', 'uploads'] },
  { key: 'downloads', label: 'Downloads', unit: ['download', 'downloads'] },
  { key: 'searches', label: 'Searches', unit: ['search', 'searches'] },
  { key: 'active_users', label: 'Active people', unit: ['person', 'people'] },
]

export function sumOf(rows: readonly OverviewDay[], key: DailyMetric | 'upload_bytes'): number {
  return rows.reduce((s, r) => s + (r[key] ?? 0), 0)
}

/** Peak daily value (active people don't sum across days, so the headline is the peak). */
export function peakOf(rows: readonly OverviewDay[], key: DailyMetric): number {
  return rows.reduce((m, r) => Math.max(m, r[key] ?? 0), 0)
}
