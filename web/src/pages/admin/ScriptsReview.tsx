import { Fragment, useState } from 'react'
import { useQuery } from '@tanstack/react-query'
import { scriptKeys, scriptsApi, type CycleWarning, type LineageHop, type Script, type ScriptChange, type ScriptGroupRef, type ScriptRight, type ScriptRun, type ScriptVersionDetail } from '../../api/scripts'
import { Icon } from '../../components/Icon'
import { Badge, Button } from '../../components/ui'
import { formatRelative, plural } from '../../lib/format'
import { MatchedDatabases, ProblemList } from './ScriptsBindings'
import '../../scripts/scripts.css'

// Admin › Scripts › a version's review (spec S-03 to S-06, §7.1): the rights
// in the server's own sentences with their narrowing, move and trash flagged
// high, what grew or shrank since the approved version, the server's
// sentences for running on its own and for webhooks, and, per existing
// binding, what the admin looking could not grant there. The page words
// nothing about rights itself.

/** Rights the spec rates high on their own (§7.1): flagged even when the server sends no per-right risk. */
const HIGH = new Set(['drive.move', 'drive.trash'])

function isHigh(r: ScriptRight) {
  return r.risk === 'high' || HIGH.has(r.right)
}

function sameRight(a: { right: string; scope: string }, b: { right: string; scope: string }) {
  return a.right === b.right && a.scope === b.scope
}

export function changeOf(d: ScriptVersionDetail): ScriptChange | null {
  return d.change
}

/** The narrowing values the server's sentence doesn't already name (it usually does). */
export function unsaidOnly(r: ScriptRight): string[] {
  return (r.only ?? []).filter((o) => !r.sentence.includes(o))
}

export function RightsList({ d }: { d: ScriptVersionDetail }) {
  const ch = changeOf(d)
  const fresh = ch && !ch.first_version
  return (
    <ul className="sv-list sv-rights" aria-label="Requested rights">
      {d.rights.map((r) => {
        const widened = fresh ? ch.widened_rights?.find((w) => sameRight(w, r)) : undefined
        const added = fresh && ch.added_rights.some((a) => sameRight(a, r))
        const extra = unsaidOnly(r)
        return (
          <li key={`${r.right}|${r.scope}`} className={`sv-right ${isHigh(r) ? 'is-high' : ''} ${added ? 'is-new' : ''}`}>
            <span className="sv-right-text">
              {r.sentence}
              <MatchedDatabases dbs={r.databases} />
            </span>
            <span className="sv-right-tags">
              {isHigh(r) && (
                <Badge tone="danger" icon="alert" title="High risk: it can move or bin items">
                  high
                </Badge>
              )}
              {added && <Badge tone="accent">new</Badge>}
              {widened && <Badge tone="warn">widened: {widened.added.join(', ') || 'no longer narrowed'}</Badge>}
              {extra.length > 0 && (
                <span className="sv-only">
                  only{' '}
                  {extra.map((o, i) => (
                    <span key={o}>
                      {i > 0 && ', '}
                      <code>{o}</code>
                    </span>
                  ))}
                </span>
              )}
            </span>
          </li>
        )
      })}
    </ul>
  )
}

/** The server's risk for the whole version, as a callout. */
export function RiskCallout({ d }: { d: ScriptVersionDetail }) {
  if (!d.risk) return null
  const level = d.risk.level
  return (
    <div className={`sv-risk is-${level}`} role="note">
      <Icon name={level === 'high' ? 'alert' : level === 'medium' ? 'info' : 'check-circle'} size={16} />
      <span>
        <strong>{level === 'high' ? 'High risk' : level === 'medium' ? 'Medium risk' : 'Low risk'}</strong>: {d.risk.reason}.
      </span>
    </div>
  )
}

/** What changed since the approved version, in one box, before the details. */
export function ChangeSummary({ d }: { d: ScriptVersionDetail }) {
  const ch = changeOf(d)
  if (!ch || ch.first_version) return null
  const lines: string[] = []
  if (ch.added_rights.length) lines.push(`Asks for ${plural(ch.added_rights.length, 'new right')}: ${ch.added_rights.map((r) => r.right).join(', ')}.`)
  if (ch.widened_rights?.length) lines.push(`Widens ${plural(ch.widened_rights.length, 'right')}: ${ch.widened_rights.map((r) => r.right).join(', ')}.`)
  if (ch.removed_rights.length) lines.push(`Gives up ${plural(ch.removed_rights.length, 'right')}: ${ch.removed_rights.map((r) => r.right).join(', ')}.`)
  if (ch.added_actions.length) lines.push(`New actions: ${ch.added_actions.join(', ')}.`)
  if (ch.removed_actions.length) lines.push(`Removed actions: ${ch.removed_actions.join(', ')}.`)
  if (ch.who_changed.length) lines.push(`Who may run it changed for: ${ch.who_changed.join(', ')}.`)
  if (ch.added_operations?.length) lines.push(`New database operations: ${ch.added_operations.join(', ')}.`)
  const grows = ch.added_rights.length > 0 || (ch.widened_rights?.length ?? 0) > 0
  return (
    <section className={`sv-change ${grows ? 'is-grows' : ''}`} aria-label="Changes">
      <h5>Since the approved version</h5>
      <p>{d.code_unchanged ? 'The code is unchanged; only its bundle changed.' : 'The code changed.'}</p>
      {lines.length > 0 ? (
        <ul>
          {lines.map((l) => (
            <li key={l}>{l}</li>
          ))}
        </ul>
      ) : (
        <p className="muted">It asks for nothing new.</p>
      )}
      {grows && <p className="sv-change-note">Approving it pauses every folder it is attached to where you can’t grant the new rights, until an admin who can resumes it.</p>}
    </section>
  )
}

/** The version's other changes since the approved one, as the server listed them. */
export function MoreChanges({ d }: { d: ScriptVersionDetail }) {
  const ch = changeOf(d)
  if (!ch || ch.first_version) return null
  const lines: [string, string[] | undefined][] = [
    ['Narrowed', ch.narrowed_rights?.map((r) => `${r.right} (${r.scope})${r.removed?.length ? `: no longer ${r.removed.join(', ')}` : ''}`)],
    ['New hooks', ch.added_hooks],
    ['Removed hooks', ch.removed_hooks],
    ['Hooks whose filter changed', ch.changed_hooks],
    ['Withheld before, still withheld unless you choose them', d.withheld?.map((r) => `${r.right} (${r.scope})${r.only?.length ? `: ${r.only.join(', ')}` : ''}`)],
    [
      'Deliveries waiting under another version (checked against this one’s hooks when they run)',
      d.pending_deliveries ? [String(d.pending_deliveries)] : undefined,
    ],
    ['New schedules', ch.added_schedules],
    ['Changed schedules', ch.changed_schedules],
    ['New events it announces', ch.added_events],
    ['Now sent to webhooks', ch.webhook_changed],
    ['Wizard steps changed', ch.steps_changed],
  ]
  const shown = lines.filter(([, v]) => v && v.length > 0) as [string, string[]][]
  if (shown.length === 0) return null
  return (
    <ul className="sv-list sv-more-changes" aria-label="Other changes">
      {shown.map(([k, v]) => (
        <li key={k}>
          <strong>{k}:</strong> {v.join(', ')}
        </li>
      ))}
    </ul>
  )
}

/** One paragraph of the server's into its sentences, so each reads on its own line. */
export function sentences(text: string): string[] {
  return text
    .split(/(?<=[.!?])\s+(?=[A-Z])/)
    .map((s) => s.trim())
    .filter(Boolean)
}

/** The server's sentences about what approving means (automation, webhooks, the store, writes). */
export function Trusts({ d }: { d: ScriptVersionDetail }) {
  const list = [...(d.trusts ?? [])]
  if (d.trust && !list.includes(d.trust)) list.unshift(d.trust)
  const lines = list.flatMap(sentences)
  if (lines.length === 0) return null
  return (
    <ul className="sv-list sv-trusts" aria-label="What approving means">
      {lines.map((t) => (
        <li key={t}>{t}</li>
      ))}
    </ul>
  )
}

/** "Who can run this", in the server's words, with the groups it counts named. */
export function WhoRuns({ run, see, groups, names, refs }: { run: string; see: string; groups?: string[]; names: Map<string, string>; refs?: ScriptGroupRef[] }) {
  // The server's resolution (item 5): each name as pinned at approval, or as it resolves now.
  const named = refs ? refs.map((g) => (g.resolved ? (g.name ?? g.ref) : null)) : (groups ?? []).map((g) => names.get(g) ?? null)
  const known = named.filter((n): n is string => !!n)
  const unknown = named.length - known.length
  const pinned = !!refs?.some((g) => g.pinned)
  return (
    <span className="sv-who">
      <span>{run}</span>
      {see && see.replace(/^Who can see this:\s*/, '') !== run.replace(/^Who can run this:\s*/, '') && <span className="muted">{see}</span>}
      {named.length > 0 && (
        <span className="sv-who-groups">
          <Icon name="users" size={13} />
          {known.length > 0 && <span>{known.join(', ')}</span>}
          {unknown > 0 && <span className="sv-warn-text">{plural(unknown, 'group')} that {pinned ? 'didn’t exist when it was approved (admits nobody)' : 'doesn’t exist on this drive'}</span>}
          {pinned ? <span className="muted">fixed when approved: renaming a group, or giving a new one this name, changes nobody’s access</span> : refs && refs.length > 0 ? <span className="muted">approving fixes which group each name means</span> : null}
        </span>
      )}
    </span>
  )
}

/** Possible loops in the static "can trigger" graph: a warning, never a refusal (scripts_cycles.go). */
export function CycleWarnings({ warnings, title = 'It can set itself off' }: { warnings?: CycleWarning[] | null; title?: string }) {
  if (!warnings || warnings.length === 0) return null
  return (
    <section className="sv-review-block" aria-label="Possible loops">
      <h5>{title}</h5>
      <p className="muted">From its rights and the hooks of the scripts approved now. The drive stops a loop at run time; this is so you know before it happens.</p>
      <ul className="sv-problems">
        {warnings.map((w, i) => (
          <li key={i}>
            <code>{w.path.join(' ')}</code>
            <span className={w.all_reentrant ? 'sv-warn-text' : 'muted'}> · {w.message}</span>
          </li>
        ))}
      </ul>
    </section>
  )
}

const HOP_KIND: Record<LineageHop['kind'], string> = { click: 'a click', event: 'an event', schedule: 'a schedule', call: 'a call' }

/** A run's place in its chain (admins only): the path from the root to it. */
export function RunPlace({ run }: { run: ScriptRun }) {
  const q = useQuery({ queryKey: [...scriptKeys.all, 'run', run.id], queryFn: ({ signal }) => scriptsApi.getRun(run.id, signal), enabled: !run.lineage })
  const lineage = run.lineage ?? q.data?.lineage
  if (!lineage || lineage.length === 0) return null
  return (
    <section aria-label="Its place in the chain">
      <h6>Its place in the chain</h6>
      <ol className="sv-run-calls">
        {lineage.map((h) => (
          <li key={h.hop}>
            <span className="muted">{h.hop}.</span> {h.run_id === run.id ? <strong>this run</strong> : <code>{h.run_id.slice(0, 8)}</code>} · {h.entry}{' '}
            <span className="muted">({HOP_KIND[h.kind] ?? h.kind})</span>
          </li>
        ))}
      </ol>
    </section>
  )
}

/** Per existing binding: what the admin looking could not grant there (spec S-05). */
export function BinderProblems({ d, script }: { d: ScriptVersionDetail; script: Script }) {
  const list = (d.binder_problems ?? []).filter((b) => b.problems.length > 0)
  if (list.length === 0) return null
  const where = new Map(script.bindings.map((b) => [b.id, b.anchor_name]))
  return (
    <section className="sv-review-block" aria-label="Bindings you couldn’t grant">
      <h5>Where you couldn’t grant it</h5>
      <p className="muted">Approving pauses these bindings until an admin who can grant the new rights there resumes them.</p>
      {list.map((b) => (
        <div key={b.binding_id}>
          <strong>{where.get(b.binding_id) ?? 'A folder'}</strong>
          <ProblemList problems={b.problems} label={`Rights you can’t grant in ${where.get(b.binding_id) ?? 'this folder'}`} />
        </div>
      ))}
    </section>
  )
}

function made(r: ScriptRun) {
  if (r.dry_run) {
    const n = (r.plan?.items ?? []).filter((i) => i.op.startsWith('drive.folders.')).length
    return n === 0 ? '—' : `would make ${plural(n, 'folder')}`
  }
  const n = (r.writes ?? []).reduce((sum, w) => sum + (w.created?.length ?? 0), 0)
  return n === 0 ? '—' : plural(n, 'folder')
}

function json(v: unknown) {
  try {
    return JSON.stringify(v, null, 2)
  } catch {
    return String(v)
  }
}

/** A run as an admin sees it: its error, input, result, log and every call it made. */
export function RunDetail({ run }: { run: ScriptRun }) {
  return (
    <div className="sv-run-detail" aria-label="Run detail">
      <dl className="sv-run-facts">
        <div>
          <dt>Run</dt>
          <dd>
            <code>{run.id}</code>
          </dd>
        </div>
        <div>
          <dt>Started by</dt>
          <dd>{run.caller?.name ?? `its ${run.trigger}`}</dd>
        </div>
        <div>
          <dt>Time</dt>
          <dd>
            {run.duration_ms ?? '—'} ms{run.peak_rss_kib ? ` · ${Math.round(run.peak_rss_kib / 1024)} MiB peak` : ''}
          </dd>
        </div>
        {run.result_withheld && (
          <div>
            <dt>Shown to the person</dt>
            <dd>only whether it finished (it reads or writes beyond them)</dd>
          </div>
        )}
      </dl>
      {run.error && (
        <p className="sv-run-error">
          <code>{run.error.code}</code> {run.error.message}
          {run.error.line ? <span className="muted"> · line {run.error.line}</span> : null}
        </p>
      )}
      {run.plan && <p className="sv-run-plan">{run.plan.sentence}</p>}
      <RunPlace run={run} />
      <div className="sv-run-cols">
        <section>
          <h6>Input</h6>
          <pre className="code-block">{json(run.input)}</pre>
        </section>
        <section>
          <h6>Result</h6>
          <pre className="code-block">{run.result === undefined || run.result === null ? '—' : json(run.result)}</pre>
        </section>
      </div>
      {(run.writes?.length ?? 0) > 0 && (
        <section>
          <h6>Changes ({run.writes.length})</h6>
          <ol className="sv-run-calls">
            {run.writes.map((w) => (
              <li key={w.seq}>
                <code>{w.method}</code> <span className={w.outcome === 'ok' ? 'muted' : 'sv-warn-text'}>{w.outcome}</span>
                {w.target && <span className="muted"> · {w.target}</span>}
              </li>
            ))}
          </ol>
        </section>
      )}
      {(run.log?.length ?? 0) > 0 && (
        <section>
          <h6>Log</h6>
          <ol className="sv-run-log">
            {run.log.map((l, i) => (
              <li key={i} className={`is-${l.level}`}>
                <span className="sv-log-level">{l.level}</span> {l.msg}
              </li>
            ))}
          </ol>
          {run.log_dropped > 0 && <p className="muted">{plural(run.log_dropped, 'line')} dropped.</p>}
        </section>
      )}
    </div>
  )
}

/** The latest runs, previews told apart from real runs; a row opens to the run's detail. */
export function RunsTable({ runs }: { runs: ScriptRun[] }) {
  const [open, setOpen] = useState<string | null>(null)
  if (runs.length === 0) return null
  return (
    <section className="sv-detail-section" aria-label="Latest runs">
      <h4>Latest runs</h4>
      <div className="sv-table-wrap">
        <table className="table sv-runs" aria-label="Runs">
          <thead>
            <tr>
              <th>When</th>
              <th>Who</th>
              <th>Action</th>
              <th>Kind</th>
              <th>Outcome</th>
              <th>Folders made</th>
              <th className="num">Time</th>
              <th />
            </tr>
          </thead>
          <tbody>
            {runs.map((r) => (
              <Fragment key={r.id}>
                <tr className={open === r.id ? 'is-open' : ''}>
                  <td>{formatRelative(r.queued_at)}</td>
                  <td>{r.caller?.name ?? <span className="muted">on its own</span>}</td>
                  <td>{r.entry}</td>
                  <td>
                    {r.dry_run ? <Badge tone="accent">preview</Badge> : <Badge>real</Badge>}
                    {r.trigger && r.trigger !== 'click' && <span className="sv-only"> {r.trigger}</span>}
                  </td>
                  <td>
                    <span className={r.state === 'succeeded' ? '' : 'sv-warn-text'}>{r.state}</span>
                    {r.error ? <span className="muted">: {r.error.code}</span> : ''}
                  </td>
                  <td>{made(r)}</td>
                  <td className="num">{r.duration_ms ?? '—'} ms</td>
                  <td>
                    <Button size="s" variant="ghost" aria-expanded={open === r.id} onClick={() => setOpen(open === r.id ? null : r.id)}>
                      {open === r.id ? 'Hide' : 'Details'}
                    </Button>
                  </td>
                </tr>
                {open === r.id && (
                  <tr className="sv-run-detail-row">
                    <td colSpan={8}>
                      <RunDetail run={r} />
                    </td>
                  </tr>
                )}
              </Fragment>
            ))}
          </tbody>
        </table>
      </div>
    </section>
  )
}
