import { useState } from 'react'
import { useQuery } from '@tanstack/react-query'
import { CHAIN_LIMITS, scriptKeys, scriptName, scriptsApi, type Chain, type ChainDelivery, type ChainRun } from '../../api/scripts'
import { Badge, EmptyState, ErrorState, Spinner, Switch } from '../../components/ui'
import { formatRelative, plural } from '../../lib/format'
import '../../scripts/scripts.css'

// Admin › Scripts › Chains (spec S-15): every run belongs to a chain (a click,
// an event or a tick, and everything it set off), which shares one budget:
// depth 4, 20 runs, 200 writes, 2 minutes. Chains that hit a limit come
// first; one chain shows its runs as the tree of what caused what, from each
// run's lineage (the event call tree), and the deliveries that did not run:
// a hook that came back in its own ancestry (loop_detected), or one past the
// fan-out cap (chain_limit).

const LIMIT_WORDS: Record<NonNullable<Chain['limited']>, string> = {
  depth: 'went more than 4 steps deep',
  runs: 'set off more than 20 runs',
  writes: 'made more than 200 changes',
  time: 'ran for more than 2 minutes in all',
  fanout: 'set off more than 8 hooks at one step',
  loop: 'came back to a hook already on its path (a loop)',
}
const REASON_WORDS: Record<string, string> = {
  loop_detected: 'a loop: this hook is already on the path that led here',
  chain_limit: 'past the chain’s limits',
  filter_changed: 'its filter no longer matched',
  switched_off: 'hooks were switched off',
}
const ROOT_WORDS: Record<Chain['root_kind'], string> = { click: 'a click', event: 'an event', schedule: 'a schedule' }

function Meter({ label, used, max, unit = '' }: { label: string; used: number; max: number; unit?: string }) {
  const pct = Math.min(100, Math.round((used / max) * 100))
  return (
    <div className={`sv-meter ${used >= max ? 'is-full' : ''}`}>
      <span>
        {label}: {used}
        {unit} of {max}
        {unit}
      </span>
      <span className="sv-meter-bar" role="meter" aria-label={label} aria-valuemin={0} aria-valuemax={max} aria-valuenow={used}>
        <span style={{ width: `${pct}%` }} />
      </span>
    </div>
  )
}

/** The run that set r off: its caller, or the run before it on its lineage (an event's). */
function causeOf(r: ChainRun): string | null {
  if (r.parent_run_id) return r.parent_run_id
  const l = r.lineage ?? []
  return l.length >= 2 ? l[l.length - 2].run_id : null
}

/** Runs in cause order: each under the run that set it off. */
function ordered(runs: ChainRun[]): ChainRun[] {
  const kids = new Map<string | null, ChainRun[]>()
  const ids = new Set(runs.map((r) => r.id))
  for (const r of runs) {
    const c = causeOf(r)
    const p = c && ids.has(c) ? c : null
    kids.set(p, [...(kids.get(p) ?? []), r])
  }
  const out: ChainRun[] = []
  const walk = (p: string | null) => {
    for (const r of (kids.get(p) ?? []).sort((a, b) => a.depth - b.depth)) {
      out.push(r)
      walk(r.id)
    }
  }
  walk(null)
  return out
}

function ChainDetail({ id }: { id: string }) {
  const q = useQuery({ queryKey: scriptKeys.chain(id), queryFn: ({ signal }) => scriptsApi.chain(id, signal) })
  if (q.isPending) return <Spinner label="Loading the chain" />
  if (q.isError) return <ErrorState error={q.error} onRetry={() => void q.refetch()} />
  const { chain, runs } = q.data
  const notRun: ChainDelivery[] = (q.data.deliveries ?? []).filter((d) => d.state === 'skipped' || d.state === 'dead' || d.state === 'cancelled')
  return (
    <div className="sv-admin-section" aria-label="Chain">
      <p>
        Started by {ROOT_WORDS[chain.root_kind]}
        {chain.person ? ` by ${chain.person.name}` : ''} {formatRelative(chain.created_at)}.
        {chain.limited && (
          <>
            {' '}
            <Badge tone="danger">chain limit</Badge> It {LIMIT_WORDS[chain.limited]}, so the rest was stopped.
          </>
        )}
      </p>
      <div className="sv-meters">
        <Meter label="Depth" used={chain.max_depth} max={CHAIN_LIMITS.depth} />
        <Meter label="Runs" used={chain.runs} max={CHAIN_LIMITS.runs} />
        <Meter label="Changes" used={chain.writes} max={CHAIN_LIMITS.writes} />
        <Meter label="Run time" used={Math.round(chain.run_ms / 1000)} max={CHAIN_LIMITS.run_ms / 1000} unit=" s" />
      </div>
      <ol className="sv-list" aria-label="Runs in this chain">
        {ordered(runs).map((r) => (
          <li key={r.id} className="sv-chain-run" style={{ paddingLeft: r.depth * 20 }}>
            <Badge tone={r.state === 'succeeded' ? 'neutral' : r.state === 'skipped' ? 'warn' : 'danger'}>{r.state}</Badge>
            <span>
              <strong>{scriptName(r.script)}</strong> · {r.entry} <span className="muted">({r.trigger})</span>
            </span>
            <span className="sv-only">
              {plural(r.writes, 'change')}
              {r.duration_ms !== null ? ` · ${r.duration_ms} ms` : ''}
            </span>
          </li>
        ))}
      </ol>
      {notRun.length > 0 && (
        <>
          <h5>Not run</h5>
          <ol className="sv-list" aria-label="Deliveries not run">
            {notRun.map((d) => (
              <li key={d.id} className="sv-chain-run" style={{ paddingLeft: d.depth * 20 }}>
                <Badge tone={d.reason === 'loop_detected' || d.reason === 'chain_limit' ? 'danger' : 'warn'}>{d.state}</Badge>
                <span>
                  <strong>{scriptName(d.script)}</strong> · {d.hook}
                </span>
                <span className="sv-only">{d.reason ? (REASON_WORDS[d.reason] ?? d.reason) : ''}</span>
                {d.lineage && d.lineage.length > 0 && <span className="muted"> · after {d.lineage.map((h) => h.entry).join(' → ')}</span>}
              </li>
            ))}
          </ol>
          <p className="muted">The person who started the chain sees only their own run; nothing of these.</p>
        </>
      )}
    </div>
  )
}

export function ScriptsChains() {
  const [limitedOnly, setLimitedOnly] = useState(false)
  const [open, setOpen] = useState<string | null>(null)
  const q = useQuery({ queryKey: scriptKeys.chains(limitedOnly), queryFn: ({ signal }) => scriptsApi.chains({ limited: limitedOnly }, signal) })
  return (
    <div className="sv-admin-section">
      <p className="section-lede">Every run belongs to a chain: what one click, event or schedule set off. A chain shares one budget: 4 steps deep, 20 runs, 200 changes, 2 minutes, at most 8 hooks at one step; a hook that comes back on its own path is a loop, and is not run.</p>
      <Switch checked={limitedOnly} onChange={setLimitedOnly} label="Only chains that hit a limit" />
      {q.isPending ? (
        <Spinner label="Loading chains" />
      ) : q.isError ? (
        <ErrorState error={q.error} onRetry={() => void q.refetch()} />
      ) : q.data.chains.length === 0 ? (
        <EmptyState icon="activity" title={limitedOnly ? 'No chain has hit a limit' : 'No chains yet'} />
      ) : (
        <div className="sv-cat">
          <ul className="sv-cat-list" role="listbox" aria-label="Chains">
            {q.data.chains.map((c) => (
              <li key={c.id}>
                <button type="button" role="option" aria-selected={open === c.id} className={`sv-cat-item ${open === c.id ? 'is-on' : ''}`} onClick={() => setOpen(c.id)}>
                  <span className="sv-cat-name">
                    {ROOT_WORDS[c.root_kind]} · {plural(c.runs, 'run')}
                  </span>
                  <span className="sv-cat-path">
                    {c.person ? `${c.person.name} · ` : ''}
                    {formatRelative(c.created_at)}
                  </span>
                  {c.limited && (
                    <span className="sv-cat-state">
                      <Badge tone="danger">limit: {c.limited}</Badge>
                    </span>
                  )}
                </button>
              </li>
            ))}
          </ul>
          <div className="sv-cat-detail">{open ? <ChainDetail id={open} /> : <p className="muted">Choose a chain to see what caused what.</p>}</div>
        </div>
      )}
    </div>
  )
}
