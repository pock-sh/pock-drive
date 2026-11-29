import { useMemo, useState } from 'react'
import { useMutation, useQueries, useQuery, useQueryClient } from '@tanstack/react-query'
import { Link } from 'react-router'
import { errorMessage, isApiError } from '../../api/client'
import { REDACTED, RUN_STATES, tfApi, tfKeys, type Binding, type PlanInput, type PlanStep, type Run, type RunDetail, type RunFilters, type RunState, type StepRecord } from '../../api/transforms'
import { Dialog } from '../../components/Dialog'
import { Icon } from '../../components/Icon'
import { toast } from '../../components/Toast'
import { Badge, Button, EmptyState, ErrorState, Field, Segmented, Select, Spinner } from '../../components/ui'
import { formatBytes, formatDateTime, formatRelative } from '../../lib/format'
import { usePref } from '../../lib/theme'
import { CLASS_WORDS, ClassBadge, LoadState, RunStateBadge, formatDuration, spanMs, useBindings, useProviders, useTransforms } from './TransformsShared'

type Quick = 'newest' | 'slowest' | 'failing'
const LIMIT = 200

export const isLive = (r: Pick<Run, 'state'>) => r.state === 'queued' || r.state === 'running'

/** Seconds an inline run ran before it moved to the queue; null when it didn't. */
export function handOffAfter(r: Pick<Run, 'started_at' | 'handed_off_at'>): number | null {
  const ms = r.handed_off_at ? spanMs(r.started_at, r.handed_off_at) : null
  return ms === null ? null : Math.max(0, Math.round(ms / 1000))
}

/** The running step's percentage, when its provider reports one. */
export function runPercent(d: RunDetail | undefined): number | null {
  const running = (d?.steps ?? []).filter((s) => s.state === 'running' && typeof s.percent === 'number')
  if (!running.length) return null
  return Math.round(Math.min(100, Math.max(0, running[running.length - 1]!.percent!)))
}

/** Time in the queue and time running: "waited 2 s · ran 41 s". */
export function timeSplit(r: Pick<Run, 'queued_at' | 'started_at' | 'finished_at' | 'state'>, now = Date.now()): { waited: number | null; ran: number | null } {
  const waited = spanMs(r.queued_at, r.started_at ?? (r.state === 'queued' ? null : r.finished_at), now)
  const ran = r.started_at ? spanMs(r.started_at, r.finished_at, now) : null
  return { waited, ran }
}

/** Admin › Transforms › Runs: what was built, how long it took, what failed. Refreshes while anything is running. */
export function TransformRuns() {
  const [quick, setQuick] = usePref<Quick>('tf-runs-quick', 'newest', ['newest', 'slowest', 'failing'])
  const [state, setState] = useState<RunState | ''>('')
  const [provider, setProvider] = useState('')
  const [bindingId, setBindingId] = useState('')
  const [open, setOpen] = useState<string | null>(null)
  const providers = useProviders()
  const bindings = useBindings()
  const transforms = useTransforms()
  const filters: RunFilters = { state: quick === 'failing' ? 'failed' : state || undefined, provider: provider || undefined, binding_id: bindingId || undefined, limit: LIMIT }
  const runs = useQuery({
    queryKey: tfKeys.runs(filters),
    queryFn: ({ signal }) => tfApi.runs(filters, signal),
    refetchInterval: (q) => (q.state.data?.items?.some(isLive) ? 3000 : false),
    retry: false,
  })
  const items = useMemo(() => {
    const list = runs.data?.items ?? []
    if (quick !== 'slowest') return list
    const now = Date.now()
    return list.slice().sort((a, b) => (spanMs(b.started_at ?? b.queued_at, b.finished_at, now) ?? -1) - (spanMs(a.started_at ?? a.queued_at, a.finished_at, now) ?? -1))
  }, [runs.data, quick])
  const rules = new Map((bindings.data?.items ?? []).map((b) => [b.id, b]))
  const names = new Map((transforms.data?.items ?? []).map((t) => [t.id, t.name]))
  const live = items.filter(isLive).length
  // Percentages live in step detail: ask for it for the few runs that are running now.
  const running = items.filter((r) => r.state === 'running').slice(0, 12)
  const details = useQueries({
    queries: running.map((r) => ({ queryKey: tfKeys.run(r.id), queryFn: ({ signal }: { signal: AbortSignal }) => tfApi.run(r.id, signal), refetchInterval: 2000, retry: false })),
  })
  const percents = new Map(running.map((r, i) => [r.id, runPercent(details[i]?.data)]))

  return (
    <section className="panel">
      <p className="section-lede">Each run builds the steps a read, “Generate now” or a rule’s background build needed, for one item. Finished runs are kept for 30 days.</p>
      <LiveStrip />
      <div className="tf-filters">
        <Segmented
          label="Show"
          value={quick}
          onChange={setQuick}
          options={[
            { value: 'newest', label: 'Newest' },
            { value: 'slowest', label: 'Slowest' },
            { value: 'failing', label: 'Failing' },
          ]}
        />
        <Field label="State" htmlFor="tf-runs-state">
          <Select id="tf-runs-state" value={quick === 'failing' ? 'failed' : state} disabled={quick === 'failing'} onChange={(e) => setState(e.target.value as RunState | '')}>
            <option value="">Any</option>
            {RUN_STATES.map((s) => (
              <option key={s} value={s}>
                {s[0]!.toUpperCase() + s.slice(1)}
              </option>
            ))}
          </Select>
        </Field>
        <Field label="Provider" htmlFor="tf-runs-provider">
          <Select id="tf-runs-provider" value={provider} onChange={(e) => setProvider(e.target.value)}>
            <option value="">Any</option>
            {(providers.data?.items ?? []).map((p) => (
              <option key={p.id} value={p.id}>
                {p.id}
              </option>
            ))}
          </Select>
        </Field>
        <Field label="Rule" htmlFor="tf-runs-rule">
          <Select id="tf-runs-rule" value={bindingId} onChange={(e) => setBindingId(e.target.value)}>
            <option value="">Any</option>
            {(bindings.data?.items ?? []).map((b) => (
              <option key={b.id} value={b.id}>
                {ruleLabel(b, names)}
              </option>
            ))}
          </Select>
        </Field>
        <span className="panel-bar-gap" />
        <span className="muted tf-live" role="status">
          {live > 0 && (
            <>
              <Spinner size={13} /> {live} running · refreshing
            </>
          )}
        </span>
      </div>
      <LoadState query={runs} label="Loading runs">
        {() =>
          items.length === 0 ? (
            <EmptyState icon="activity" title={quick === 'failing' ? 'Nothing is failing' : 'No runs'}>
              {quick === 'failing' || state || provider || bindingId ? 'No run matches these filters.' : 'Runs appear when someone opens a generated file that isn’t made yet, or asks for it to be made.'}
            </EmptyState>
          ) : (
            <div className="table-wrap">
              <table className="table tf-table">
                <thead>
                  <tr>
                    <th>Item</th>
                    <th>Rule</th>
                    <th>Runs</th>
                    <th>State</th>
                    <th>Time</th>
                    <th>When</th>
                  </tr>
                </thead>
                <tbody>
                  {items.map((r) => (
                    <RunRow key={r.id} run={r} percent={percents.get(r.id) ?? null} onOpen={() => setOpen(r.id)} />
                  ))}
                </tbody>
              </table>
              {(runs.data?.items?.length ?? 0) >= LIMIT && <p className="muted tf-more">Showing the newest {LIMIT}. Narrow the filters to see older runs.</p>}
            </div>
          )
        }
      </LoadState>
      {open && <RunDrawer id={open} rule={rules.get(items.find((r) => r.id === open)?.binding_id ?? '')} onClose={() => setOpen(null)} />}
    </section>
  )
}

function ruleLabel(b: Binding, names: Map<string, string>) {
  return `${b.folder_name} · ${names.get(b.transform_id) ?? 'transform'} · ${b.pattern}`
}

function RunRow({ run: r, percent, onOpen }: { run: Run; percent: number | null; onOpen: () => void }) {
  const { waited, ran } = timeSplit(r)
  const moved = handOffAfter(r)
  return (
    <tr className="tf-click" onClick={onOpen}>
      <td>
        <button type="button" className="tf-link" onClick={(e) => (e.stopPropagation(), onOpen())} aria-label={`Run details: ${r.item_path ?? 'an item you can’t open'}`}>
          {r.item_path ?? 'An item you can’t open'}
        </button>
      </td>
      <td>
        {r.binding_folder_name ? (
          <>
            <span className="tf-strong">{r.concrete_folder || r.binding_folder_name}</span>
            {r.transform_name && <span className="info-sub"> {r.transform_name}</span>}
          </>
        ) : (
          <span className="muted">Deleted rule</span>
        )}
      </td>
      <td>
        <span className="tf-badges">
          <ClassBadge cls={r.class} />
          {r.eager && <Badge title="Started by the rule’s Build setting, not by someone opening a file">Background</Badge>}
        </span>
      </td>
      <td>
        <span className="tf-badges">
          <RunStateBadge state={r.state} />
          {r.unserved_since && isLive(r) && (
            <Badge tone="danger" icon="alert" title={`No worker has served this kind of run since ${formatDateTime(r.unserved_since)}`}>
              No worker for this kind
            </Badge>
          )}
        </span>
        {r.state === 'running' && percent !== null && <RunProgress percent={percent} />}
        {r.failed_step_op && <span className="info-sub">{r.failed_step_op}</span>}
        {moved !== null && <span className="info-sub">Moved to the queue after {moved} s</span>}
      </td>
      <td className="tf-num-cell">
        <span className="tf-times">
          <span>
            <span className="muted">queued</span> {formatDuration(waited)}
          </span>
          <span>
            <span className="muted">ran</span> {ran === null ? '—' : formatDuration(ran)}
            {isLive(r) && ran !== null && <span className="muted"> so far</span>}
          </span>
        </span>
      </td>
      <td title={formatDateTime(r.queued_at)}>{formatRelative(r.queued_at, undefined, { past: true })}</td>
    </tr>
  )
}

function RunProgress({ percent }: { percent: number }) {
  return (
    <span className="tf-progress" role="progressbar" aria-valuemin={0} aria-valuemax={100} aria-valuenow={percent} aria-label="Progress">
      <span className="tf-progress-bar">
        <span style={{ width: `${percent}%` }} />
      </span>
      <span className="tf-num-cell">{percent}%</span>
    </span>
  )
}

const HOUR = 3600_000

/** A queue kind in the screens' words: "While you wait", "In the queue", "gpu (dedicated)". */
export function kindLabel(kind: string): string {
  if (kind === 'transform.inline') return CLASS_WORDS.inline!
  if (kind === 'transform.job') return CLASS_WORDS.job!
  const dedicated = /^transform\.dedicated\.(.+)$/.exec(kind)
  return dedicated ? `${dedicated[1]} (dedicated)` : kind
}

/**
 * Live counts: queued and running across the drive and the queue kinds live
 * workers serve (from the workers report), kinds with work and no worker,
 * and runs failed in the last hour.
 */
export function LiveStrip() {
  const workers = useQuery({ queryKey: tfKeys.workers, queryFn: ({ signal }) => tfApi.workers(signal), refetchInterval: 5000, retry: false })
  const failed = useQuery({
    queryKey: tfKeys.runs({ state: 'failed', limit: 1000 }),
    queryFn: ({ signal }) => tfApi.runs({ state: 'failed', limit: 1000 }, signal),
    refetchInterval: 5000,
    retry: false,
  })
  if (workers.isError || failed.isError) return null
  const kinds = workers.data?.kinds ?? []
  const total = (k: 'queued' | 'running') => (workers.data ? kinds.reduce((n, x) => n + x[k], 0) : null)
  const now = Date.now()
  const failedHour = failed.data ? (failed.data.items ?? []).filter((r) => r.finished_at && now - Date.parse(r.finished_at) < HOUR).length : null
  const waiting = kinds.filter((k) => !k.served && k.queued > 0)
  const live = workers.data?.workers.length ?? 0
  const count = (v: number | null) => (v === null ? '…' : String(v))
  return (
    <dl className="tf-strip" aria-label="Right now" aria-live="polite">
      <div>
        <dt>Queued</dt>
        <dd>{count(total('queued'))}</dd>
      </div>
      <div>
        <dt>Running</dt>
        <dd>{count(total('running'))}</dd>
      </div>
      <div className={failedHour ? 'is-bad' : ''}>
        <dt>Failed, last hour</dt>
        <dd>{failedHour === null ? '…' : failedHour >= 1000 ? '1000+' : String(failedHour)}</dd>
      </div>
      {waiting.length > 0 && (
        <div className="is-bad">
          <dt>Waiting for a worker</dt>
          <dd>{waiting.reduce((n, k) => n + k.queued, 0)}</dd>
        </div>
      )}
      <div className="tf-strip-wide">
        <dt>Workers online</dt>
        <dd>
          {workers.isPending ? '…' : live ? `${live} · ${workers.data!.served.map(kindLabel).join(', ') || 'serving nothing'}` : <span className="muted">None</span>}
          {waiting.length > 0 && <span className="tf-strip-off"> · no worker for {waiting.map((k) => kindLabel(k.kind)).join(', ')}</span>}
        </dd>
      </div>
    </dl>
  )
}

/** One run in a side sheet: its steps in order, with what each read and made. */
export function RunDrawer({ id, rule, onClose }: { id: string; rule: Binding | undefined; onClose: () => void }) {
  const qc = useQueryClient()
  const run = useQuery({
    queryKey: tfKeys.run(id),
    queryFn: ({ signal }) => tfApi.run(id, signal),
    refetchInterval: (q) => (q.state.data && isLive(q.state.data) ? 2000 : false),
    retry: false,
  })
  const cancel = useMutation({
    mutationFn: () => tfApi.cancel(id),
    onSuccess: () => {
      toast('Cancelled')
      void qc.invalidateQueries({ queryKey: tfKeys.runs() })
      void qc.invalidateQueries({ queryKey: tfKeys.run(id) })
    },
    onError: (e) => toast(isApiError(e) && e.status === 409 ? 'It had already finished.' : `Couldn’t cancel. ${errorMessage(e)}`, { tone: 'danger' }),
  })
  const retry = useMutation({
    mutationFn: () => tfApi.retry(id),
    onSuccess: () => {
      toast('Trying again')
      void qc.invalidateQueries({ queryKey: tfKeys.runs() })
      void qc.invalidateQueries({ queryKey: tfKeys.run(id) })
    },
    onError: (e) =>
      toast(isApiError(e) && e.status === 409 ? 'Its rule was deleted, so it can’t be tried again.' : `Couldn’t try again. ${errorMessage(e)}`, { tone: 'danger' }),
  })
  const r = run.data
  return (
    <Dialog
      open
      onClose={onClose}
      size="l"
      className="tf-drawer"
      title={r ? r.item_path ?? 'An item you can’t open' : 'Run'}
      description={r?.binding_folder_name ? [r.concrete_folder || r.binding_folder_name, r.transform_name].filter(Boolean).join(' · ') : r ? 'Its rule was deleted' : undefined}
      footer={
        <>
          <Button variant="ghost" onClick={onClose}>
            Close
          </Button>
          {r && isLive(r) && (
            <Button variant="danger-ghost" icon="x" busy={cancel.isPending} onClick={() => cancel.mutate()}>
              Cancel run
            </Button>
          )}
          {r?.state === 'failed' && (
            <Button variant="primary" icon="refresh" busy={retry.isPending} onClick={() => retry.mutate()} disabled={!rule}>
              Retry
            </Button>
          )}
        </>
      }
    >
      {run.isPending ? <Spinner label="Loading the run" /> : run.isError ? <ErrorState error={run.error} onRetry={() => void run.refetch()} /> : <RunBody run={run.data} rule={rule} />}
    </Dialog>
  )
}

function RunBody({ run: r, rule }: { run: RunDetail; rule: Binding | undefined }) {
  const records = new Map((r.steps ?? []).map((s) => [s.step_id, s]))
  const steps = r.plan?.steps ?? []
  return (
    <div className="form-stack">
      <dl className="tf-dl">
        <dt>State</dt>
        <dd>
          <RunStateBadge state={r.state} />
        </dd>
        <dt>Runs</dt>
        <dd>
          <span className="tf-badges">
            <ClassBadge cls={r.class} />
            {r.eager && <Badge title="Started by the rule’s Build setting, not by someone opening a file">Background</Badge>}
          </span>
          {r.promoted_at && <span className="info-sub">Someone opened its file while it waited in the background, {formatDateTime(r.promoted_at)}.</span>}
          {handOffAfter(r) !== null && <span className="info-sub">Ran while the reader waited, then moved to the queue after {handOffAfter(r)} s.</span>}
          {r.unserved_since && isLive(r) && <span className="info-sub tf-bad">No worker has served this kind of run since {formatDateTime(r.unserved_since)}.</span>}
        </dd>
        <dt>Time</dt>
        <dd>
          {(() => {
            const { waited, ran } = timeSplit(r)
            return (
              <>
                {formatDuration(waited)} in the queue · {ran === null ? 'not started' : `ran ${formatDuration(ran)}${isLive(r) ? ' so far' : ''}`}
                {r.state === 'running' && runPercent(r) !== null && <RunProgress percent={runPercent(r)!} />}
              </>
            )
          })()}
        </dd>
        <dt>Queued</dt>
        <dd title={r.queued_at}>{formatDateTime(r.queued_at)}</dd>
        <dt>Started by</dt>
        <dd>{r.started_by ? r.started_by.name : r.eager ? 'The rule’s Build setting' : <span className="muted">—</span>}</dd>
        {rule && (
          <>
            <dt>Rule</dt>
            <dd>
              <Link to={`/admin/rules?r=${rule.id}`}>{rule.folder_name}</Link> <span className="muted">on</span> {rule.anchor_path}
            </dd>
          </>
        )}
        <dt>Item</dt>
        <dd>
          {r.item_path && r.item_id ? <Link to={`/f/${r.item_id}`}>{r.item_path}</Link> : 'An item you can’t open'}
        </dd>
        {r.worker && (
          <>
            <dt>Worker</dt>
            <dd>
              <code>{r.worker}</code>
            </dd>
          </>
        )}
        <dt>Key</dt>
        <dd>
          <code title={r.key}>{r.key.slice(0, 16)}…</code>
        </dd>
      </dl>
      {r.error && !(r.steps ?? []).some((st) => st.error === r.error) && (
        <div className="tf-note is-danger" role="alert">
          <pre className="tf-error">{r.error}</pre>
        </div>
      )}
      <section>
        <h3 className="section-h">Steps</h3>
        {steps.length === 0 ? (
          <p className="muted">No plan recorded.</p>
        ) : (
          <ol className="tf-timeline">
            {steps.map((s, i) => (
              <StepEntry key={s.id} index={i} step={s} record={records.get(s.id)} />
            ))}
          </ol>
        )}
      </section>
      {(r.plan?.outputs?.length ?? 0) > 0 && (
        <section>
          <h3 className="section-h">Makes</h3>
          <ul className="tf-plain">
            {r.plan!.outputs!.map((o) => (
              <li key={o.path}>
                <code>{o.path}</code>
              </li>
            ))}
          </ul>
        </section>
      )}
    </div>
  )
}

function StepEntry({ index, step: s, record }: { index: number; step: PlanStep; record: StepRecord | undefined }) {
  return (
    <li className={`tf-tl-step ${record?.state === 'failed' ? 'is-failed' : ''}`}>
      <div className="tf-tl-head">
        <span className="tf-step-num" aria-hidden="true">
          {index + 1}
        </span>
        <code className="tf-strong">{s.op}</code>
        <span className="muted">{s.node_id}</span>
        <span className="panel-bar-gap" />
        {record ? <RunStateBadge state={record.state} /> : <Badge title="Its result was already stored, or it hadn’t started">Not run here</Badge>}
      </div>
      <dl className="tf-dl tf-dl-tight">
        {record && (
          <>
            <dt>Took</dt>
            <dd>
              {formatDuration(spanMs(record.started_at, record.finished_at))}
              {typeof record.percent === 'number' && record.state === 'running' && <span className="muted"> · {Math.round(record.percent)}%</span>}
              {record.cache_hit && <span className="muted"> · reused a stored result</span>}
            </dd>
            <dt>Bytes</dt>
            <dd>
              {record.bytes_in === null ? '—' : formatBytes(record.bytes_in)} in → {record.bytes_out === null ? '—' : formatBytes(record.bytes_out)} out
            </dd>
          </>
        )}
        <dt>Reads</dt>
        <dd>
          <ul className="tf-plain">
            {(s.inputs ?? []).map((inp, i) => (
              <li key={i}>
                <InputLine input={inp} />
              </li>
            ))}
            {!s.inputs?.length && <li className="muted">nothing</li>}
          </ul>
        </dd>
        {s.settings && Object.keys(s.settings).length > 0 && (
          <>
            <dt>Settings</dt>
            <dd>
              <code className="tf-wrap">{Object.entries(s.settings).map(([k, v]) => `${k}=${typeof v === 'string' ? v : JSON.stringify(v)}`).join('  ')}</code>
            </dd>
          </>
        )}
      </dl>
      {record?.error && <pre className="tf-error">{record.error}</pre>}
    </li>
  )
}

export function InputLine({ input: i }: { input: PlanInput }) {
  const hidden = i.name === REDACTED || i.rel === REDACTED
  if (hidden)
    return (
      <span className="muted" title="A file you can’t open">
        <code>{i.port}</code> ← <Icon name="lock" size={12} /> hidden: a file you can’t open
      </span>
    )
  if (i.step_key)
    return (
      <span>
        <code>{i.port}</code> ← result of an earlier step <span className="muted">({i.output ?? i.name})</span>
      </span>
    )
  return (
    <span>
      <code>{i.port}</code> ← <code>{i.rel ?? i.name}</code>
    </span>
  )
}
