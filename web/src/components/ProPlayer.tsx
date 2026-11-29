import { useEffect, useRef, useState } from 'react'
import { Playback, UnplayableError, type PlaybackState } from '../lib/playback'
import { BACKDROPS, BACKDROP_LABEL, signedFetch, type Backdrop } from '../lib/video'
import { VideoControls, type ShotPreview, type LoopSection, type ReviewExtras } from './VideoControls'

export interface ProPlayerProps extends ReviewExtras {
  name: string
  /** Same-origin URL of the file (redirects to the signed object URL). */
  src: string
  /** The signed object URL, fetched again when it runs out. */
  resolveSrc?: (signal?: AbortSignal) => Promise<string>
  poster?: string | null
  start?: number | null
  shots?: ShotPreview[]
  large?: boolean
  /** Couldn't play here (no decoder for the codec, unreadable file). */
  onFail: (reason: string) => void
}

/**
 * The drive's own video player, for what the browser's <video> can't show:
 * ProRes (decoded in the page, with its alpha channel over a checkerboard),
 * and anything else <video> refused that WebCodecs can decode. It reads the
 * file in ranges, so a long master starts quickly and isn't downloaded whole.
 */
export default function ProPlayer({ name, src, resolveSrc, poster, shots, start, large = false, onFail, cameraPath, momentUrl }: ProPlayerProps) {
  const canvas = useRef<HTMLCanvasElement>(null)
  const player = useRef<Playback | null>(null)
  // The details pane loads the player when asked; the big preview straight away.
  const [armed, setArmed] = useState(large)
  const [s, setS] = useState<PlaybackState | null>(null)
  const [backdrop, setBackdrop] = useState<Backdrop>('checker')
  const [section, setSection] = useState<LoopSection | null>(null)
  const [loop, setLoop] = useState(false)
  const failRef = useRef(onFail)
  failRef.current = onFail

  useEffect(() => {
    if (!armed || !canvas.current) return
    const p = new Playback(canvas.current, setS)
    player.current = p
    const fetchFn = resolveSrc ? signedFetch(() => resolveSrc()) : fetch.bind(window)
    p.open(src, fetchFn, start ?? 0)
      .then(() => {
        if (!large) void p.play()
      })
      .catch((err: unknown) => {
        if (player.current !== p) return
        failRef.current(err instanceof UnplayableError ? err.message : 'This video couldn’t be read')
      })
    return () => {
      player.current = null
      p.dispose()
    }
    // A new file is a new player (the parent keys it by file).
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [armed])

  const ready = !!s?.ready
  const p = player.current
  const toggle = () => {
    if (!armed) return setArmed(true)
    if (!p || !ready) return
    if (s?.playing) p.pause()
    else void p.play()
  }
  return (
    <VideoControls cameraPath={cameraPath} momentUrl={momentUrl} section={section} onSection={range => {
      if (p) p.loopSection = range
      setSection(range)
    }} shots={shots} name={name} large={large} ready={ready} playing={!!s?.playing}
      waiting={armed && (!ready || !!s?.waiting)} time={s?.time ?? 0} duration={s?.duration ?? 0}
      width={s?.width} height={s?.height} fps={s?.fps} hasAudio={!!s?.hasAudio}
      muted={!!s?.muted} volume={s?.volume ?? 1} onVolume={(v, m) => p?.setVolume(v, m)}
      onToggle={toggle} onSeek={t => void p?.seek(t)} onStep={dir => void p?.step(dir)}
      loop={loop} onLoop={() => { if (p) { p.loop = !loop; setLoop(!loop) } }}
      tools={s?.transparent && (
        <button type="button" className={`review-background is-${backdrop}`}
          aria-label={`Alpha background: ${BACKDROP_LABEL[backdrop]}`} title={`Alpha background: ${BACKDROP_LABEL[backdrop]}`}
          onClick={() => setBackdrop(BACKDROPS[(BACKDROPS.indexOf(backdrop) + 1) % BACKDROPS.length])} />
      )}>
      <canvas ref={canvas} className={s?.transparent ? `is-${backdrop}` : undefined}
        style={{ visibility: ready ? 'visible' : 'hidden' }} />
      {!ready && poster && <img src={poster} alt="" />}
    </VideoControls>
  )
}
