import { useEffect, useRef, useState, type CSSProperties, type KeyboardEvent, type ReactNode } from 'react'
import { formatDuration } from '../lib/format'
import { parseReviewTime, timecode } from '../lib/video'
import { copyText } from '../lib/keys'
import type { CameraPath } from '../lib/minimap'
import { VideoMinimap } from './VideoMinimap'
import { Icon } from './Icon'
import { IconButton, Spinner } from './ui'
import './video-controls.css'

export interface ShotPreview { time: number; src: string }

export interface LoopSection { start: number; end: number }
export interface ReviewExtras {
  cameraPath?: CameraPath | null
  momentUrl?: (seconds: number) => string
}

interface Props extends ReviewExtras {
  section?: LoopSection | null
  onSection?: (range: LoopSection | null) => void
  shots?: ShotPreview[]
  name: string
  large: boolean
  children: ReactNode
  tools?: ReactNode
  ready: boolean
  playing: boolean
  waiting: boolean
  time: number
  readTime?: () => number
  duration: number
  width?: number
  height?: number
  fps?: number
  buffered?: number
  hasAudio: boolean
  muted: boolean
  volume: number
  loop: boolean
  onLoop: () => void
  onToggle: () => void
  onSeek: (seconds: number) => void
  onStep?: (direction: -1 | 1) => void
  onVolume: (level: number, muted: boolean) => void
  onNativeFullscreen?: () => void
}

export function VideoControls(p: Props) {
  const root = useRef<HTMLDivElement>(null)
  const playingBeforeClick = useRef(false)
  const [editLoop, setEditLoop] = useState(false)
  const [mapOpen, setMapOpen] = useState(false)
  const [copyNotice, setCopyNotice] = useState('')
  useEffect(() => {
    if (!copyNotice) return
    const id = window.setTimeout(() => setCopyNotice(''), 2500)
    return () => window.clearTimeout(id)
  }, [copyNotice])
  const clockButton = useRef<HTMLButtonElement>(null)
  const restoreClockFocus = useRef(false)
  const [jump, setJump] = useState<string | null>(null)
  useEffect(() => {
    if (jump === null && restoreClockFocus.current) {
      clockButton.current?.focus()
      restoreClockFocus.current = false
    }
  }, [jump])
  const closeJump = () => { restoreClockFocus.current = true; setJump(null) }
  const [hasPlayed, setHasPlayed] = useState(false)
  useEffect(() => { if (p.playing) setHasPlayed(true) }, [p.playing])
  const [hover, setHover] = useState<number | null>(null)
  const duration = Number.isFinite(p.duration) ? p.duration : 0
  const position = Math.min(duration, Math.max(0, p.time))
  const seek = (time: number) => { if (p.ready && duration) p.onSeek(Math.max(0, Math.min(duration, time))) }
  const fullscreen = () => {
    if (document.fullscreenElement) void document.exitFullscreen().catch(() => {})
    else if (root.current?.requestFullscreen) void root.current.requestFullscreen().catch(() => p.onNativeFullscreen?.())
    else p.onNativeFullscreen?.()
  }
  function mark(which: 'in' | 'out') {
    const at = p.readTime?.() ?? position
    if (!p.ready || !p.onSection || (which === 'in' ? at >= duration : at <= 0)) return
    const start = p.section?.start ?? 0, end = p.section?.end ?? duration
    const range = which === 'in' ? { start: at, end: end > at ? end : duration }
      : { start: start < at ? start : 0, end: at }
    p.onSection(range)
    if (!p.loop) p.onLoop()
    setEditLoop(true)
  }
  function keydown(e: KeyboardEvent) {
    if (e.target instanceof HTMLSelectElement || e.target instanceof HTMLInputElement) {
      e.stopPropagation()
      return
    }
    if (e.altKey || e.metaKey || e.ctrlKey) return
    if (e.key === ' ' && (e.target as HTMLElement).closest('button')) return
    switch (e.key.toLowerCase()) {
      case ' ': case 'k': p.onToggle(); break
      case 'arrowleft': case 'arrowright': {
        const dir = e.key === 'ArrowRight' ? 1 : -1
        if (p.onStep && !e.shiftKey) p.onStep(dir)
        else seek(position + dir * (e.shiftKey ? 1 : 5))
        break
      }
      case 'i': mark('in'); break
      case 'o': mark('out'); break
      case 'g': if (duration) setJump(formatDuration(position)); break
      case 'home': seek(0); break
      case 'end': seek(duration); break
      case 'm': if (p.hasAudio) p.onVolume(p.volume || 1, !p.muted && p.volume > 0); break
      case 'l': if (p.ready) p.onLoop(); break
      case 'f': fullscreen(); break
      default: return
    }
    e.preventDefault()
    e.stopPropagation()
  }
  const toggleLabel = p.playing ? 'Pause' : 'Play'
  const pct = (value: number) => duration ? Math.min(100, Math.max(0, value / duration * 100)) : 0
  const shot = hover === null ? undefined : p.shots?.find(frame => frame.time <= hover * duration)
  const resolution = p.width && p.height ? `${p.width} × ${p.height}` : null
  return (
    <div className={`review-player${p.large ? ' is-large' : ''}`} ref={root} tabIndex={0} role="group"
      aria-label={`Video player: ${p.name}`} onKeyDown={keydown}>
      <div className="review-stage" onClick={e => {
        root.current?.focus({ preventScroll: true })
        if (e.detail <= 1) {
          playingBeforeClick.current = p.playing
          p.onToggle()
        }
      }} onDoubleClick={() => {
        if (playingBeforeClick.current !== p.playing) p.onToggle()
        fullscreen()
      }}>
        {p.children}
        {p.cameraPath && mapOpen && <VideoMinimap path={p.cameraPath} time={p.time} />}
        {p.waiting ? <div className="review-stage-indicator"><Spinner size={24} label="Loading video" /></div>
          : !p.playing && !hasPlayed && <div aria-hidden="true" className="review-stage-indicator"><Icon name="play" size={26} /></div>}
      </div>
      <div className="review-deck">
        {editLoop && <div className="review-loop-editor" aria-label="Loop section">
          <button disabled={position >= duration} title="Set loop start at playhead (I)" onClick={() => mark('in')}>Set In <b>{timecode(p.section?.start ?? 0, p.fps ?? 0)}</b></button>
          <button disabled={position <= 0} title="Set loop end at playhead (O)" onClick={() => mark('out')}>Set Out <b>{timecode(p.section?.end ?? duration, p.fps ?? 0)}</b></button>
          {p.section && <button onClick={() => { p.onSection?.(null); if (p.loop) p.onLoop() }}>Clear</button>}
          <IconButton icon="x" label="Hide loop controls" onClick={() => setEditLoop(false)} />
        </div>}
        {copyNotice && <span className="review-copy-notice" role="status">{copyNotice}</span>}
        <div className="review-timeline" style={{ '--played': pct(position) + '%', '--buffered': pct(p.buffered ?? 0) + '%' } as CSSProperties}
          onPointerMove={e => {
            if (!duration || e.pointerType === 'touch') return
            const rect = e.currentTarget.getBoundingClientRect()
            setHover(Math.max(0, Math.min(1, (e.clientX - rect.left) / rect.width)))
          }} onPointerLeave={() => setHover(null)}>
          {p.section && <span aria-hidden="true" className="review-loop-span" style={{left:pct(p.section.start)+'%',width:pct(p.section.end-p.section.start)+'%'}}/>}
          <input type="range" min={0} max={duration || 1} step="any" value={position}
            aria-label="Seek video" aria-valuetext={timecode(position, p.fps ?? 0)} disabled={!duration}
            onChange={e => seek(Number(e.target.value))} onKeyDown={e => {
              if (e.key === 'ArrowLeft' || e.key === 'ArrowRight') {
                e.preventDefault()
                e.stopPropagation()
                seek(position + (e.key === 'ArrowRight' ? 1 : -1) * (e.shiftKey ? 1 : 5))
              }
            }} />
          {hover !== null && <span className="review-hover" aria-hidden="true" style={{ left: `clamp(${shot ? 'min(100px, 31%)' : '2em'}, ${hover * 100}%, 100% - ${shot ? 'min(100px, 31%)' : '2em'})` }}>
            {shot && <img key={shot.src} src={shot.src} alt="" onError={e => { e.currentTarget.hidden = true }} />}
            {timecode(hover * duration, p.fps ?? 0)}
          </span>}
        </div>
        <div className="review-row">
          <IconButton className="review-play" icon={p.playing ? 'pause' : 'play'} label={toggleLabel + ' (K)'} onClick={p.onToggle} />
          {p.onStep && <div className="review-step">
            <IconButton icon="frame-back" label="Previous frame (←)" disabled={!p.ready} onClick={() => p.onStep?.(-1)} />
            <IconButton icon="frame-forward" label="Next frame (→)" disabled={!p.ready} onClick={() => p.onStep?.(1)} />
          </div>}
          {jump === null ? <button type="button" className="review-time" ref={clockButton} disabled={!duration}
            aria-label={`Go to time (G), current position ${timecode(position, p.fps ?? 0)}`}
            title="Go to time (G)" onClick={() => setJump(formatDuration(position))}>
            {timecode(position, p.fps ?? 0)} <span>/ {duration ? formatDuration(duration) : '–:––'}</span>
          </button> : <form className="review-jump" onSubmit={e => {
            e.preventDefault()
            const seconds = parseReviewTime(jump)
            if (seconds !== null) { seek(seconds); closeJump() }
          }}>
            <input autoFocus type="text" aria-label="Go to time in seconds or hours:minutes:seconds" value={jump}
              aria-invalid={parseReviewTime(jump) === null} onFocus={e => e.target.select()} onBlur={() => setJump(null)}
              onChange={e => setJump(e.target.value)} onKeyDown={e => {
                if (e.key === 'Escape') { e.preventDefault(); e.stopPropagation(); closeJump() }
              }} />
          </form>}
          <div className="review-spacer" />
          {resolution && <span className="review-resolution">{resolution}{p.fps ? ` · ${Number(p.fps.toFixed(2))} fps` : ''}</span>}
          {p.hasAudio && <div className="review-audio">
            <IconButton icon={p.muted || !p.volume ? 'muted' : 'volume'} label={p.muted || !p.volume ? 'Unmute (M)' : 'Mute (M)'}
              onClick={() => p.onVolume(p.volume || 1, !p.muted && p.volume > 0)} />
            <input type="range" aria-label="Volume" min={0} max={1} step={0.05} value={p.muted ? 0 : p.volume}
              onChange={e => p.onVolume(Number(e.target.value), false)} />
          </div>}
          {p.tools}
          {p.cameraPath && <IconButton icon="map" label="Camera minimap" pressed={mapOpen} onClick={() => setMapOpen(!mapOpen)} />}
          {p.momentUrl && <IconButton icon="link" label="Copy link to this moment" disabled={!p.ready} onClick={async () => {
            const ok = await copyText(p.momentUrl!(p.readTime?.() ?? position))
            setCopyNotice(ok ? 'Moment link copied' : 'Couldn’t copy the link')
          }} />}
          {p.onSection && <IconButton icon="section" label="Set loop section (I / O)" pressed={editLoop} disabled={!p.ready} onClick={() => setEditLoop(!editLoop)} />}
          <IconButton icon="repeat" label="Loop video (L)" pressed={p.loop} disabled={!p.ready} onClick={p.onLoop} />
          {(document.fullscreenEnabled || p.onNativeFullscreen) && <IconButton icon="maximize" label="Full screen (F)" onClick={fullscreen} />}
        </div>
      </div>
    </div>
  )
}
