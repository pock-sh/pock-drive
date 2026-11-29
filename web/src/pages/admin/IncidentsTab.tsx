import { useState } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Link } from 'react-router'
import { errorMessage } from '../../api/client'
import { keys } from '../../api/queries'
import { govApi, govKeys, type BulkItem, type BulkRestoreReport, type BulkSet, type Incident, type IncidentStatus } from '../../api/governance'
import { Dialog } from '../../components/Dialog'
import { Icon } from '../../components/Icon'
import { toast } from '../../components/Toast'
import { Avatar, Badge, Button, EmptyState, ErrorState, Field, Segmented, Spinner, Switch } from '../../components/ui'
import { formatCount, formatDateTime, formatRelative, plural } from '../../lib/format'
import { bulkSummary, bulkTotal, countsSummary, ruleLabel } from '../../lib/governance'
import { usePref } from '../../lib/theme'

type Show = IncidentStatus | 'all'

/** Admin → Incidents: what the mass-delete / ransomware guard caught, with restore and resolve. */
export function IncidentsTab() {
  const [show, setShow] = usePref<Show>('admin-incidents', 'open', ['open', 'resolved', 'all'])
  const q = useQuery({
    queryKey: govKeys.incidents(show),
    queryFn: ({ signal }) => govApi.incidents(show === 'all' ? null : show, signal),
    refetchInterval: 30_000,
  })
  const [open, setOpen] = useState<string | null>(null)
  const list = q.data?.items ?? []
  return (
    <section className="panel">
      <p className="section-lede">
        The guard opens an incident when someone trashes, overwrites or renames far more than usual in a few minutes, or their changes look like ransomware. Preview what a
        restore would bring back, run it, then resolve the incident.
      </p>
      <div className="panel-bar">
        <Segmented
          label="Which incidents"
          value={show}
          onChange={setShow}
          options={[
            { value: 'open', label: 'Open' },
            { value: 'resolved', label: 'Resolved' },
            { value: 'all', label: 'All' },
          ]}
        />
      </div>
      {q.isPending ? (
        <Spinner label="Loading incidents" />
      ) : q.isError ? (
        <ErrorState error={q.error} onRetry={() => void q.refetch()} />
      ) : list.length === 0 ? (
        <EmptyState icon="shield" title={show === 'open' ? 'No open incidents' : 'No incidents'}>
          {show === 'open' ? 'Nothing unusual has happened. The guard checks every minute.' : 'The guard hasn’t caught anything yet.'}
        </EmptyState>
      ) : (
        <div className="table-wrap">
          <table className="table">
            <thead>
              <tr>
                <th>Person</th>
                <th>What</th>
                <th>Changes</th>
                <th>When</th>
                <th>Status</th>
                <th className="table-act">
                  <span className="sr-only">Actions</span>
                </th>
              </tr>
            </thead>
            <tbody>
              {list.map((i) => (
                <tr key={i.id} className="is-clickable" onClick={() => setOpen(i.id)}>
                  <td>
                    <PersonCell actor={i.actor} />
                  </td>
                  <td>
                    <Rules rules={i.rules} />
                  </td>
                  <td>{countsSummary(i.counts)}</td>
                  <td title={`${formatDateTime(i.window_start)} – ${formatDateTime(i.window_end)}`}>{formatRelative(i.window_end)}</td>
                  <td>
                    <StatusBadges incident={i} />
                  </td>
                  <td className="table-act">
                    <Button size="s" variant="ghost" onClick={() => setOpen(i.id)}>
                      Review
                    </Button>
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
      {open && <IncidentDialog id={open} onClose={() => setOpen(null)} />}
    </section>
  )
}

function PersonCell({ actor }: { actor: Incident['actor'] }) {
  return (
    <span className="person person-compact">
      <Avatar name={actor.name} size={24} />
      <span className="person-text">
        <span>{actor.name}</span>
        {actor.email && <span className="muted">{actor.email}</span>}
      </span>
    </span>
  )
}

function Rules({ rules }: { rules: string[] }) {
  return (
    <span className="gov-badges">
      {rules.map((r) => (
        <Badge key={r} tone={r === 'ransomware' ? 'danger' : 'warn'}>
          {ruleLabel(r)}
        </Badge>
      ))}
    </span>
  )
}

function StatusBadges({ incident: i }: { incident: Incident }) {
  return (
    <span className="gov-badges">
      {i.status === 'open' ? <Badge tone="danger">Open</Badge> : <Badge>Resolved</Badge>}
      {i.actor_paused && (
        <Badge tone="warn" icon="lock">
          Paused
        </Badge>
      )}
    </span>
  )
}

const SAMPLE_TYPE: Record<string, string> = {
  'file.updated': 'New version',
  'node.renamed': 'Renamed',
  'node.trashed': 'Trashed',
  'node.purged': 'Deleted forever',
  'node.moved': 'Moved',
}

function IncidentDialog({ id, onClose }: { id: string; onClose: () => void }) {
  const q = useQuery({ queryKey: govKeys.incident(id), queryFn: ({ signal }) => govApi.incident(id, signal) })
  const i = q.data
  return (
    <Dialog
      open
      onClose={onClose}
      size="l"
      title={i ? `${i.rules.map(ruleLabel).join(' and ')}: ${i.actor.name}` : 'Incident'}
      description={i ? `${formatDateTime(i.window_start)} to ${formatDateTime(i.window_end)}` : undefined}
      footer={
        <Button variant="primary" onClick={onClose}>
          Done
        </Button>
      }
    >
      {q.isPending ? (
        <div className="share-loading">
          <Spinner label="Loading the incident" />
        </div>
      ) : q.isError ? (
        <ErrorState error={q.error} onRetry={() => void q.refetch()} />
      ) : (
        <IncidentBody incident={q.data} />
      )}
    </Dialog>
  )
}

function IncidentBody({ incident: i }: { incident: Incident }) {
  const tiles = [
    { label: 'Trashed', value: i.counts.trashed },
    { label: 'Deleted forever', value: i.counts.purged },
    { label: 'Overwritten', value: i.counts.overwritten },
    { label: 'Renamed', value: i.counts.renamed },
    { label: 'Suspicious', value: i.counts.suspicious, warn: i.counts.suspicious > 0 },
  ]
  const samples = i.samples ?? []
  return (
    <div className="incident">
      <div className="incident-head">
        <PersonCell actor={i.actor} />
        <StatusBadges incident={i} />
      </div>
      {i.actor_paused && (
        <p className="access-note is-warn">
          <Icon name="lock" size={15} />
          <span>
            {i.actor.name}’s changes are paused{i.paused ? ' (by the guard, for this incident)' : ''}. They can still open and download files. Resolve the incident with “Resume
            their changes” to let them work again.
          </span>
        </p>
      )}
      <section className="stats incident-stats" aria-label="Counts">
        {tiles.map((t) => (
          <div key={t.label} className={`stat ${t.warn ? 'is-warn' : ''}`}>
            <span className="stat-label">{t.label}</span>
            <span className="stat-value">{formatCount(t.value)}</span>
          </div>
        ))}
      </section>

      <section className="share-section">
        <h3 className="share-h">Examples</h3>
        {samples.length === 0 ? (
          <p className="share-note muted">No examples were kept.</p>
        ) : (
          <div className="table-wrap">
            <table className="table table-compact">
              <thead>
                <tr>
                  <th>Item</th>
                  <th>Change</th>
                  <th>Why it counts</th>
                  <th>When</th>
                </tr>
              </thead>
              <tbody>
                {samples.map((s, k) => (
                  <tr key={`${s.node_id ?? ''}${k}`}>
                    <td className="gov-name">{s.node_id ? <Link to={`/n/${s.node_id}`}>{s.name}</Link> : s.name}</td>
                    <td>{SAMPLE_TYPE[s.type] ?? s.type}</td>
                    <td className="muted">{s.why}</td>
                    <td title={formatDateTime(s.at)}>{formatRelative(s.at)}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
      </section>

      <RestoreSection incident={i} />
      {i.status === 'open' ? (
        <ResolveSection incident={i} />
      ) : (
        <section className="share-section">
          <h3 className="share-h">Resolved</h3>
          <p className="share-note">
            {formatRelative(i.resolved_at)}
            {i.resolved_by ? ` by ${i.resolved_by.name}` : ''}
            {i.resolution ? `: “${i.resolution}”` : ''}
          </p>
        </section>
      )}
    </div>
  )
}

function RestoreSection({ incident: i }: { incident: Incident }) {
  const qc = useQueryClient()
  const [opts, setOpts] = useState({ restore_trash: true, rollback_versions: true, revert_renames: true })
  const [report, setReport] = useState<BulkRestoreReport | null>(null)
  const m = useMutation({
    mutationFn: (dry: boolean) => govApi.bulkRestore({ incident_id: i.id, ...opts, dry_run: dry }),
    onSuccess: (r) => {
      setReport(r)
      if (!r.dry_run) {
        toast(bulkSummary(r), { tone: (r.failed ?? []).length ? 'danger' : 'success' })
        void qc.invalidateQueries({ queryKey: ['children'] })
        void qc.invalidateQueries({ queryKey: keys.trash })
        void qc.invalidateQueries({ queryKey: keys.recent })
      }
    },
    onError: (e) => toast(`Couldn’t restore. ${errorMessage(e)}`, { tone: 'danger' }),
  })
  const anyOpt = opts.restore_trash || opts.rollback_versions || opts.revert_renames
  const set = (k: keyof typeof opts) => (v: boolean) => {
    setOpts((o) => ({ ...o, [k]: v }))
    setReport(null)
  }
  const preview = report?.dry_run ? report : null
  const ran = report && !report.dry_run ? report : null

  return (
    <section className="share-section">
      <h3 className="share-h">Undo their changes</h3>
      <p className="share-note muted">Restores are made by you through the system channel, so they never trip the guard. Nothing is lost: a rolled-back file gets a new version.</p>
      <div className="gov-checks">
        <Switch checked={opts.restore_trash} onChange={set('restore_trash')} label="Bring back what they trashed" />
        <Switch checked={opts.rollback_versions} onChange={set('rollback_versions')} label="Roll files back to the version before" />
        <Switch checked={opts.revert_renames} onChange={set('revert_renames')} label="Change names back" />
      </div>
      {!report && (
        <div className="warn-actions">
          <Button icon="eye" busy={m.isPending} disabled={!anyOpt} onClick={() => m.mutate(true)}>
            Preview the restore
          </Button>
        </div>
      )}
      {preview && (
        <div className="restore-report">
          <p className="restore-summary">
            <strong>{bulkSummary(preview)}</strong>
          </p>
          <ReportLists r={preview} />
          <ReportNotes r={preview} />
          <div className="warn-actions">
            <Button variant="primary" icon="restore" busy={m.isPending} disabled={bulkTotal(preview) === 0} onClick={() => m.mutate(false)}>
              {bulkTotal(preview) ? `Restore ${plural(bulkTotal(preview), 'item')}` : 'Nothing to restore'}
            </Button>
            <Button variant="ghost" onClick={() => setReport(null)}>
              Cancel
            </Button>
          </div>
        </div>
      )}
      {ran && (
        <div className="restore-report">
          <p className="restore-summary">
            <Icon name="check-circle" size={16} /> <strong>{bulkSummary(ran)}</strong>
          </p>
          <ReportLists r={ran} />
          {(ran.failed ?? []).length > 0 && (
            <ItemList title={`${plural((ran.failed ?? []).length, 'item')} couldn’t be restored`} items={ran.failed ?? []} danger />
          )}
          <ReportNotes r={ran} />
          <div className="warn-actions">
            {ran.remaining > 0 ? (
              <Button variant="primary" busy={m.isPending} onClick={() => m.mutate(false)}>
                Restore the next {plural(ran.remaining, 'item')}
              </Button>
            ) : (
              <Button variant="ghost" busy={m.isPending} onClick={() => m.mutate(true)}>
                Check again
              </Button>
            )}
          </div>
        </div>
      )}
    </section>
  )
}

function ReportNotes({ r }: { r: BulkRestoreReport }) {
  return (
    <>
      {r.purged > 0 && (
        <p className="share-note">
          <Icon name="alert" size={14} /> {plural(r.purged, 'item was', 'items were')} deleted forever in the window and can’t come back.
        </p>
      )}
      {r.created > 0 && <p className="share-note muted">{plural(r.created, 'new file')} they made in the window stay as they are.</p>}
      {r.remaining > 0 && <p className="share-note">Each run makes at most 500 changes; {plural(r.remaining, 'more is', 'more are')} waiting.</p>}
    </>
  )
}

function ReportLists({ r }: { r: BulkRestoreReport }) {
  return (
    <>
      <SetList title="Back from the trash" set={r.trash} />
      <SetList title="Back to the version before" set={r.versions} />
      <SetList title="Names changed back" set={r.renames} />
    </>
  )
}

function SetList({ title, set }: { title: string; set: BulkSet }) {
  if (!set.count) return null
  return <ItemList title={`${title} (${formatCount(set.count)})`} items={set.items ?? []} more={set.count - (set.items ?? []).length} />
}

function ItemList({ title, items, more = 0, danger }: { title: string; items: BulkItem[]; more?: number; danger?: boolean }) {
  const shown = items.slice(0, 50)
  const rest = more + items.length - shown.length
  return (
    <details className={`restore-list ${danger ? 'is-danger' : ''}`} open={items.length <= 8}>
      <summary>{title}</summary>
      <ul>
        {shown.map((it, k) => (
          <li key={`${it.node_id}${k}`}>
            <span className="gov-name" title={it.path}>
              {it.name}
            </span>
            {it.detail && <span className="muted"> {it.detail}</span>}
            {it.error && <span className="restore-err"> {it.error}</span>}
            <span className="info-sub restore-path">{it.path}</span>
          </li>
        ))}
        {rest > 0 && <li className="muted">and {formatCount(rest)} more</li>}
      </ul>
    </details>
  )
}

function ResolveSection({ incident: i }: { incident: Incident }) {
  const qc = useQueryClient()
  const [note, setNote] = useState('')
  const [resume, setResume] = useState(i.actor_paused)
  const m = useMutation({
    mutationFn: () => govApi.resolveIncident(i.id, note.trim(), resume && i.actor_paused),
    onSuccess: (r) => {
      qc.setQueryData(govKeys.incident(i.id), r)
      void qc.invalidateQueries({ queryKey: govKeys.incidents() })
      void qc.invalidateQueries({ queryKey: keys.adminUsers() })
      toast(resume && i.actor_paused ? `Resolved. ${i.actor.name} can make changes again.` : 'Incident resolved.', { tone: 'success' })
    },
  })
  const valid = !!note.trim()
  return (
    <section className="share-section">
      <h3 className="share-h">Resolve</h3>
      <form
        className="form-stack"
        onSubmit={(e) => {
          e.preventDefault()
          if (valid && !m.isPending) m.mutate()
        }}
      >
        <Field label="Note" hint="Required. What happened and what was done, e.g. “Laptop encrypted by malware; restored from the window.”" htmlFor="inc-note">
          <textarea id="inc-note" className="input input-area" rows={3} value={note} onChange={(e) => setNote(e.target.value)} />
        </Field>
        {i.actor_paused && <Switch checked={resume} onChange={setResume} label="Resume their changes" description={`${i.actor.name} can upload, edit and delete again.`} />}
        {m.isError && (
          <p className="form-error" role="alert">
            {errorMessage(m.error)}
          </p>
        )}
        <div>
          <Button type="submit" variant="primary" icon="check" busy={m.isPending} disabled={!valid}>
            Resolve incident
          </Button>
        </div>
      </form>
    </section>
  )
}
