import { useMemo } from 'react'
import { keepPreviousData, useQuery } from '@tanstack/react-query'
import { Link } from 'react-router'
import { api } from '../../api/client'
import { keys } from '../../api/queries'
import type { Overview } from '../../api/types'
import { AreaChart, ChartCard, ColumnChart } from '../../components/Charts'
import { Icon } from '../../components/Icon'
import { Avatar, ErrorState, Segmented, Skeleton } from '../../components/ui'
import { formatBytes, formatCount, formatDateTime, formatRelative, plural } from '../../lib/format'
import { usePref } from '../../lib/theme'
import { DAILY_METRICS, byteTicks, compact, fillDaily, fillStorage, healthItems, peakOf, pivotJobs, sumOf, type HealthState } from '../../lib/overview'

const RANGES = ['7', '30', '90'] as const
type Range = (typeof RANGES)[number]

/** Admin → Overview: totals, health, and what happened over the last 7/30/90 days. */
export function OverviewTab() {
  const [range, setRange] = usePref<Range>('admin-range', '30', RANGES)
  const days = Number(range)
  const q = useQuery({
    queryKey: keys.adminOverview(days),
    queryFn: ({ signal }) => api.adminOverview(days, signal),
    refetchInterval: 30_000,
    // Changing the range keeps the previous render (dimmed) instead of flashing skeletons.
    placeholderData: keepPreviousData,
  })

  return (
    <section className="panel overview" aria-label="Overview">
      <div className="overview-filters">
        <Segmented
          label="Time range"
          value={range}
          onChange={setRange}
          options={[
            { value: '7', label: 'Last 7 days' },
            { value: '30', label: 'Last 30 days' },
            { value: '90', label: 'Last 90 days' },
          ]}
        />
        {q.dataUpdatedAt > 0 && <span className="muted overview-updated">Updated {formatRelative(new Date(q.dataUpdatedAt).toISOString())}</span>}
      </div>
      {q.isPending ? (
        <OverviewSkeleton />
      ) : q.isError && !q.data ? (
        <ErrorState error={q.error} onRetry={() => void q.refetch()} title="The overview didn’t load" />
      ) : (
        <OverviewBody data={q.data} days={days} stale={q.isPlaceholderData} />
      )}
    </section>
  )
}

function OverviewBody({ data, days, stale }: { data: Overview; days: number; stale: boolean }) {
  const daily = useMemo(() => fillDaily(data.daily ?? [], days), [data.daily, days])
  const storage = useMemo(
    () =>
      fillStorage(
        data.storage ?? [],
        daily.map((d) => d.date),
      ),
    [data.storage, daily],
  )
  const t = data.totals
  // Deferred work waits on purpose: counted apart, never a warning.
  const deferred = t.jobs_deferred ?? 0
  const queued = Math.max(0, t.jobs_queued - deferred)
  const grew = storage.length > 1 ? storage[storage.length - 1]!.bytes - storage[0]!.bytes : 0

  const tiles: { label: string; value: string; note?: string; warn?: boolean }[] = [
    { label: 'Stored', value: formatBytes(t.storage_bytes), note: grew > 0 ? `+${formatBytes(grew)} in ${days} days` : 'All versions, before trash is emptied' },
    { label: 'Files', value: compact(t.files), note: plural(t.folders, 'folder') },
    { label: 'People', value: compact(t.users), note: 'Staff and guests' },
    { label: 'Guests', value: compact(t.guests) },
    { label: 'Active share links', value: compact(t.active_links) },
    { label: 'Jobs queued', value: compact(queued), note: `${formatCount(t.embed_backlog)} waiting for search indexing`, warn: queued > 500 || t.embed_backlog > 1000 },
    ...(deferred > 0 ? [{ label: 'Deferred processing', value: compact(deferred), note: deferredNote(deferred, t.deferred_folders_waiting ?? 0) }] : []),
  ]

  return (
    <div className={`overview-body ${stale ? 'is-stale' : ''}`} aria-busy={stale || undefined}>
      <section className="stats overview-stats" aria-label="Drive totals">
        {tiles.map((s) => (
          <div key={s.label} className={`stat ${s.warn ? 'is-warn' : ''}`}>
            <span className="stat-label">{s.label}</span>
            <span className="stat-value">{s.value}</span>
            {s.note && <span className="stat-note">{s.note}</span>}
          </div>
        ))}
      </section>

      <Health data={data} />

      <h2 className="overview-h">Activity</h2>
      <div className="viz-grid-4">
        {DAILY_METRICS.map((m) => {
          const points = daily.map((d) => ({ date: d.date, value: d[m.key] }))
          const isPeople = m.key === 'active_users'
          const head = isPeople ? peakOf(daily, m.key) : sumOf(daily, m.key)
          return (
            <ChartCard
              key={m.key}
              title={m.label}
              headline={compact(head)}
              note={isPeople ? `most in one day` : m.key === 'uploads' ? `${formatBytes(sumOf(daily, 'upload_bytes'))} in ${days} days` : `in ${days} days`}
              data={points}
              valueLabel={m.label}
              format={(n) => plural(n, m.unit[0], m.unit[1])}
            >
              <ColumnChart data={points} label={`${m.label} per day, last ${days} days`} format={(n) => plural(n, m.unit[0], m.unit[1])} axisFormat={compact} />
            </ChartCard>
          )
        })}
      </div>

      <h2 className="overview-h">Storage</h2>
      <ChartCard
        title="Stored over time"
        headline={formatBytes(storage[storage.length - 1]?.bytes ?? t.storage_bytes)}
        note="Every version, until it’s purged from trash"
        data={storage.map((s) => ({ date: s.date, value: s.bytes }))}
        valueLabel="Stored"
        format={formatBytes}
      >
        <AreaChart data={storage.map((s) => ({ date: s.date, value: s.bytes }))} label={`Stored bytes per day, last ${days} days`} format={formatBytes} ticks={byteTicks} />
      </ChartCard>

      <div className="overview-split">
        <TopFolders folders={data.top_folders ?? []} />
        <ActivePeople people={data.active_people ?? []} days={days} />
      </div>

      <div className="overview-split">
        <JobsTable jobs={data.jobs ?? []} />
        <Failures failures={data.failures ?? []} />
      </div>
    </div>
  )
}

const STATE_ICON: Record<HealthState, string> = { ok: 'check-circle', warn: 'alert', bad: 'x-circle', off: 'minus-circle' }
const STATE_LABEL: Record<HealthState, string> = { ok: 'OK', warn: 'Needs a look', bad: 'Problem', off: 'Off' }

function Health({ data }: { data: Overview }) {
  const items = healthItems(data.health)
  return (
    <section className="health" aria-label="Service health">
      {items.map((h) => (
        <div key={h.key} className={`health-item is-${h.state}`}>
          <span className="health-icon" aria-hidden="true">
            <Icon name={STATE_ICON[h.state]} size={18} strokeWidth={1.8} />
          </span>
          <div className="health-text">
            <span className="health-label">{h.label}</span>
            <span className="health-status">
              <span className="sr-only">{STATE_LABEL[h.state]}: </span>
              {h.status}
            </span>
            {h.detail && <span className="health-detail">{h.detail}</span>}
          </div>
        </div>
      ))}
    </section>
  )
}

function TopFolders({ folders }: { folders: Overview['top_folders'] }) {
  const max = Math.max(1, ...folders.map((f) => f.bytes))
  return (
    <section className="overview-card" aria-labelledby="ov-top-folders">
      <h2 className="overview-h" id="ov-top-folders">
        Largest top-level folders
      </h2>
      {folders.length === 0 ? (
        <p className="muted">No folders yet.</p>
      ) : (
        <ol className="hbars">
          {folders.map((f) => (
            <li key={f.id} className="hbar">
              <Link className="hbar-name" to={`/f/${f.id}`} title={f.name}>
                {f.name}
              </Link>
              <span className="hbar-track" aria-hidden="true">
                <span className="hbar-fill" style={{ width: `${Math.max(1, (f.bytes / max) * 100)}%` }} />
              </span>
              <span className="hbar-value">
                {formatBytes(f.bytes)}
                <span className="muted">{plural(f.files, 'file')}</span>
              </span>
            </li>
          ))}
        </ol>
      )}
    </section>
  )
}

function ActivePeople({ people, days }: { people: Overview['active_people']; days: number }) {
  return (
    <section className="overview-card" aria-labelledby="ov-people">
      <h2 className="overview-h" id="ov-people">
        Most active people
      </h2>
      {people.length === 0 ? (
        <p className="muted">Nobody did anything in the last {days} days.</p>
      ) : (
        <div className="table-wrap">
          <table className="table table-compact">
            <thead>
              <tr>
                <th scope="col">Person</th>
                <th scope="col" className="num">
                  Events
                </th>
                <th scope="col">Last seen</th>
              </tr>
            </thead>
            <tbody>
              {people.map((p) => (
                <tr key={p.id}>
                  <td>
                    <span className="person person-compact">
                      <Avatar name={p.name} size={24} />
                      <span className="person-text">
                        <span>{p.name}</span>
                        <span className="muted">{p.email}</span>
                      </span>
                    </span>
                  </td>
                  <td className="num">{formatCount(p.events)}</td>
                  <td title={formatDateTime(p.last_seen_at)}>{formatRelative(p.last_seen_at)}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
    </section>
  )
}

function JobsTable({ jobs }: { jobs: Overview['jobs'] }) {
  const p = pivotJobs(jobs)
  return (
    <section className="overview-card" aria-labelledby="ov-jobs">
      <h2 className="overview-h" id="ov-jobs">
        Background jobs
      </h2>
      {p.rows.length === 0 ? (
        <p className="muted">No jobs yet.</p>
      ) : (
        <div className="table-wrap">
          <table className="table table-compact">
            <thead>
              <tr>
                <th scope="col">Kind</th>
                {p.statuses.map((s) => (
                  <th key={s} scope="col" className="num">
                    {s}
                  </th>
                ))}
                <th scope="col" className="num">
                  Total
                </th>
              </tr>
            </thead>
            <tbody>
              {p.rows.map((r) => (
                <tr key={r.kind}>
                  <th scope="row">{r.kind}</th>
                  {p.statuses.map((s) => (
                    <td key={s} className={`num ${s === 'failed' && (r.counts[s] ?? 0) > 0 ? 'is-failed' : ''}`}>
                      {r.counts[s] ? formatCount(r.counts[s]) : <span className="muted">0</span>}
                    </td>
                  ))}
                  <td className="num">{formatCount(r.total)}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
    </section>
  )
}

function Failures({ failures }: { failures: Overview['failures'] }) {
  return (
    <section className="overview-card" aria-labelledby="ov-failures">
      <h2 className="overview-h" id="ov-failures">
        Recent failures
      </h2>
      {failures.length === 0 ? (
        <p className="muted failures-none">
          <Icon name="check-circle" size={16} /> No failed jobs.
        </p>
      ) : (
        <ul className="failures">
          {failures.map((f) => (
            <li key={f.id}>
              <details className="failure">
                <summary>
                  <span className="failure-kind">{f.kind}</span>
                  <span className="failure-msg">{firstLine(f.last_error)}</span>
                  <span className="failure-meta" title={formatDateTime(f.at)}>
                    {plural(f.attempts, 'attempt')}, {formatRelative(f.at)}
                  </span>
                </summary>
                <pre className="failure-error">{f.last_error || 'No error text was recorded.'}</pre>
                <span className="failure-id">Job {f.id}</span>
              </details>
            </li>
          ))}
        </ul>
      )}
    </section>
  )
}

function firstLine(s: string) {
  const l = (s ?? '').split('\n')[0] ?? ''
  return l.length > 140 ? `${l.slice(0, 140)}…` : l || 'Unknown error'
}

function OverviewSkeleton() {
  return (
    <div className="overview-body" aria-busy="true" aria-label="Loading">
      <section className="stats overview-stats">
        {Array.from({ length: 6 }, (_, i) => (
          <div key={i} className="stat">
            <Skeleton width={80} />
            <Skeleton width={60} height={22} />
          </div>
        ))}
      </section>
      <div className="viz-grid-4">
        {Array.from({ length: 4 }, (_, i) => (
          <div key={i} className="viz-card">
            <Skeleton width={90} />
            <Skeleton height={120} />
          </div>
        ))}
      </div>
    </div>
  )
}

/** "1,204 deferred, waiting for uploads to finish in 3 folders". */
export function deferredNote(jobs: number, folders: number): string {
  const n = `${formatCount(jobs)} deferred`
  if (folders > 0) return `${n}, waiting for uploads to finish in ${plural(folders, 'folder')}`
  return `${n}, done when the drive is idle`
}
