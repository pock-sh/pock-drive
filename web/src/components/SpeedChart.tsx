import { useState } from 'react'
import { formatRate, HISTORY_SECONDS } from '../lib/throughput'

const W = 120
const H = 24

/** The upload speed so far (up to the last minute), newest at the right.
 *  Hovering reads off the speed at that second. */
export function SpeedChart({ history, current }: { history: readonly number[]; current: number }) {
  const [hover, setHover] = useState<number | null>(null)
  const peak = Math.max(...history, 1)
  // Fills the width from the start, settling at a minute's span.
  const step = W / Math.min(Math.max(history.length - 1, 1), HISTORY_SECONDS - 1)
  const x0 = W - (history.length - 1) * step
  const pts = history.map((b, i) => [x0 + i * step, H - 1 - (b / peak) * (H - 4)] as const)
  const line = pts.map(([x, y], i) => `${i ? 'L' : 'M'}${x.toFixed(1)},${y.toFixed(1)}`).join('')
  const area = pts.length > 1 ? `${line}L${W},${H}L${x0.toFixed(1)},${H}Z` : ''
  const at = hover !== null ? pts[hover] : undefined

  const onMove = (e: React.PointerEvent<SVGSVGElement>) => {
    const r = e.currentTarget.getBoundingClientRect()
    const x = ((e.clientX - r.left) / r.width) * W
    const i = Math.round((x - x0) / step)
    setHover(history.length > 1 && i >= 0 && i < history.length ? i : null)
  }

  const ago = hover !== null ? history.length - 1 - hover : 0
  return (
    <div className="tray-speed">
      <span className="tray-speed-now">
        {hover !== null ? `${formatRate(history[hover]!)} · ${ago === 0 ? 'now' : `${ago} s ago`}` : formatRate(current)}
      </span>
      <svg
        className="tray-speed-chart"
        viewBox={`0 0 ${W} ${H}`}
        preserveAspectRatio="none"
        role="img"
        aria-label={`Upload speed over the last ${history.length} seconds, peaking at ${formatRate(peak)}`}
        onPointerMove={onMove}
        onPointerLeave={() => setHover(null)}
      >
        <line x1={0} x2={W} y1={H - 0.5} y2={H - 0.5} className="tray-speed-base" />
        {area && <path d={area} className="tray-speed-area" />}
        {pts.length > 1 && <path d={line} className="tray-speed-line" />}
        {at && <line x1={at[0]} x2={at[0]} y1={0} y2={H} className="tray-speed-cross" />}
      </svg>
    </div>
  )
}
