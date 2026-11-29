import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { errorMessage } from '../../api/client'
import { scriptKeys, scriptName, scriptsApi, type AutomationState, type AutomationSubscription, type Delivery } from '../../api/scripts'
import { toast } from '../../components/Toast'
import { Badge, Button, EmptyState, ErrorState, Spinner } from '../../components/ui'
import { formatDateTime, formatRelative, plural } from '../../lib/format'
import '../../scripts/scripts.css'

// Admin › Scripts › Automation (spec S-10, S-13, §6.2): whether hooks and
// schedules run here and why not, how far behind the event log they are, a
// gap left by an outage, each binding's hooks and schedules with their last
// run and next tick, and the dead letters, which an admin retries or skips.

const LAST_TONE: Record<string, 'neutral' | 'accent' | 'warn' | 'danger'> = { succeeded: 'neutral', running: 'accent', queued: 'accent', dead: 'danger', skipped: 'warn', cancelled: 'warn' }

function lag(seconds: number) {
  if (seconds < 1) return 'up to date'
  if (seconds < 90) return `${Math.round(seconds)} s behind`
  if (seconds < 5400) return `${Math.round(seconds / 60)} min behind`
  return `${Math.round(seconds / 3600)} h behind`
}

function Subscriptions({ subs }: { subs: AutomationSubscription[] }) {
  if (subs.length === 0) return <p className="muted">No hooks or schedules are attached.</p>
  const byBinding = new Map<string, AutomationSubscription[]>()
  for (const s of subs) byBinding.set(s.binding_id, [...(byBinding.get(s.binding_id) ?? []), s])
  return (
    <>
      {[...byBinding.entries()].map(([binding, list]) => (
        <section key={binding} aria-label={`${scriptName(list[0]!.script)}: hooks and schedules`}>
          <h5 className="sv-auto-name">{scriptName(list[0]!.script)}</h5>
          <div className="sv-table-wrap">
            <table className="table sv-auto">
              <colgroup>
                <col className="sv-auto-on" />
                <col className="sv-auto-last" />
                <col className="sv-auto-next" />
                <col className="sv-auto-n" />
                <col className="sv-auto-n" />
                <col />
              </colgroup>
              <thead>
                <tr>
                  <th>On</th>
                  <th>Last run</th>
                  <th>Next</th>
                  <th>Waiting</th>
                  <th>Dead</th>
                  <th>Skipped</th>
                </tr>
              </thead>
              <tbody>
                {list.map((s) => (
                  <tr key={s.id}>
                    <td>
                      <span className="sv-auto-kind">
                        <Badge tone="neutral" icon={s.kind === 'every' ? 'clock' : 'activity'}>
                          {s.kind === 'every' ? 'schedule' : 'event'}
                        </Badge>
                        <code>{s.name}</code>
                      </span>
                    </td>
                    <td>{s.last ? <><Badge tone={LAST_TONE[s.last.state] ?? 'neutral'}>{s.last.state}</Badge> {formatRelative(s.last.at)}</> : <span className="muted">never</span>}</td>
                    <td>
                      {s.kind === 'every' ? (
                        s.next_at ? (
                          <span title={s.next_at}>
                            {formatDateTime(s.next_at)} <span className="muted">· {formatRelative(s.next_at)}</span>
                          </span>
                        ) : (
                          '—'
                        )
                      ) : (
                        <span className="muted">on each event</span>
                      )}
                    </td>
                    <td className="num">{s.queued}</td>
                    <td className="num">{s.dead > 0 ? <Badge tone="danger">{s.dead}</Badge> : 0}</td>
                    <td className="sv-only">
                      {s.skipped_self > 0 && `${plural(s.skipped_self, 'event')} it caused itself`}
                      {s.skipped_self > 0 && s.missed_ticks > 0 && ' · '}
                      {s.missed_ticks > 0 && `${plural(s.missed_ticks, 'missed tick')}`}
                      {s.skipped_self === 0 && s.missed_ticks === 0 && '—'}
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </section>
      ))}
    </>
  )
}

/** "Inbox tagger" over "on file.created · the file": the script first, then what woke it. */
export function deliveryWhat(d: Delivery, scripts: Map<string, string>) {
  const script = scripts.get(d.binding_id) ?? d.subscription.name
  const why = d.event ? `on ${d.event.type}` : d.tick_at ? `the ${d.subscription.name} run of ${formatDateTime(d.tick_at)}` : d.subscription.name
  return (
    <>
      <strong>{script}</strong>
      <div className="sv-only">
        {why}
        {d.event?.node_id && (
          <>
            {' · '}
            <a href={`/n/${d.event.node_id}`}>the item</a>
          </>
        )}
      </div>
    </>
  )
}

function DeadLetters({ scripts }: { scripts: Map<string, string> }) {
  const qc = useQueryClient()
  const dead = useQuery({ queryKey: scriptKeys.deliveries('dead'), queryFn: ({ signal }) => scriptsApi.deliveries({ state: 'dead', limit: 50 }, signal) })
  const done = (what: string) => () => {
    toast(what)
    void qc.invalidateQueries({ queryKey: scriptKeys.deliveries('dead') })
    void qc.invalidateQueries({ queryKey: scriptKeys.automation })
  }
  const retry = useMutation({ mutationFn: (id: string) => scriptsApi.retryDelivery(id), onSuccess: done('Queued to run again'), onError: (e) => toast(`Couldn’t retry it. ${errorMessage(e)}`, { tone: 'danger' }) })
  const skip = useMutation({ mutationFn: (id: string) => scriptsApi.skipDelivery(id, 'admin'), onSuccess: done('Skipped'), onError: (e) => toast(`Couldn’t skip it. ${errorMessage(e)}`, { tone: 'danger' }) })
  if (dead.isPending) return <Spinner label="Loading dead letters" />
  if (dead.isError) return <ErrorState error={dead.error} onRetry={() => void dead.refetch()} />
  const rows = dead.data.deliveries
  if (rows.length === 0) return <p className="muted">No dead letters.</p>
  return (
    <div className="sv-table-wrap">
      <table className="table" aria-label="Dead letters">
        <thead>
          <tr>
            <th>What</th>
            <th>Why it stopped</th>
            <th>Attempts</th>
            <th>Since</th>
            <th />
          </tr>
        </thead>
        <tbody>
          {rows.map((d) => (
            <tr key={d.id}>
              <td>{deliveryWhat(d, scripts)}</td>
              <td>
                {d.last_error?.code ? <code>{d.last_error.code}</code> : d.reason ?? '—'}
                {d.last_error?.message && <div className="sv-only">{d.last_error.message}</div>}
              </td>
              <td className="num">{d.attempts}</td>
              <td title={formatDateTime(d.created_at)}>{formatRelative(d.created_at)}</td>
              <td>
                <span className="sv-row-actions">
                  <Button size="s" icon="refresh" busy={retry.isPending && retry.variables === d.id} onClick={() => retry.mutate(d.id)}>
                    Retry
                  </Button>
                  <Button size="s" variant="ghost" busy={skip.isPending && skip.variables === d.id} onClick={() => skip.mutate(d.id)}>
                    Skip
                  </Button>
                </span>
              </td>
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  )
}

const PART_WORDS: { key: 'hooks' | 'schedules' | 'calls'; label: string; env: string; off: string }[] = [
  { key: 'hooks', label: 'Hooks', env: 'DRIVE_SCRIPTS_HOOKS', off: 'a version with hooks can’t be approved, and no hook runs' },
  { key: 'schedules', label: 'Schedules', env: 'DRIVE_SCRIPTS_SCHEDULES', off: 'a version with schedules can’t be approved, and no schedule runs' },
  { key: 'calls', label: 'Direct calls', env: 'DRIVE_SCRIPTS_CALLS', off: 'one script’s action can’t call another’s; scripts set each other off by events only' },
]

/** The release switches (scripts_parts.go): clicks are the base; each other part is off unless set. */
export function ScriptParts({ parts }: { parts?: AutomationState['parts'] }) {
  if (!parts) return null
  return (
    <ul className="sv-list" aria-label="Parts switched on">
      <li>
        <Badge tone="neutral">on</Badge> <strong>Clicks</strong> <span className="muted">· actions people run from a folder (the base)</span>
      </li>
      {PART_WORDS.map((p) => (
        <li key={p.key}>
          <Badge tone={parts[p.key] ? 'neutral' : 'warn'}>{parts[p.key] ? 'on' : 'off'}</Badge> <strong>{p.label}</strong>{' '}
          <span className="muted">
            · {parts[p.key] ? 'switched on' : `off: ${p.off}`} (<code>{p.env}</code>)
          </span>
        </li>
      ))}
    </ul>
  )
}

export function ScriptsAutomation() {
  const a = useQuery({ queryKey: scriptKeys.automation, queryFn: ({ signal }) => scriptsApi.automation(signal), refetchInterval: 30_000 })
  if (a.isPending) return <Spinner label="Loading automation" />
  if (a.isError) return <ErrorState error={a.error} onRetry={() => void a.refetch()} />
  const s = a.data
  return (
    <div className="sv-admin-section">
      {s.on ? (
        <p className="section-lede">
          Hooks and schedules run here, on {plural(s.automation_slots, 'slot')} of {s.slots} (one is always kept for clicks). The event log follower is {lag(s.cursor.lag_seconds)}.
        </p>
      ) : (
        <EmptyState icon="clock" title="Hooks and schedules are off">
          {s.off_reason ? `They don’t run here: ${s.off_reason}.` : 'They don’t run here. Actions people click still work.'}
        </EmptyState>
      )}
      <h4>What runs on this drive</h4>
      <ScriptParts parts={s.parts} />
      {s.gap && (
        <p className="sv-confirm-text" role="status">
          Events {s.gap.from_seq}–{s.gap.to_seq} were older than the delivery window when automation caught up ({formatRelative(s.gap.at)}), so no hook ran for them.
        </p>
      )}
      <h4>Hooks and schedules</h4>
      <Subscriptions subs={s.subscriptions} />
      <h4>Dead letters</h4>
      <p className="muted">A delivery that failed for a reason retrying won’t fix, or ran out of attempts. Retry it once the cause is fixed, or skip it.</p>
      <DeadLetters scripts={new Map(s.subscriptions.map((x) => [x.binding_id, scriptName(x.script)]))} />
    </div>
  )
}
