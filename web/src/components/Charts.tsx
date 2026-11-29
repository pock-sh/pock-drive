import { useId, useLayoutEffect, useRef, useState, type KeyboardEvent, type PointerEvent as ReactPointerEvent, type ReactNode } from 'react'
import { niceTicks } from '../lib/overview'

// Hand-rolled SVG charts for the admin overview: a single-series column chart
// and a single-series area chart. One hue (--series-1), hairline grid, thin
// marks with 4px rounded data ends, a crosshair/hover tooltip that keyboard
// focus also drives, and a table twin in ChartCard so no value is hover-only.
// The SVG is drawn at its real pixel width (measured), so text never scales.

export interface Point {
  date: string
  value: number
}

const PAD = { top: 10, right: 12, bottom: 22, left: 44 }
const BAR_MAX = 24
const GAP = 2

export function shortDate(iso: string) {
  const d = new Date(`${iso.slice(0, 10)}T00:00:00Z`)
  if (Number.isNaN(d.getTime())) return iso
  return d.toLocaleDateString('en-AU', { day: 'numeric', month: 'short', timeZone: 'UTC' })
}

export function longDate(iso: string) {
  const d = new Date(`${iso.slice(0, 10)}T00:00:00Z`)
  if (Number.isNaN(d.getTime())) return iso
  return d.toLocaleDateString('en-AU', { weekday: 'short', day: 'numeric', month: 'short', year: 'numeric', timeZone: 'UTC' })
}

function useWidth<T extends HTMLElement>() {
  const ref = useRef<T>(null)
  const [w, setW] = useState(0)
  useLayoutEffect(() => {
    const el = ref.current
    if (!el) return
    setW(el.clientWidth)
    const ro = new ResizeObserver((entries) => setW(Math.round(entries[0]?.contentRect.width ?? el.clientWidth)))
    ro.observe(el)
    return () => ro.disconnect()
  }, [])
  return [ref, w] as const
}

/** Which x labels to print: first, last, and a middle one when there's room. */
function xLabelIdx(n: number, width: number): number[] {
  if (n <= 1) return [0]
  if (width < 260) return [0, n - 1]
  return [0, Math.floor((n - 1) / 2), n - 1]
}

/** Shared frame: axes, grid, hover state and the tooltip. */
function useHover(n: number) {
  const [active, setActive] = useState<number | null>(null)
  const onKeyDown = (e: KeyboardEvent) => {
    if (n === 0) return
    if (e.key === 'ArrowRight' || e.key === 'ArrowLeft') {
      e.preventDefault()
      e.stopPropagation()
      setActive((a) => Math.max(0, Math.min(n - 1, (a ?? (e.key === 'ArrowRight' ? -1 : n)) + (e.key === 'ArrowRight' ? 1 : -1))))
    } else if (e.key === 'Home') setActive(0)
    else if (e.key === 'End') setActive(n - 1)
    else if (e.key === 'Escape') setActive(null)
  }
  return { active, setActive, onKeyDown }
}

function Tooltip({ x, width, value, label }: { x: number; width: number; value: string; label: string }) {
  // Keep it inside the card: flip to the left of the pointer near the right edge.
  const left = Math.max(0, Math.min(x - 70, width - 150))
  return (
    <div className="viz-tip" style={{ left }} role="status">
      <strong>{value}</strong>
      <span>{label}</span>
    </div>
  )
}

function Grid({ ticks, y, width, format }: { ticks: number[]; y: (v: number) => number; width: number; format: (n: number) => string }) {
  return (
    <g className="viz-grid" aria-hidden="true">
      {ticks.map((t) => (
        <g key={t}>
          <line x1={PAD.left} x2={width - PAD.right} y1={y(t)} y2={y(t)} className={t === 0 ? 'viz-base' : undefined} />
          <text x={PAD.left - 8} y={y(t)} dy="0.32em" textAnchor="end">
            {format(t)}
          </text>
        </g>
      ))}
    </g>
  )
}

function XLabels({ data, x, width, height }: { data: Point[]; x: (i: number) => number; width: number; height: number }) {
  const idx = xLabelIdx(data.length, width)
  return (
    <g className="viz-x" aria-hidden="true">
      {idx.map((i, k) => (
        <text key={i} x={x(i)} y={height - 6} textAnchor={k === 0 && idx.length > 1 ? 'start' : k === idx.length - 1 && idx.length > 1 ? 'end' : 'middle'}>
          {shortDate(data[i]!.date)}
        </text>
      ))}
    </g>
  )
}

/** Bar path with a rounded top (data end) and a square base. */
function barPath(x: number, w: number, top: number, base: number) {
  const h = base - top
  const r = Math.min(4, w / 2, h)
  return `M${x},${base}V${top + r}Q${x},${top} ${x + r},${top}H${x + w - r}Q${x + w},${top} ${x + w},${top + r}V${base}Z`
}

export function ColumnChart({ data, format, axisFormat = format, label, height = 132 }: { data: Point[]; format: (n: number) => string; axisFormat?: (n: number) => string; label: string; height?: number }) {
  const [ref, width] = useWidth<HTMLDivElement>()
  const { active, setActive, onKeyDown } = useHover(data.length)
  const descId = useId()
  const max = Math.max(0, ...data.map((d) => d.value))
  const ticks = niceTicks(max, 3)
  const top = ticks[ticks.length - 1]!
  const plotW = Math.max(0, width - PAD.left - PAD.right)
  const band = data.length ? plotW / data.length : 0
  const barW = Math.max(1, Math.min(BAR_MAX, band - GAP))
  const base = height - PAD.bottom
  const y = (v: number) => base - (v / top) * (base - PAD.top)
  const cx = (i: number) => PAD.left + band * i + band / 2

  const pick = (e: ReactPointerEvent<SVGSVGElement>) => {
    const r = e.currentTarget.getBoundingClientRect()
    const i = Math.floor((e.clientX - r.left - PAD.left) / band)
    setActive(i >= 0 && i < data.length ? i : null)
  }

  return (
    <div className="viz" ref={ref}>
      {width > 0 && (
        <svg
          width={width}
          height={height}
          role="img"
          aria-label={label}
          aria-describedby={descId}
          tabIndex={0}
          onPointerMove={pick}
          onPointerLeave={() => setActive(null)}
          onKeyDown={onKeyDown}
          onBlur={() => setActive(null)}
        >
          <Grid ticks={ticks} y={y} width={width} format={axisFormat} />
          {active !== null && <rect className="viz-band" x={PAD.left + band * active} y={PAD.top} width={band} height={base - PAD.top} />}
          <g className="viz-bars">
            {data.map((d, i) =>
              d.value > 0 ? <path key={d.date} d={barPath(cx(i) - barW / 2, barW, y(d.value), base)} className={active !== null && active !== i ? 'is-dim' : undefined} /> : null,
            )}
          </g>
          <XLabels data={data} x={(i) => cx(i)} width={width} height={height} />
        </svg>
      )}
      <p id={descId} className="sr-only">
        Use the left and right arrow keys to read each day.
      </p>
      {active !== null && data[active] && <Tooltip x={cx(active)} width={width} value={format(data[active]!.value)} label={longDate(data[active]!.date)} />}
    </div>
  )
}

export function AreaChart({ data, format, ticks: ticksFor = niceTicks, axisFormat = format, label, height = 168 }: { data: Point[]; format: (n: number) => string; ticks?: (max: number, count?: number) => number[]; axisFormat?: (n: number) => string; label: string; height?: number }) {
  const [ref, width] = useWidth<HTMLDivElement>()
  const { active, setActive, onKeyDown } = useHover(data.length)
  const descId = useId()
  const max = Math.max(0, ...data.map((d) => d.value))
  const ticks = ticksFor(max, 3)
  const top = ticks[ticks.length - 1]!
  const plotW = Math.max(0, width - PAD.left - PAD.right)
  const base = height - PAD.bottom
  const x = (i: number) => PAD.left + (data.length > 1 ? (plotW * i) / (data.length - 1) : plotW / 2)
  const y = (v: number) => base - (v / top) * (base - PAD.top)
  const line = data.map((d, i) => `${i ? 'L' : 'M'}${x(i).toFixed(1)},${y(d.value).toFixed(1)}`).join('')
  const area = data.length ? `${line}L${x(data.length - 1).toFixed(1)},${base}L${x(0).toFixed(1)},${base}Z` : ''
  const last = data.length - 1

  const pick = (e: ReactPointerEvent<SVGSVGElement>) => {
    const r = e.currentTarget.getBoundingClientRect()
    const rel = (e.clientX - r.left - PAD.left) / (plotW || 1)
    setActive(Math.max(0, Math.min(last, Math.round(rel * last))))
  }

  return (
    <div className="viz" ref={ref}>
      {width > 0 && data.length > 0 && (
        <svg
          width={width}
          height={height}
          role="img"
          aria-label={label}
          aria-describedby={descId}
          tabIndex={0}
          onPointerMove={pick}
          onPointerLeave={() => setActive(null)}
          onKeyDown={onKeyDown}
          onBlur={() => setActive(null)}
        >
          <Grid ticks={ticks} y={y} width={width} format={axisFormat} />
          <path className="viz-area" d={area} />
          <path className="viz-line" d={line} />
          {active !== null && <line className="viz-cross" x1={x(active)} x2={x(active)} y1={PAD.top} y2={base} />}
          {active !== null && <circle className="viz-dot" cx={x(active)} cy={y(data[active]!.value)} r={4} />}
          {active === null && <circle className="viz-dot" cx={x(last)} cy={y(data[last]!.value)} r={4} />}
          <XLabels data={data} x={x} width={width} height={height} />
        </svg>
      )}
      <p id={descId} className="sr-only">
        Use the left and right arrow keys to read each day.
      </p>
      {active !== null && data[active] && <Tooltip x={x(active)} width={width} value={format(data[active]!.value)} label={longDate(data[active]!.date)} />}
    </div>
  )
}

/** Card with a title, a headline figure and a chart ⇄ table toggle (the table is the accessible twin). */
export function ChartCard({
  title,
  headline,
  note,
  data,
  format,
  valueLabel,
  dim,
  children,
}: {
  title: string
  headline?: ReactNode
  note?: ReactNode
  data: Point[]
  format: (n: number) => string
  valueLabel: string
  dim?: boolean
  children: ReactNode
}) {
  const [table, setTable] = useState(false)
  return (
    <figure className={`viz-card ${dim ? 'is-stale' : ''}`}>
      <figcaption className="viz-head">
        <div>
          <span className="viz-title">{title}</span>
          {headline !== undefined && <span className="viz-headline">{headline}</span>}
          {note && <span className="viz-note">{note}</span>}
        </div>
        <button type="button" className="link-btn viz-toggle" onClick={() => setTable((t) => !t)} aria-pressed={table}>
          {table ? 'Chart' : 'Table'}
        </button>
      </figcaption>
      {table ? (
        <div className="viz-table table-wrap">
          <table className="table">
            <thead>
              <tr>
                <th scope="col">Date</th>
                <th scope="col" className="num">
                  {valueLabel}
                </th>
              </tr>
            </thead>
            <tbody>
              {[...data].reverse().map((d) => (
                <tr key={d.date}>
                  <td>{longDate(d.date)}</td>
                  <td className="num">{format(d.value)}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      ) : (
        children
      )}
    </figure>
  )
}
