import { useEffect, useLayoutEffect, useRef, useState, type PointerEvent as ReactPointerEvent } from 'react'
import { Icon } from '../../components/Icon'
import { PreviewLoading } from '../common'
import type { MediaSource } from '../source'

export /** Fit to the stage, or 1:1 with drag-to-pan. Click toggles at the clicked point. */
function ZoomableImage({ source: s, onFail }: { source: MediaSource; onFail: () => void }) {
  const box = useRef<HTMLDivElement>(null)
  const [loaded, setLoaded] = useState(false)
  const [natural, setNatural] = useState<{ w: number; h: number } | null>(null)
  const [actual, setActual] = useState(false)
  const focusPoint = useRef<{ fx: number; fy: number } | null>(null)
  const drag = useRef<{ x: number; y: number; left: number; top: number; moved: boolean } | null>(null)
  const [canZoom, setCanZoom] = useState(false)

  useEffect(() => {
    const b = box.current
    if (!b || !natural) return
    const measure = () => setCanZoom(natural.w > b.clientWidth + 1 || natural.h > b.clientHeight + 1)
    measure()
    const ro = new ResizeObserver(measure)
    ro.observe(b)
    return () => ro.disconnect()
  }, [natural])

  // After switching to 1:1, scroll so the clicked point stays under the pointer's spot (centred).
  useLayoutEffect(() => {
    const b = box.current
    if (!b || !actual || !natural) return
    const p = focusPoint.current ?? { fx: 0.5, fy: 0.5 }
    b.scrollLeft = p.fx * natural.w - b.clientWidth / 2
    b.scrollTop = p.fy * natural.h - b.clientHeight / 2
    focusPoint.current = null
  }, [actual, natural])

  const zoomAt = (clientX: number, clientY: number, img: HTMLImageElement) => {
    const r = img.getBoundingClientRect()
    focusPoint.current = { fx: (clientX - r.left) / r.width, fy: (clientY - r.top) / r.height }
    setActual(true)
  }

  const onPointerDown = (e: ReactPointerEvent<HTMLDivElement>) => {
    if (!actual || e.button !== 0) return
    const b = box.current!
    drag.current = { x: e.clientX, y: e.clientY, left: b.scrollLeft, top: b.scrollTop, moved: false }
    b.setPointerCapture(e.pointerId)
  }
  const onPointerMove = (e: ReactPointerEvent<HTMLDivElement>) => {
    const d = drag.current
    if (!d) return
    const dx = e.clientX - d.x
    const dy = e.clientY - d.y
    if (Math.abs(dx) + Math.abs(dy) > 3) d.moved = true
    box.current!.scrollLeft = d.left - dx
    box.current!.scrollTop = d.top - dy
  }
  const onPointerUp = () => {
    const d = drag.current
    drag.current = null
    if (d && !d.moved) setActual(false)
  }

  return (
    <div className={`preview preview-image is-large ${actual ? 'is-actual' : ''} ${canZoom ? 'can-zoom' : ''}`}>
      <div ref={box} className="zoom-box" onPointerDown={onPointerDown} onPointerMove={onPointerMove} onPointerUp={onPointerUp} onPointerCancel={() => (drag.current = null)}>
        {!loaded && <PreviewLoading />}
        <img
          src={s.src}
          alt={s.name}
          draggable={false}
          onLoad={(e) => {
            setLoaded(true)
            setNatural({ w: e.currentTarget.naturalWidth, h: e.currentTarget.naturalHeight })
          }}
          onError={onFail}
          onClick={(e) => {
            if (!actual && canZoom) zoomAt(e.clientX, e.clientY, e.currentTarget)
          }}
          style={loaded ? undefined : { opacity: 0 }}
        />
      </div>
      {loaded && canZoom && (
        <div className="zoom-bar">
          <button type="button" className="btn btn-secondary btn-s" onClick={() => setActual((a) => !a)} aria-pressed={actual}>
            <Icon name={actual ? 'minimize' : 'maximize'} size={15} />
            <span>{actual ? 'Fit to window' : 'Actual size'}</span>
          </button>
          {natural && (
            <span className="zoom-dims">
              {natural.w} × {natural.h}
            </span>
          )}
        </div>
      )}
    </div>
  )
}
