import { useMemo, useState } from 'react'
import { Link } from 'react-router'
import { useQuery } from '@tanstack/react-query'
import { dbApi, dbKeys, type DBAdminRow, type DBOperation, type DBOperationFilter } from '../../api/databases'
import { Dialog } from '../../components/Dialog'
import { Badge, Button, EmptyState, ErrorState, Select, Spinner, TextInput } from '../../components/ui'
import { formatBytes, formatCount, formatDateTime, formatRelative, plural } from '../../lib/format'
import '../../styles/databases.css'

// Admin → Databases (docs/databases.md, "Admin monitor"): every SQLite
// database the drive works on, what is open right now on any replica, the
// hot files, and who did what. The API refuses all of it to non-admins.

type SortKey = 'hot' | 'name' | 'size' | 'versions' | 'commits' | 'reads' | 'conflicts' | 'errors' | 'queue' | 'transaction' | 'last_commit'

const SORTS: { id: SortKey; label: string }[] = [
  { id: 'hot', label: 'Hottest' },
  { id: 'commits', label: 'Most writes' },
  { id: 'reads', label: 'Most reads' },
  { id: 'conflicts', label: 'Most conflicts' },
  { id: 'errors', label: 'Most errors' },
  { id: 'queue', label: 'Longest queue wait' },
  { id: 'transaction', label: 'Longest transactions' },
  { id: 'last_commit', label: 'Last written' },
  { id: 'size', label: 'Largest' },
  { id: 'versions', label: 'Most version storage' },
  { id: 'name', label: 'Name' },
]

const sortValue = (r: DBAdminRow, k: SortKey): number | string => {
  switch (k) {
    case 'hot':
      return r.hot_score
    case 'name':
      return r.path.toLowerCase()
    case 'size':
      return r.size
    case 'versions':
      return r.version_bytes
    case 'commits':
      return r.commits_day
    case 'reads':
      return r.reads_day
    case 'conflicts':
      return r.conflicts_day
    case 'errors':
      return r.errors_day
    case 'queue':
      return r.queue_ms_day
    case 'transaction':
      return r.transaction_ms_day
    case 'last_commit':
      return r.last_commit_at ?? ''
  }
}

export function sortDatabases(rows: DBAdminRow[], k: SortKey): DBAdminRow[] {
  return [...rows].sort((a, b) => {
    const x = sortValue(a, k)
    const y = sortValue(b, k)
    if (k === 'name') return String(x).localeCompare(String(y))
    return x < y ? 1 : x > y ? -1 : a.path.localeCompare(b.path)
  })
}

const ms = (n: number) => (n >= 10_000 ? `${Math.round(n / 1000)} s` : n >= 1000 ? `${(n / 1000).toFixed(1)} s` : `${n} ms`)

const OUTCOME_TONE: Record<string, 'neutral' | 'accent' | 'warn' | 'danger'> = {
  committed: 'accent',
  ok: 'neutral',
  replayed: 'neutral',
  conflict: 'warn',
  refused: 'warn',
  error: 'danger',
}

const SINCE: { id: string; label: string; hours: number }[] = [
  { id: '1h', label: 'Last hour', hours: 1 },
  { id: '24h', label: 'Last 24 hours', hours: 24 },
  { id: '7d', label: 'Last 7 days', hours: 24 * 7 },
  { id: '30d', label: 'Last 30 days', hours: 24 * 30 },
]

// off: the feature is switched on but refused to start (config's
// databases_off, e.g. "disabled: sandbox unavailable: landlock").
export function DatabasesTab({ off }: { off?: string } = {}) {
  const [q, setQ] = useState('')
  const [sort, setSort] = useState<SortKey>('hot')
  const [open, setOpen] = useState<DBAdminRow | null>(null)
  const list = useQuery({ queryKey: dbKeys.admin(q, 'hot'), queryFn: ({ signal }) => dbApi.adminList(q, 'hot', signal), refetchInterval: 30_000, placeholderData: (p) => p, enabled: !off })
  const inflight = useQuery({ queryKey: dbKeys.adminInflight, queryFn: ({ signal }) => dbApi.adminInflight(signal), refetchInterval: 5_000, enabled: !off })
  const rows = useMemo(() => sortDatabases(list.data?.items ?? [], sort), [list.data, sort])
  const hot = useMemo(() => sortDatabases(list.data?.items ?? [], 'hot').filter((r) => r.hot_score > 0).slice(0, 5), [list.data])

  if (off)
    return (
      <EmptyState icon="sheet" title="Databases are off">
        {off}. The drive runs without them; see the API log and docs/databases.md, “The worker sandbox”.
      </EmptyState>
    )
  if (list.isError) return <ErrorState error={list.error} onRetry={() => void list.refetch()} />
  const all = list.data?.items ?? []
  const sum = (f: (r: DBAdminRow) => number) => all.reduce((n, r) => n + f(r), 0)
  const live = inflight.data
  const replicas = live ? Math.max(1, Object.keys(live.running_by_replica).length) : 1
  const running = live?.items.filter((i) => i.state === 'running').length ?? 0

  return (
    <section className="panel dbmon">
      <p className="section-lede">
        SQLite files the drive reads and writes as databases: how busy each is, what is open right now, and every write with who made it. Parameter values
        of writes are never kept.
      </p>
      <div className="dbmon-stats">
        <Stat label="Databases" value={formatCount(all.length)} />
        <Stat label="Commits, 24 hours" value={formatCount(sum((r) => r.commits_day))} />
        <Stat label="Reads, 24 hours" value={formatCount(sum((r) => r.reads_day))} />
        <Stat label="Conflicts, 24 hours" value={formatCount(sum((r) => r.conflicts_day))} />
        <Stat label="Errors, 24 hours" value={formatCount(sum((r) => r.errors_day))} />
        <Stat
          label={live ? `Writing now (cap ${live.copies_per_replica} per replica${replicas > 1 ? `, ${replicas} replicas` : ''})` : 'Writing now'}
          value={live ? `${running} / ${live.copies_per_replica * replicas}` : '…'}
        />
      </div>

      <div>
        <h3>Open now</h3>
        {!live ? (
          <Spinner label="Loading" />
        ) : live.items.length === 0 ? (
          <p className="muted">Nothing is being written right now.</p>
        ) : (
          <div className="table-wrap">
            <table className="table table-compact">
              <thead>
                <tr>
                  <th>Database</th>
                  <th>What</th>
                  <th>State</th>
                  <th>Who</th>
                  <th>Replica</th>
                  <th className="num">For</th>
                </tr>
              </thead>
              <tbody>
                {live.items.map((i) => (
                  <tr key={i.id}>
                    <td>{i.name}</td>
                    <td>
                      {i.kind}
                      {i.statements?.length ? <span className="muted"> · {i.statements.join(', ')}</span> : null}
                    </td>
                    <td>
                      <Badge tone={i.state === 'running' ? 'accent' : 'warn'}>{i.state}</Badge>
                    </td>
                    <td>
                      {i.actor?.name ?? <span className="muted">Unknown</span>} <span className="muted">via {i.channel}</span>
                    </td>
                    <td className="muted">{i.replica}</td>
                    <td className="num">{ms(i.age_ms)}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
      </div>

      {hot.length > 0 && (
        <div>
          <h3>Hot files</h3>
          <div className="table-wrap">
            <table className="table table-compact">
              <thead>
                <tr>
                  <th>Database</th>
                  <th className="num">Writes, hour</th>
                  <th className="num">Conflict rate</th>
                  <th className="num">Queue wait, avg</th>
                  <th className="num">Transaction, avg</th>
                </tr>
              </thead>
              <tbody>
                {hot.map((r) => (
                  <tr key={r.node_id} className="is-clickable" onClick={() => setOpen(r)}>
                    <td>{r.name}</td>
                    <td className="num">{formatCount(r.commits_hour)}</td>
                    <td className="num">{r.commits_day + r.conflicts_day ? `${Math.round((100 * r.conflicts_day) / (r.commits_day + r.conflicts_day))} %` : '—'}</td>
                    <td className="num">{r.commits_day ? ms(Math.round(r.queue_ms_day / r.commits_day)) : '—'}</td>
                    <td className="num">{r.commits_day ? ms(Math.round(r.transaction_ms_day / r.commits_day)) : '—'}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </div>
      )}

      <div>
        <h3>All databases</h3>
        <div className="dbmon-filters">
          <TextInput type="search" placeholder="Search by name or path" value={q} onChange={(e) => setQ(e.target.value)} aria-label="Search databases" />
          <Select value={sort} onChange={(e) => setSort(e.target.value as SortKey)} aria-label="Sort databases">
            {SORTS.map((s) => (
              <option key={s.id} value={s.id}>
                {s.label}
              </option>
            ))}
          </Select>
          {list.isFetching && <Spinner size={14} />}
        </div>
        {!list.data ? (
          <Spinner label="Loading" />
        ) : rows.length === 0 ? (
          <EmptyState icon="sheet" title={q ? 'No database matches' : 'No databases yet'}>
            {q ? 'Try another name.' : 'A database shows here once someone opens, creates or writes a SQLite file in the drive.'}
          </EmptyState>
        ) : (
          <div className="table-wrap">
            <table className="table">
              <thead>
                <tr>
                  <SortTh k="name" sort={sort} setSort={setSort}>
                    Database
                  </SortTh>
                  <SortTh k="size" sort={sort} setSort={setSort} num>
                    Size
                  </SortTh>
                  <SortTh k="versions" sort={sort} setSort={setSort} num>
                    Versions
                  </SortTh>
                  <SortTh k="commits" sort={sort} setSort={setSort} num>
                    Commits h / day
                  </SortTh>
                  <SortTh k="reads" sort={sort} setSort={setSort} num>
                    Reads h / day
                  </SortTh>
                  <SortTh k="conflicts" sort={sort} setSort={setSort} num>
                    Conflicts
                  </SortTh>
                  <SortTh k="errors" sort={sort} setSort={setSort} num>
                    Errors
                  </SortTh>
                  <th>Last writer</th>
                  <SortTh k="last_commit" sort={sort} setSort={setSort}>
                    Last commit
                  </SortTh>
                </tr>
              </thead>
              <tbody>
                {rows.map((r) => (
                  <tr key={r.node_id} className="is-clickable" onClick={() => setOpen(r)}>
                    <td>
                      <strong>{r.name}</strong>
                      {r.inflight_now > 0 && (
                        <>
                          {' '}
                          <Badge tone="accent">open</Badge>
                        </>
                      )}{' '}
                      {r.protected ? <Badge icon="key">protected</Badge> : <Badge>plain</Badge>}
                      <div className="dbmon-path">
                        {r.path} · head #{r.seq}
                      </div>
                    </td>
                    <td className="num">{formatBytes(r.size)}</td>
                    <td className="num" title="Every commit is a version; none is dropped until the file is deleted forever">
                      {formatCount(r.versions)} · {formatBytes(r.version_bytes)}
                    </td>
                    <td className="num">
                      {formatCount(r.commits_hour)} / {formatCount(r.commits_day)}
                    </td>
                    <td className="num">
                      {formatCount(r.reads_hour)} / {formatCount(r.reads_day)}
                    </td>
                    <td className="num">{r.conflicts_day ? <Badge tone="warn">{r.conflicts_day}</Badge> : 0}</td>
                    <td className="num">{r.errors_day ? <Badge tone="danger">{r.errors_day}</Badge> : 0}</td>
                    <td>{r.last_writer?.name ?? <span className="muted">—</span>}</td>
                    <td title={formatDateTime(r.last_commit_at)}>{r.last_commit_at ? formatRelative(r.last_commit_at) : <span className="muted">Never</span>}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
      </div>

      <OperationsLog />
      {open && <DatabaseDetail row={open} onClose={() => setOpen(null)} />}
    </section>
  )
}

function Stat({ label, value }: { label: string; value: string }) {
  return (
    <div className="dbmon-stat">
      <span className="dbmon-stat-value">{value}</span>
      <span className="dbmon-stat-label">{label}</span>
    </div>
  )
}

function SortTh({ k, sort, setSort, num, children }: { k: SortKey; sort: SortKey; setSort: (k: SortKey) => void; num?: boolean; children: string }) {
  return (
    <th className={num ? 'num' : undefined} aria-sort={sort === k ? (k === 'name' ? 'ascending' : 'descending') : 'none'}>
      <button type="button" className="link-btn" onClick={() => setSort(k)}>
        {children}
      </button>
    </th>
  )
}

/** The operations log, filtered. `nodeId` fixes the database (the drill-down). */
export function OperationsLog({ nodeId, title = 'Operations' }: { nodeId?: string; title?: string }) {
  const [kind, setKind] = useState('')
  const [outcome, setOutcome] = useState('')
  const [since, setSince] = useState('24h')
  const [actor, setActor] = useState<{ id: string; name: string } | null>(null)
  const sinceIso = useMemo(() => new Date(Date.now() - (SINCE.find((s) => s.id === since)?.hours ?? 24) * 3600_000).toISOString(), [since])
  const filter: DBOperationFilter = { node_id: nodeId, kind: kind || undefined, outcome: outcome || undefined, actor_id: actor?.id, since: sinceIso, limit: 100 }
  const ops = useQuery({ queryKey: dbKeys.adminOps({ ...filter, since }), queryFn: ({ signal }) => dbApi.adminOperations(filter, signal), refetchInterval: 15_000, placeholderData: (p) => p })
  return (
    <div>
      <h3>{title}</h3>
      <div className="dbmon-filters">
        <Select value={kind} onChange={(e) => setKind(e.target.value)} aria-label="Kind">
          <option value="">Every kind</option>
          {['transaction', 'edit', 'migrate', 'create', 'statements', 'settings', 'query'].map((k) => (
            <option key={k} value={k}>
              {k === 'query' ? 'slow or failed reads' : k}
            </option>
          ))}
        </Select>
        <Select value={outcome} onChange={(e) => setOutcome(e.target.value)} aria-label="Outcome">
          <option value="">Every outcome</option>
          {['committed', 'replayed', 'conflict', 'refused', 'error', 'ok'].map((k) => (
            <option key={k} value={k}>
              {k}
            </option>
          ))}
        </Select>
        <Select value={since} onChange={(e) => setSince(e.target.value)} aria-label="Since">
          {SINCE.map((s) => (
            <option key={s.id} value={s.id}>
              {s.label}
            </option>
          ))}
        </Select>
        {actor && (
          <Button size="s" variant="ghost" icon="x" onClick={() => setActor(null)}>
            {actor.name}
          </Button>
        )}
      </div>
      {ops.isError ? (
        <ErrorState error={ops.error} onRetry={() => void ops.refetch()} />
      ) : !ops.data ? (
        <Spinner label="Loading" />
      ) : ops.data.items.length === 0 ? (
        <p className="muted">Nothing matches.</p>
      ) : (
        <div className="table-wrap">
          <table className="table table-compact">
            <thead>
              <tr>
                <th>When</th>
                {!nodeId && <th>Database</th>}
                <th>Who</th>
                <th>What</th>
                <th>Outcome</th>
                <th className="num">Rows</th>
                <th className="num">Took</th>
              </tr>
            </thead>
            <tbody>
              {ops.data.items.map((o) => (
                <OpRow key={o.id} o={o} showDb={!nodeId} onActor={(a) => setActor(a)} />
              ))}
            </tbody>
          </table>
        </div>
      )}
    </div>
  )
}

function OpRow({ o, showDb, onActor }: { o: DBOperation; showDb: boolean; onActor: (a: { id: string; name: string }) => void }) {
  return (
    <tr>
      <td className="dbmon-when" title={formatDateTime(o.at)}>
        {formatRelative(o.at)}
      </td>
      {showDb && <td>{o.name}</td>}
      <td>
        {o.actor ? (
          <button type="button" className="link-btn" onClick={() => onActor(o.actor!)} title="Only this person or service">
            {o.actor.name}
          </button>
        ) : (
          <span className="muted">Unknown</span>
        )}
        <div className="muted">
          {o.actor_kind === 'service' ? 'service' : 'person'} via {o.channel}
          {o.token_name ? ` · token ${o.token_name}` : ''}
        </div>
      </td>
      <td>
        {o.kind}
        {o.statements?.length ? <div className="muted">{o.statements.join(', ')}</div> : null}
        {o.sql_excerpt && (
          <div className="dbmon-reason">
            <code>{o.sql_excerpt}</code>
          </div>
        )}
      </td>
      <td>
        <Badge tone={OUTCOME_TONE[o.outcome] ?? 'neutral'}>{o.outcome}</Badge>
        {o.attempts > 1 && <span className="muted"> · {o.attempts} attempts</span>}
        {o.reason && <div className="dbmon-reason">{o.reason}</div>}
      </td>
      <td className="num">{formatCount(o.rows_changed)}</td>
      <td className="num" title={o.queue_ms ? `Waited ${ms(o.queue_ms)} for a copy` : undefined}>
        {ms(o.duration_ms)}
      </td>
    </tr>
  )
}

function DatabaseDetail({ row, onClose }: { row: DBAdminRow; onClose: () => void }) {
  const d = useQuery({ queryKey: dbKeys.adminDetail(row.node_id), queryFn: ({ signal }) => dbApi.adminDetail(row.node_id, signal) })
  return (
    <Dialog open onClose={onClose} size="l" className="dbmon-dialog" title={row.name} description={row.path}>
      {d.isError ? (
        <ErrorState error={d.error} onRetry={() => void d.refetch()} />
      ) : !d.data ? (
        <Spinner label="Loading" />
      ) : (
        <div className="dbmon-detail">
          <p className="muted">
            {formatBytes(row.size)} · {plural(row.seq, 'commit')} · {plural(d.data.database.versions, 'version')} holding {formatBytes(d.data.database.version_bytes)} ·{' '}
            {d.data.database.protected
              ? `protected: editors ${d.data.database.editors_edit_rows ? 'may' : 'may not'} edit rows directly`
              : 'plain: editors may edit rows and replace the file'}{' '}
            ·{' '}
            <Link to={`/n/${row.node_id}`}>Open the file</Link>
          </p>
          <OperationsLog nodeId={row.node_id} title="Operations" />
          <div>
            <h3>Change log</h3>
            {d.data.changes.length === 0 ? (
              <p className="muted">No commits.</p>
            ) : (
              <table className="table table-compact">
                <tbody>
                  {d.data.changes.map((c) => (
                    <tr key={c.seq}>
                      <td className="num">#{c.seq}</td>
                      <td>{c.statements.join(', ')}</td>
                      <td>{c.actor?.name ?? '—'}</td>
                      <td className="muted">{c.operation_id}</td>
                      <td title={formatDateTime(c.at)}>{formatRelative(c.at)}</td>
                    </tr>
                  ))}
                </tbody>
              </table>
            )}
          </div>
          <div>
            <h3>Webhook deliveries of database.committed</h3>
            {d.data.deliveries.length === 0 ? (
              <p className="muted">No webhook on its folders receives these.</p>
            ) : (
              <table className="table table-compact">
                <tbody>
                  {d.data.deliveries.map((w) => (
                    <tr key={w.id}>
                      <td className="num">{w.seq !== null ? `#${w.seq}` : ''}</td>
                      <td className="dbmon-path">{w.webhook_url}</td>
                      <td>
                        <Badge tone={w.status === 'delivered' ? 'accent' : w.status === 'failed' ? 'danger' : 'warn'}>{w.status}</Badge>
                        {w.attempts > 1 && <span className="muted"> · {w.attempts} attempts</span>}
                        {w.last_error && <div className="dbmon-reason">{w.last_error}</div>}
                      </td>
                      <td title={formatDateTime(w.created_at)}>{formatRelative(w.created_at)}</td>
                    </tr>
                  ))}
                </tbody>
              </table>
            )}
          </div>
          <div>
            <h3>Named statements</h3>
            {d.data.statements.length === 0 ? (
              <p className="muted">None registered.</p>
            ) : (
              <table className="table table-compact">
                <tbody>
                  {d.data.statements.map((s) => (
                    <tr key={s.name}>
                      <td>
                        <code>{s.name}</code>
                        {s.description && <div className="muted">{s.description}</div>}
                      </td>
                      <td>
                        <code className="dbmon-reason">{s.sql}</code>
                      </td>
                      <td className="muted">{s.updated_by?.name}</td>
                    </tr>
                  ))}
                </tbody>
              </table>
            )}
          </div>
        </div>
      )}
    </Dialog>
  )
}
