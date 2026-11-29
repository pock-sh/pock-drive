import { useEffect, useRef, useState } from 'react'
import { IconButton } from './ui'
import { VideoControls, type ShotPreview, type LoopSection, type ReviewExtras } from './VideoControls'

interface Props extends ReviewExtras {
  name: string
  src: string
  poster?: string | null
  shots?: ShotPreview[]
  large: boolean
  onFail: () => void
}

/** Transport controls read the media element, independent of how its source is delivered. */
export function NativeVideoPlayer({ name, src, poster, shots, large, onFail, cameraPath, momentUrl }: Props) {
  const ref = useRef<HTMLVideoElement>(null)
  const [playing, setPlaying] = useState(false)
  const [waiting, setWaiting] = useState(false)
  const [time, setTime] = useState(0)
  const [duration, setDuration] = useState(0)
  const [size, setSize] = useState([0, 0])
  const [buffered, setBuffered] = useState(0)
  const [volume, setVolume] = useState(1)
  const [muted, setMuted] = useState(false)
  const [speed, setSpeed] = useState(1)
  const [loop, setLoop] = useState(false)
  const [section, setSection] = useState<LoopSection | null>(null)
  useEffect(() => {
    const el = ref.current
    if (!el || !loop || !section || !playing) return
    let raf = 0
    const check = () => {
      if (!el.paused && !el.seeking && (el.currentTime >= section.end || el.currentTime + 0.001 < section.start)) el.currentTime = section.start
    }
    const tick = () => { check(); raf = requestAnimationFrame(tick) }
    tick()
    el.addEventListener('timeupdate', check)
    return () => { cancelAnimationFrame(raf); el.removeEventListener('timeupdate', check) }
  }, [loop, section, playing])
  const [pip, setPip] = useState(false)
  const [tracks, setTracks] = useState<TextTrack[]>([])
  const [caption, setCaption] = useState(-1)
  const [notice, setNotice] = useState('')
  const video = ref.current
  useEffect(() => {
    const el = ref.current
    if (!el) return
    const syncPip = () => setPip(document.pictureInPictureElement === el)
    el.addEventListener('enterpictureinpicture', syncPip)
    el.addEventListener('leavepictureinpicture', syncPip)
    return () => {
      el.removeEventListener('enterpictureinpicture', syncPip)
      el.removeEventListener('leavepictureinpicture', syncPip)
    }
  }, [])
  useEffect(() => {
    const list = ref.current?.textTracks
    if (!list) return
    const sync = () => {
      const captions = Array.from(list).filter(t => t.kind === 'subtitles' || t.kind === 'captions')
      setTracks(captions)
      setCaption(captions.findIndex(t => t.mode === 'showing'))
    }
    sync()
    if (!list.addEventListener) return
    list.addEventListener('addtrack', sync)
    list.addEventListener('removetrack', sync)
    list.addEventListener('change', sync)
    return () => {
      list.removeEventListener('addtrack', sync)
      list.removeEventListener('removetrack', sync)
      list.removeEventListener('change', sync)
    }
  }, [])
  function updateBuffer(el: HTMLVideoElement) {
    for (let i = 0; i < el.buffered.length; i++) {
      if (el.buffered.start(i) <= el.currentTime && el.currentTime <= el.buffered.end(i)) {
        setBuffered(el.buffered.end(i))
        return
      }
    }
    setBuffered(0)
  }
  function toggle() {
    if (!video) return
    if (!video.paused) { video.pause(); return }
    setNotice('')
    void video.play().catch((error: DOMException) => {
      if (error.name === 'NotAllowedError') setNotice('Press Play to resume playback.')
    })
  }
  async function pictureInPicture() {
    if (!video) return
    try {
      if (document.pictureInPictureElement === video) await document.exitPictureInPicture()
      else await video.requestPictureInPicture()
      setNotice('')
    } catch { setNotice('Picture in picture is unavailable in this browser window.') }
  }
  const iosVideo = video as (HTMLVideoElement & { webkitEnterFullscreen?: () => void }) | null
  return <VideoControls cameraPath={cameraPath} momentUrl={momentUrl} section={section} onSection={setSection} shots={shots} name={name} large={large} ready={!!duration} time={time} readTime={() => video?.currentTime ?? time} duration={duration}
    width={size[0]} height={size[1]} buffered={buffered} playing={playing} waiting={waiting}
    hasAudio volume={volume} muted={muted} loop={loop} onToggle={toggle} onLoop={() => setLoop(!loop)}
    onSeek={t => { if (video) video.currentTime = t }}
    onVolume={(v, m) => { if (video) { video.volume = v; video.muted = m } }}
    onNativeFullscreen={iosVideo?.webkitEnterFullscreen ? () => iosVideo.webkitEnterFullscreen?.() : undefined}
    tools={<>
      {tracks.length > 0 && <select aria-label="Captions" title="Captions" value={caption}
        onChange={e => tracks.forEach((track, i) => { track.mode = i === Number(e.target.value) ? 'showing' : 'disabled' })}>
        <option value={-1}>CC off</option>
        {tracks.map((track, i) => <option key={i} value={i}>{track.label || track.language || `Track ${i + 1}`}</option>)}
      </select>}
      <select aria-label="Playback speed" title="Playback speed" value={speed}
        onChange={e => { if (video) video.playbackRate = Number(e.target.value) }}>
        {[0.25, 0.5, 0.75, 1, 1.25, 1.5, 2].map(rate => <option key={rate} value={rate}>{rate}×</option>)}
      </select>
      {document.pictureInPictureEnabled && video?.requestPictureInPicture &&
        <IconButton icon="pip" label={pip ? 'Exit picture in picture' : 'Picture in picture'} pressed={pip} disabled={!duration}
          onClick={() => void pictureInPicture()} />}
    </>}>
    <video ref={ref} src={src} poster={poster ?? undefined} preload="metadata" playsInline loop={loop}
      onError={onFail} onDurationChange={e => setDuration(Number.isFinite(e.currentTarget.duration) ? e.currentTarget.duration : 0)}
      onLoadedMetadata={e => setSize([e.currentTarget.videoWidth, e.currentTarget.videoHeight])}
      onTimeUpdate={e => { setTime(e.currentTarget.currentTime); updateBuffer(e.currentTarget) }}
      onProgress={e => updateBuffer(e.currentTarget)}
      onPlay={() => setPlaying(true)} onPlaying={() => { setPlaying(true); setWaiting(false) }}
      onWaiting={e => setWaiting(!e.currentTarget.paused)} onCanPlay={() => setWaiting(false)}
      onPause={() => { setPlaying(false); setWaiting(false) }} onEnded={() => setPlaying(false)}
      onRateChange={e => setSpeed(e.currentTarget.playbackRate)}
      onVolumeChange={e => { setMuted(e.currentTarget.muted); setVolume(e.currentTarget.volume) }} />
    {notice && <span className="review-notice" role="status">{notice}</span>}
  </VideoControls>
}
