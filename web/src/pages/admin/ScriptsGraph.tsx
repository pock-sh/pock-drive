import { useMemo, useState } from 'react'
import { useQuery } from '@tanstack/react-query'
import { scriptKeys, scriptName, scriptsApi, type ScriptGraph } from '../../api/scripts'
import { EmptyState, ErrorState, Field, Select, Spinner } from '../../components/ui'
import '../../scripts/scripts.css'

// Admin › Scripts › Graph, "can trigger" (D11, §6.2): from declarations and
// rights only, never from runs. For each script: the events it can cause
// (its own announcements, and the drive events its write rights cause), the
// scripts whose hooks react to them, and the actions it may call. Drawn as a
// plain layered SVG (no dependency), with the same facts as lists beside it.

type Edge = ScriptGraph['edges'][number]
type GNode = ScriptGraph['nodes'][number]

/** Every edge pointed the way things happen: binding → event → binding, binding → binding. */
export function directed(g: ScriptGraph): Edge[] {
  const kind = new Map(g.nodes.map((n) => [n.id, n.kind]))
  return g.edges.map((e) => {
    if (e.kind === 'subscribes' && kind.get(e.from) === 'binding' && kind.get(e.to) === 'event') return { ...e, from: e.to, to: e.from }
    if ((e.kind === 'emits' || e.kind === 'writes') && kind.get(e.from) === 'event') return { ...e, from: e.to, to: e.from }
    return e
  })
}

/** What one set of bindings can set off: nodes reachable downstream, a few steps out. */
export function downstream(edges: Edge[], start: Set<string>, steps = 6): Set<string> {
  const seen = new Set(start)
  let frontier = [...start]
  for (let i = 0; i < steps && frontier.length; i++) {
    const next: string[] = []
    for (const e of edges) if (frontier.includes(e.from) && !seen.has(e.to)) {
      seen.add(e.to)
      next.push(e.to)
    }
    frontier = next
  }
  return seen
}

/** Layers by longest path from the sources; a cycle stops growing after one pass per node. */
export function layers(nodes: GNode[], edges: Edge[]): Map<string, number> {
  const layer = new Map(nodes.map((n) => [n.id, 0]))
  for (let pass = 0; pass < nodes.length; pass++) {
    let moved = false
    for (const e of edges) {
      const want = (layer.get(e.from) ?? 0) + 1
      if (layer.has(e.to) && want > layer.get(e.to)! && want < nodes.length) {
        layer.set(e.to, want)
        moved = true
      }
    }
    if (!moved) break
  }
  return layer
}

const W = 196
const H = 34
const GAP_X = 80
const GAP_Y = 16

function clip(s: string, n = 27) {
  return s.length > n ? `${s.slice(0, n - 1)}…` : s
}

/**
 * A node's name. A long event name ("script.project.file_classified") is
 * set on two lines, its namespace small above its name, rather than cut off
 * in the middle of the part that says what happened.
 */
export function Label({ text, event }: { text: string; event: boolean }) {
  const dot = text.lastIndexOf('.')
  if (event && text.length > 21 && dot > 0) {
    return (
      <text x={14}>
        <tspan className="sv-g-ns" x={14} y={13}>
          {clip(text.slice(0, dot + 1), 34)}
        </tspan>
        <tspan x={14} y={27}>
          {clip(text.slice(dot + 1))}
        </tspan>
      </text>
    )
  }
  return (
    <text x={12} y={H / 2 + 4}>
      {clip(text)}
    </text>
  )
}

function GraphSvg({ nodes, edges, focus, name }: { nodes: GNode[]; edges: Edge[]; focus: Set<string>; name: (n: GNode) => string }) {
  const layer = layers(nodes, edges)
  const cols = new Map<number, GNode[]>()
  for (const n of nodes) cols.set(layer.get(n.id)!, [...(cols.get(layer.get(n.id)!) ?? []), n])
  const pos = new Map<string, { x: number; y: number }>()
  let maxRows = 0
  for (const [c, list] of cols) {
    list.sort((a, b) => a.kind.localeCompare(b.kind) || name(a).localeCompare(name(b)))
    list.forEach((n, i) => pos.set(n.id, { x: 12 + c * (W + GAP_X), y: 12 + i * (H + GAP_Y) }))
    maxRows = Math.max(maxRows, list.length)
  }
  const width = 24 + cols.size * W + Math.max(0, cols.size - 1) * GAP_X
  const height = 24 + maxRows * H + Math.max(0, maxRows - 1) * GAP_Y + 30
  return (
    <svg className="sv-graph" viewBox={`0 0 ${width} ${height}`} role="img" aria-label={`What can trigger what: ${nodes.length} scripts and events, ${edges.length} links`}>
      <defs>
        <marker id="sv-arrow" viewBox="0 0 8 8" refX="7" refY="4" markerWidth="7" markerHeight="7" orient="auto-start-reverse">
          <path d="M0 0 L8 4 L0 8 z" style={{ fill: 'var(--ink-3)', stroke: 'none' }} />
        </marker>
      </defs>
      {edges.map((e, i) => {
        const a = pos.get(e.from)
        const b = pos.get(e.to)
        if (!a || !b) return null
        const x1 = a.x + W
        const y1 = a.y + H / 2
        const x2 = b.x
        const y2 = b.y + H / 2
        // A link back to an earlier column loops under the boxes.
        const d =
          x2 > x1
            ? `M${x1} ${y1} C${x1 + GAP_X / 2} ${y1}, ${x2 - GAP_X / 2} ${y2}, ${x2 - 2} ${y2}`
            : `M${x1} ${y1} C${x1 + 40} ${height - 4}, ${x2 - 40} ${height - 4}, ${x2 - 2} ${y2}`
        return <path key={i} d={d} className={`is-${e.kind}`} markerEnd="url(#sv-arrow)" />
      })}
      {nodes.map((n) => {
        const p = pos.get(n.id)!
        return (
          <g key={n.id} transform={`translate(${p.x} ${p.y})`} className={`sv-g-${n.kind} ${focus.has(n.id) ? 'sv-g-focus' : ''}`}>
            <title>{n.kind === 'binding' ? `${name(n)} (${n.label})` : name(n)}</title>
            <rect width={W} height={H} rx={n.kind === 'event' ? H / 2 : 8} />
            <Label text={name(n)} event={n.kind === 'event'} />
          </g>
        )
      })}
    </svg>
  )
}

export function ScriptsGraph() {
  const g = useQuery({ queryKey: scriptKeys.graph, queryFn: ({ signal }) => scriptsApi.graph(signal) })
  const b = useQuery({ queryKey: scriptKeys.bindings, queryFn: ({ signal }) => scriptsApi.bindings({}, signal) })
  const [script, setScript] = useState('')
  // Which script each binding belongs to, from the bindings list (the
  // graph names a binding "binding:<id>", an event "event:<type>").
  const scriptOf = useMemo(() => new Map((b.data?.bindings ?? []).map((r) => [`binding:${r.id}`, scriptName(r.script)])), [b.data])
  const scripts = useMemo(() => [...new Set(scriptOf.values())].sort(), [scriptOf])
  const view = useMemo(() => {
    if (!g.data) return null
    const edges = directed(g.data)
    const label = new Map(g.data.nodes.map((n) => [n.id, n.label]))
    const mine = new Set(g.data.nodes.filter((n) => n.kind === 'binding' && scriptOf.get(n.id) === script).map((n) => n.id))
    const keep = script ? downstream(edges, mine) : new Set(g.data.nodes.map((n) => n.id))
    const nodes = g.data.nodes.filter((n) => keep.has(n.id))
    const shown = edges.filter((e) => keep.has(e.from) && keep.has(e.to))
    const from = (kinds: Edge['kind'][]) => shown.filter((e) => mine.has(e.from) && kinds.includes(e.kind))
    const causes = from(['emits', 'writes']).map((e) => ({ id: e.to, label: label.get(e.to) ?? e.to, own: e.kind === 'emits' }))
    const reacting = shown
      .filter((e) => e.kind === 'subscribes' && causes.some((c) => c.id === e.from))
      .map((e) => ({ event: label.get(e.from) ?? e.from, who: scriptOf.get(e.to) ?? label.get(e.to) ?? e.to }))
    const calls = from(['calls']).map((e) => scriptOf.get(e.to) ?? label.get(e.to) ?? e.to)
    return { nodes, edges: shown, mine, causes, reacting, calls }
  }, [g.data, scriptOf, script])
  // A binding is drawn as its script's name; an event as its type.
  const name = (n: GNode) => (n.kind === 'binding' ? (scriptOf.get(n.id) ?? n.label) : n.label.replace(/^event:/, ''))

  if (g.isPending) return <Spinner label="Loading the graph" />
  if (g.isError) return <ErrorState error={g.error} onRetry={() => void g.refetch()} />
  if (!view || g.data.nodes.length === 0) return <EmptyState icon="code" title="Nothing to draw yet">Approved and attached scripts appear here with what they can set off.</EmptyState>
  return (
    <div className="sv-admin-section">
      <p className="section-lede">What each script can set off, read from its declaration and rights (not from what has run): the events it can cause, the scripts whose hooks react to them, and the actions it may call.</p>
      <Field label="Script" htmlFor="sv-graph-script">
        <Select id="sv-graph-script" value={script} onChange={(e) => setScript(e.target.value)}>
          <option value="">All scripts</option>
          {scripts.map((s) => (
            <option key={s} value={s}>
              {s}
            </option>
          ))}
        </Select>
      </Field>
      <div className="sv-table-wrap">
        <GraphSvg nodes={view.nodes} edges={view.edges} focus={view.mine} name={name} />
      </div>
      <ul className="sv-graph-legend" aria-label="Key">
        <li>
          <span className="sv-key is-binding" /> a script, where it is attached
        </li>
        <li>
          <span className="sv-key is-event" /> an event
        </li>
        <li>
          <span className="sv-key is-line" /> causes or reacts to
        </li>
        <li>
          <span className="sv-key is-calls" /> may call
        </li>
      </ul>
      {script && (
        <div className="sv-meters" aria-label={`What ${script} can trigger`}>
          <section>
            <h4>Events it can cause</h4>
            {view.causes.length ? (
              <ul className="sv-list">
                {view.causes.map((c) => (
                  <li key={c.id}>
                    <code>{c.label}</code> <span className="sv-only">{c.own ? 'announced by it' : 'from its changes'}</span>
                  </li>
                ))}
              </ul>
            ) : (
              <p className="muted">None.</p>
            )}
          </section>
          <section>
            <h4>Scripts that react</h4>
            {view.reacting.length ? (
              <ul className="sv-list">
                {view.reacting.map((r, i) => (
                  <li key={i}>
                    {r.who} <span className="sv-only">on {r.event}</span>
                  </li>
                ))}
              </ul>
            ) : (
              <p className="muted">None.</p>
            )}
          </section>
          <section>
            <h4>Actions it may call</h4>
            {view.calls.length ? (
              <ul className="sv-list">
                {view.calls.map((c, i) => (
                  <li key={i}>{c}</li>
                ))}
              </ul>
            ) : (
              <p className="muted">None.</p>
            )}
          </section>
        </div>
      )}
    </div>
  )
}
