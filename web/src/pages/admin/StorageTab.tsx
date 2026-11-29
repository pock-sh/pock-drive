import { useMemo, useState } from 'react'
import { useQuery } from '@tanstack/react-query'
import { Link } from 'react-router'
import { govApi, govKeys, type ProjectStorage, type StorageReport } from '../../api/governance'
import { FolderPolicyDialog, UsageBar } from '../../components/FolderPolicy'
import { ErrorState, Segmented, Spinner } from '../../components/ui'
import { formatBytes, formatCount, formatRelative, plural } from '../../lib/format'
import { formatMoney, formatRate, growthLabel, storageSegments } from '../../lib/governance'
import { usePref } from '../../lib/theme'

type SortBy = 'versions' | 'current' | 'growth' | 'name'

/** Admin → Storage: what each project holds (current, every version, trash), its growth and an estimate of the bill. */
export function StorageTab() {
  const q = useQuery({ queryKey: govKeys.storage, queryFn: ({ signal }) => govApi.storage(signal), staleTime: 60_000 })
  if (q.isPending) return <Spinner label="Loading storage" />
  if (q.isError) return <ErrorState error={q.error} onRetry={() => void q.refetch()} title="Storage didn’t load" />
  return <StorageBody r={q.data} />
}

function StorageBody({ r }: { r: StorageReport }) {
  const [sort, setSort] = usePref<SortBy>('admin-storage-sort', 'versions', ['versions', 'current', 'growth', 'name'])
  const [policyFor, setPolicyFor] = useState<{ id: string; name: string } | null>(null)
  const projects = useMemo(() => {
    const p = [...(r.projects ?? [])]
    const by: Record<SortBy, (a: ProjectStorage, b: ProjectStorage) => number> = {
      versions: (a, b) => b.versions_bytes - a.versions_bytes,
      current: (a, b) => b.current_bytes - a.current_bytes,
      growth: (a, b) => b.added_bytes_30d - a.added_bytes_30d,
      name: (a, b) => a.name.localeCompare(b.name),
    }
    return p.sort(by[sort])
  }, [r.projects, sort])
  const t = r.totals
  const c = r.cost
  const max = Math.max(1, ...projects.map((p) => storageSegments(p).total))
  const older = Math.max(0, t.versions_bytes - t.current_bytes - t.trash_bytes)
  const tiles = [
    { label: 'Current files', value: formatBytes(t.current_bytes), note: plural(t.files, 'file') },
    { label: 'Every version', value: formatBytes(t.versions_bytes), note: `${formatBytes(older)} in older versions` },
    { label: 'In the trash', value: formatBytes(t.trash_bytes), note: 'Until it’s emptied' },
    { label: 'Previews', value: formatBytes(t.derivative_bytes), note: 'Thumbnails, pages, plans' },
    { label: 'Added in 30 days', value: formatBytes(t.added_bytes_30d), note: 'Not net of deletes' },
  ]

  return (
    <section className="panel overview" aria-label="Storage and cost">
      <section className="stats overview-stats" aria-label="Storage totals">
        {tiles.map((s) => (
          <div key={s.label} className="stat">
            <span className="stat-label">{s.label}</span>
            <span className="stat-value">{s.value}</span>
            <span className="stat-note">{s.note}</span>
          </div>
        ))}
      </section>

      <div className="overview-split storage-split">
        <section className="overview-card cost" aria-labelledby="cost-h">
          <h2 className="overview-h" id="cost-h">
            Monthly cost estimate
          </h2>
          <p className="cost-total">
            {formatMoney(c.total_monthly, c.currency)}
            <span className="muted"> a month</span>
          </p>
          <dl className="cost-lines">
            <div>
              <dt>Storage</dt>
              <dd>
                {formatMoney(c.storage_monthly, c.currency)}
                <span className="info-sub">
                  {formatCount(Math.round(c.stored_gb * 10) / 10)} GB × {formatRate(c.storage_per_gb_month, c.currency)} per GB-month
                </span>
              </dd>
            </div>
            <div>
              <dt>Downloads</dt>
              <dd>
                {formatMoney(c.egress_monthly, c.currency)}
                <span className="info-sub">
                  {formatCount(Math.round(c.egress_gb_30d * 10) / 10)} GB in 30 days ({plural(c.downloads_30d, 'download')}) × {formatRate(c.egress_per_gb, c.currency)} per GB
                </span>
              </dd>
            </div>
          </dl>
          <p className="share-note muted">
            A guide, not a bill. Rates are S3 Standard in Sydney by default ({c.currency}, per GiB); previews, requests and the database aren’t included. Updated{' '}
            {formatRelative(r.at)}.
          </p>
        </section>
        <section className="overview-card" aria-labelledby="mix-h">
          <h2 className="overview-h" id="mix-h">
            What’s stored
          </h2>
          <StackBar current={t.current_bytes} older={older} trash={t.trash_bytes} max={Math.max(1, t.versions_bytes)} big />
          <Legend />
          {t.tiers && <TierBar tiers={t.tiers} />}
        </section>
      </div>

      <div className="overview-filters storage-filters">
        <h2 className="overview-h storage-h">Projects</h2>
        <Segmented
          label="Sort projects"
          value={sort}
          onChange={setSort}
          options={[
            { value: 'versions', label: 'Largest' },
            { value: 'current', label: 'Current files' },
            { value: 'growth', label: 'Fastest growing' },
            { value: 'name', label: 'Name' },
          ]}
        />
      </div>
      {projects.length === 0 ? (
        <p className="muted">No top-level folders yet.</p>
      ) : (
        <div className="table-wrap">
          <table className="table storage-table">
            <thead>
              <tr>
                <th scope="col">Project</th>
                <th scope="col" className="storage-bar-th">
                  Stored <Legend inline />
                </th>
                <th scope="col" className="num">
                  Current
                </th>
                <th scope="col" className="num">
                  All versions
                </th>
                <th scope="col" className="num">
                  Trash
                </th>
                <th scope="col" className="num">
                  Files
                </th>
                <th scope="col">30 days</th>
                <th scope="col">Quota</th>
              </tr>
            </thead>
            <tbody>
              {projects.map((p) => (
                <tr key={p.id}>
                  <th scope="row">
                    <Link to={`/f/${p.id}`} className="gov-folder-name">
                      {p.name}
                    </Link>
                  </th>
                  <td className="storage-bar-td">
                    <StackBar current={p.current_bytes} older={storageSegments(p).older} trash={storageSegments(p).trash} max={max} />
                  </td>
                  <td className="num">{formatBytes(p.current_bytes)}</td>
                  <td className="num">{formatBytes(p.versions_bytes)}</td>
                  <td className="num">
                    {formatBytes(p.trash_bytes)}
                    {p.trashed_files > 0 && <span className="info-sub">{plural(p.trashed_files, 'item')}</span>}
                  </td>
                  <td className="num">{formatCount(p.files)}</td>
                  <td>
                    {growthLabel(p.added_bytes_30d, p.versions_bytes)}
                    {p.added_files_30d > 0 && <span className="info-sub">{plural(p.added_files_30d, 'new file')}</span>}
                  </td>
                  <td className="gov-usage-td">
                    <button type="button" className="link-btn storage-quota" onClick={() => setPolicyFor(p)} title="Retention, quota and holds">
                      {p.quota_bytes ? <UsageBar used={p.versions_bytes} quota={p.quota_bytes} compact /> : <span className="muted">Set quota…</span>}
                    </button>
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
      {policyFor && <FolderPolicyDialog folder={policyFor} onClose={() => setPolicyFor(null)} />}
    </section>
  )
}

/** Current files, older versions and trash as one stacked bar, scaled to `max`. */
function StackBar({ current, older, trash, max, big }: { current: number; older: number; trash: number; max: number; big?: boolean }) {
  const pct = (n: number) => `${(Math.max(0, n) / max) * 100}%`
  const label = `${formatBytes(current)} current, ${formatBytes(older)} older versions, ${formatBytes(trash)} in the trash`
  return (
    <span className={`stack ${big ? 'is-big' : ''}`} role="img" aria-label={label} title={label}>
      <span className="stack-seg is-current" style={{ width: pct(current) }} />
      <span className="stack-seg is-older" style={{ width: pct(older) }} />
      <span className="stack-seg is-trash" style={{ width: pct(trash) }} />
    </span>
  )
}

function Legend({ inline }: { inline?: boolean }) {
  return (
    <span className={`stack-legend ${inline ? 'is-inline' : ''}`} aria-hidden={inline || undefined}>
      <span>
        <i className="is-current" /> Current
      </span>
      <span>
        <i className="is-older" /> Older versions
      </span>
      <span>
        <i className="is-trash" /> Trash
      </span>
    </span>
  )
}

/** What is in Standard, Archived and Deep archive: as the drive has marked it, whether or not storage has moved it yet. */
function TierBar({ tiers }: { tiers: NonNullable<StorageReport['totals']['tiers']> }) {
  const total = Math.max(1, tiers.standard_bytes + tiers.archive_bytes + tiers.deep_bytes)
  const parts = [
    { key: 'standard', label: 'Standard', bytes: tiers.standard_bytes },
    { key: 'archive', label: 'Archived', bytes: tiers.archive_bytes },
    { key: 'deep', label: 'Deep archive', bytes: tiers.deep_bytes },
  ]
  const label = parts.map((p) => `${formatBytes(p.bytes)} ${p.label}`).join(', ')
  return (
    <div className="tier-split" aria-label="Storage by tier">
      <span className="stack is-big" role="img" aria-label={label} title={label}>
        {parts.map((p) => (
          <span key={p.key} className={`stack-seg is-tier-${p.key}`} style={{ width: `${(p.bytes / total) * 100}%` }} />
        ))}
      </span>
      <span className="stack-legend">
        {parts.map((p) => (
          <span key={p.key}>
            <i className={`is-tier-${p.key}`} /> {p.label} <span className="tier-bytes">{formatBytes(p.bytes)}</span>
          </span>
        ))}
      </span>
    </div>
  )
}
