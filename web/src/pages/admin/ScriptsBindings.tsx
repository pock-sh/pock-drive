import { useState } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { errorMessage, isApiError } from '../../api/client'
import { scriptKeys, scriptName, scriptsApi, type BinderProblem, type BindingRow, type MatchedDatabase } from '../../api/scripts'
import { Dialog } from '../../components/Dialog'
import { toast } from '../../components/Toast'
import { Badge, Button, EmptyState, ErrorState, Field, Spinner, TextInput } from '../../components/ui'
import { formatRelative, plural } from '../../lib/format'
import '../../scripts/scripts.css'

// Admin › Scripts › Bindings (spec S-05, S-06): every folder a script is
// attached to, paused or on, bound with an admin override or not; pause with a
// reason, resume (which checks the binder again), and the binder check's
// problems in the server's words, with the explicit "use my admin override".

/** The binder check's problems from a 403 (flat or the spec's nested body). */
export function binderProblemsOf(e: unknown): BinderProblem[] | null {
  if (!isApiError(e) || e.status !== 403 || !e.body) return null
  const b = e.body
  const nested = b.error && typeof b.error === 'object' ? (b.error as { problems?: unknown }).problems : undefined
  const list = (b.problems ?? nested) as unknown
  if (!Array.isArray(list)) return null
  const out = list.filter((p): p is BinderProblem => !!p && typeof p === 'object' && typeof (p as BinderProblem).reason === 'string')
  return out.length ? out : null
}

/** "needs_rebind: drive.trash, drive.move" → the rights a new approval added that the binding needs granted again. */
export function needsRebind(reason: string | null | undefined): string[] | null {
  if (!reason || !reason.startsWith('needs_rebind')) return null
  return reason
    .slice('needs_rebind'.length)
    .replace(/^:\s*/, '')
    .split(/[,\s]+/)
    .filter(Boolean)
}

/** db.run's databases now (review 2, Medium 5): the server's sentence already ends "and any database later placed at that path". */
export function MatchedDatabases({ dbs, label = 'Databases it changes now' }: { dbs?: MatchedDatabase[]; label?: string }) {
  if (!dbs || dbs.length === 0) return null
  return (
    <ul className="sv-only sv-dbs" aria-label={label}>
      {dbs.map((m) => (
        <li key={`${m.binding_id}|${m.id}`}>
          <code>{m.path}</code> <span className="muted">in {m.folder}</span>
        </li>
      ))}
    </ul>
  )
}

export function ProblemList({ problems, label = 'Rights you can’t grant here' }: { problems: BinderProblem[]; label?: string }) {
  return (
    <ul className="sv-problems" aria-label={label}>
      {problems.map((p, i) => (
        <li key={i}>
          <strong>
            <code>{p.right}</code>
          </strong>{' '}
          <span className="muted">({p.scope})</span>: <span>{p.reason}</span>
        </li>
      ))}
    </ul>
  )
}

/**
 * Asked when the binder check refuses: the problems, and the explicit admin
 * override (recorded on the binding and in the audit log).
 */
export function OverrideDialog({
  title,
  problems,
  onClose,
  onOverride,
  busy,
  overrideTried = false,
}: {
  title: string
  problems: BinderProblem[] | null
  onClose: () => void
  onOverride: () => void
  busy: boolean
  /** The override was asked for and the check still refused: say so, and offer nothing more. */
  overrideTried?: boolean
}) {
  return (
    <Dialog
      open={!!problems}
      onClose={onClose}
      size="m"
      title={title}
      description={
        overrideTried
          ? 'Even with your admin override these rights can’t be granted here. Ask an admin who has this access, or approve a version that asks for less.'
          : 'You can’t grant these rights here with your own access. Going ahead uses your admin override: it is recorded on the binding and in the audit log, and the binding is shown as bound with override.'
      }
      footer={
        <>
          <Button variant="ghost" onClick={onClose}>
            {overrideTried ? 'Close' : 'Cancel'}
          </Button>
          {!overrideTried && (
            <Button variant="danger" onClick={onOverride} busy={busy} data-autofocus>
              Use my admin override
            </Button>
          )}
        </>
      }
    >
      {problems && <ProblemList problems={problems} />}
    </Dialog>
  )
}

function count(v: string[] | number | undefined) {
  return Array.isArray(v) ? v.length : (v ?? 0)
}

export function ScriptsBindings() {
  const qc = useQueryClient()
  const list = useQuery({ queryKey: scriptKeys.bindings, queryFn: ({ signal }) => scriptsApi.bindings({}, signal) })
  const [pausing, setPausing] = useState<BindingRow | null>(null)
  const [reason, setReason] = useState('')
  const [resumeProblems, setResumeProblems] = useState<{ row: BindingRow; problems: BinderProblem[]; tried: boolean } | null>(null)
  const refresh = () => {
    void qc.invalidateQueries({ queryKey: scriptKeys.bindings })
    void qc.invalidateQueries({ queryKey: scriptKeys.all, exact: true })
  }
  const pause = useMutation({
    mutationFn: (r: BindingRow) => scriptsApi.pauseBinding(r.id, reason.trim()),
    onSuccess: () => {
      setPausing(null)
      setReason('')
      refresh()
    },
    onError: (e) => toast(`Couldn’t pause it. ${errorMessage(e)}`, { tone: 'danger' }),
  })
  const resume = useMutation({
    mutationFn: ({ row, override }: { row: BindingRow; override: boolean }) => scriptsApi.resumeBinding(row.id, override),
    onSuccess: () => {
      setResumeProblems(null)
      refresh()
    },
    onError: (e, { row, override }) => {
      const problems = binderProblemsOf(e)
      if (problems) setResumeProblems({ row, problems, tried: override })
      else toast(`Couldn’t resume it. ${errorMessage(e)}`, { tone: 'danger' })
    },
  })

  if (list.isPending) return <Spinner label="Loading bindings" />
  if (list.isError) return <ErrorState error={list.error} onRetry={() => void list.refetch()} />
  const rows = list.data.bindings
  if (rows.length === 0)
    return (
      <EmptyState icon="code" title="No script is attached to a folder">
        Attach an approved script from the Scripts tab.
      </EmptyState>
    )
  return (
    <div className="sv-admin-section">
      <p className="section-lede">Where each script is attached. A paused binding shows no actions, gets no events and runs no schedules.</p>
      <div className="sv-table-wrap">
        <table className="table" aria-label="Bindings">
          <thead>
            <tr>
              <th>Script</th>
              <th>Folder</th>
              <th>State</th>
              <th>Runs on</th>
              <th>Attached</th>
              <th />
            </tr>
          </thead>
          <tbody>
            {rows.map((r) => {
              const rebind = needsRebind(r.state_reason)
              return (
                <tr key={r.id}>
                  <td>{scriptName(r.script)}</td>
                  <td>
                    <a href={r.folder.uri}>{r.folder.name}</a>
                  </td>
                  <td>
                    {r.state === 'on' ? <Badge>On</Badge> : rebind ? <Badge tone="warn">Needs re-attaching</Badge> : <Badge tone="warn">Paused</Badge>}
                    {r.bound_with_override && (
                      <Badge tone="danger" icon="shield" title="An admin attached it using their admin override">
                        Bound with override
                      </Badge>
                    )}
                    {rebind ? (
                      <div className="sv-only">A newer version asks for {rebind.join(', ')}: an admin who can grant that here must resume it.</div>
                    ) : (
                      r.state === 'paused' && r.state_reason && <div className="sv-only">{r.state_reason}</div>
                    )}
                    {r.databases_note && <div className="sv-only">{r.databases_note}</div>}
                    <MatchedDatabases dbs={r.databases} />
                  </td>
                  <td className="sv-only">
                    {[count(r.actions) && plural(count(r.actions), 'action'), count(r.hooks) && plural(count(r.hooks), 'hook'), count(r.schedules) && plural(count(r.schedules), 'schedule')].filter(Boolean).join(' · ')}
                  </td>
                  <td className="sv-only">
                    {formatRelative(r.created_at)}
                  </td>
                  <td>
                    {r.state === 'on' ? (
                      <Button size="s" variant="ghost" onClick={() => setPausing(r)}>
                        Pause
                      </Button>
                    ) : (
                      <Button size="s" busy={resume.isPending && resume.variables?.row.id === r.id} onClick={() => resume.mutate({ row: r, override: false })}>
                        Resume
                      </Button>
                    )}
                  </td>
                </tr>
              )
            })}
          </tbody>
        </table>
      </div>
      <Dialog
        open={!!pausing}
        onClose={() => setPausing(null)}
        size="s"
        title={pausing ? `Pause “${scriptName(pausing.script)}” on “${pausing.folder.name}”?` : 'Pause this binding?'}
        footer={
          <>
            <Button variant="ghost" onClick={() => setPausing(null)}>
              Cancel
            </Button>
            <Button variant="danger" busy={pause.isPending} disabled={!reason.trim()} onClick={() => pausing && pause.mutate(pausing)}>
              Pause
            </Button>
          </>
        }
      >
        <p>Its actions disappear from the folder, and its hooks and schedules wait until it is resumed.</p>
        <Field label="Why" htmlFor="sv-pause-reason">
          <TextInput id="sv-pause-reason" value={reason} onChange={(e) => setReason(e.target.value)} maxLength={500} data-autofocus />
        </Field>
      </Dialog>
      <OverrideDialog
        title="Resume with your admin override?"
        problems={resumeProblems?.problems ?? null}
        onClose={() => setResumeProblems(null)}
        busy={resume.isPending}
        overrideTried={resumeProblems?.tried}
        onOverride={() => resumeProblems && resume.mutate({ row: resumeProblems.row, override: true })}
      />
    </div>
  )
}
