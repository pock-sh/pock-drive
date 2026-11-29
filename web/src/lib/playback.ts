// Plays a video into a canvas with Mediabunny: frames decoded in the page
// (ProRes through the TurboRes WebAssembly decoder, everything else through
// the browser's WebCodecs), read from the file in ranges, so nothing is
// converted or downloaded whole. Loaded only with the player (ProPlayer).
//
// Follows Mediabunny's media-player example: a clock (the audio context's,
// when there is sound), a frame iterator that keeps the next frame ready, and
// audio buffers scheduled a second ahead. Added here: waiting for frames when
// the network or the decoder falls behind (the clock stops instead of
// skipping), frame stepping, and the alpha channel kept for transparent
// ProRes 4444.

import { ALL_FORMATS, AudioBufferSink, CanvasSink, Input, UrlSource, type InputVideoTrack, type WrappedAudioBuffer, type WrappedCanvas } from 'mediabunny'
import { registerProresDecoder } from '@mediabunny/prores'

let registered = false
function register() {
  if (registered) return
  registerProresDecoder()
  registered = true
}

export interface PlaybackState {
  ready: boolean
  playing: boolean
  /** Playing, but the next frame isn't decoded yet. */
  waiting: boolean
  time: number
  duration: number
  fps: number
  width: number
  height: number
  transparent: boolean
  hasAudio: boolean
  volume: number
  muted: boolean
}

export class UnplayableError extends Error {
  constructor(message: string) {
    super(message)
    this.name = 'UnplayableError'
  }
}

// How far the clock may run past the last frame shown before it stops to wait.
const STALL_SECONDS = 0.25
// Bigger reads than Mediabunny's defaults: a ProRes master is ~100 Mbit/s.
const CACHE_BYTES = 256 * 1024 * 1024
const PARALLEL_REQUESTS = 4

export class Playback {
  loop = false
  loopSection: { start: number; end: number } | null = null
  private input: Input | null = null
  private videoSink: CanvasSink | null = null
  private audioSink: AudioBufferSink | null = null
  private audio: AudioContext | null = null
  private gain: GainNode | null = null
  private frames: AsyncGenerator<WrappedCanvas, void, unknown> | null = null
  private sounds: AsyncGenerator<WrappedAudioBuffer, void, unknown> | null = null
  private queued = new Set<AudioBufferSourceNode>()
  private next: WrappedCanvas | null = null
  private shown: { timestamp: number; duration: number } | null = null
  private ctx: CanvasRenderingContext2D
  private first = 0
  // The clock: media time `at` when it started, at clock reading `startedAt`.
  private at = 0
  private startedAt = 0
  private epoch = 0
  private raf = 0
  private timer = 0
  private disposed = false
  private resume = false
  private steps: Promise<void> = Promise.resolve()
  state: PlaybackState = {
    ready: false, playing: false, waiting: false, time: 0, duration: 0, fps: 0,
    width: 0, height: 0, transparent: false, hasAudio: false, volume: 1, muted: false,
  }

  constructor(
    private canvas: HTMLCanvasElement,
    private onChange: (s: PlaybackState) => void,
  ) {
    const ctx = canvas.getContext('2d')
    if (!ctx) throw new UnplayableError('No canvas')
    this.ctx = ctx
  }

  async open(url: string, fetchFn: typeof fetch, start = 0) {
    register()
    this.input = new Input({
      source: new UrlSource(url, { fetchFn, maxCacheSize: CACHE_BYTES, parallelism: PARALLEL_REQUESTS }),
      formats: ALL_FORMATS,
    })
    const video = await this.input.getPrimaryVideoTrack()
    if (!video) throw new UnplayableError('No video in this file')
    if (!(await video.canDecode())) throw new UnplayableError(`This browser can’t decode ${(await video.getCodec()) ?? 'this video'}`)
    let audio = await this.input.getPrimaryAudioTrack()
    if (audio && !(await audio.canDecode())) audio = null // the picture without the sound
    const tracks = audio ? [video, audio] : [video]
    this.first = Math.max(0, await this.input.getFirstTimestamp(tracks))
    const duration = (await this.input.getDurationFromMetadata(tracks)) ?? (await this.input.computeDuration(tracks))
    const transparent = await video.canBeTransparent()
    this.videoSink = new CanvasSink(video, { poolSize: 3, fit: 'contain', alpha: transparent })
    if (audio) {
      this.audio = new AudioContext({ sampleRate: await audio.getSampleRate() })
      this.gain = this.audio.createGain()
      this.gain.connect(this.audio.destination)
      this.audioSink = new AudioBufferSink(audio)
    }
    this.canvas.width = await video.getDisplayWidth()
    this.canvas.height = await video.getDisplayHeight()
    this.at = clamp(start, this.first, duration)
    this.set({
      duration, fps: await frameRate(video), width: this.canvas.width, height: this.canvas.height,
      transparent, hasAudio: !!audio, time: this.at,
    })
    await this.restartFrames()
    if (this.disposed) return
    this.set({ ready: true })
    const tick = () => {
      this.render()
      this.raf = requestAnimationFrame(tick)
    }
    this.raf = requestAnimationFrame(tick)
    // Keeps time moving while the tab is hidden (no animation frames then).
    this.timer = window.setInterval(() => this.render(), 500)
  }

  private now() {
    return this.audio ? this.audio.currentTime : performance.now() / 1000
  }

  private time() {
    const s = this.state
    if (!s.playing || s.waiting) return this.at
    return Math.min(s.duration, this.at + this.now() - this.startedAt)
  }

  private set(patch: Partial<PlaybackState>) {
    this.state = { ...this.state, ...patch }
    this.onChange(this.state)
  }

  private draw(f: WrappedCanvas) {
    this.ctx.clearRect(0, 0, this.canvas.width, this.canvas.height)
    this.ctx.drawImage(f.canvas, 0, 0)
    this.shown = { timestamp: f.timestamp, duration: f.duration }
  }

  /** A new frame iterator from the clock's time, drawing its first frame. */
  private async restartFrames(): Promise<number> {
    const epoch = ++this.epoch
    void this.frames?.return()
    this.next = null
    const frames = this.videoSink!.canvases(this.at)
    this.frames = frames
    const first = (await frames.next()).value ?? null
    if (epoch !== this.epoch) return epoch
    if (first) this.draw(first)
    void this.fetchNext(epoch)
    return epoch
  }

  /** Decodes up to the first frame still in the future (drawing late ones as they pass). */
  private async fetchNext(epoch: number) {
    const frames = this.frames
    while (frames && epoch === this.epoch) {
      const f = (await frames.next()).value ?? null
      if (!f || epoch !== this.epoch) return
      if (this.state.waiting) {
        // The frame we stopped for: carry on from it.
        this.draw(f)
        this.at = f.timestamp
        this.resumeClock()
        continue
      }
      if (f.timestamp <= this.time()) {
        this.draw(f)
        continue
      }
      this.next = f
      return
    }
  }

  private render() {
    const s = this.state
    if (!s.ready || this.disposed) return
    const t = this.time()
    if (s.playing && !s.waiting) {
      const start = Math.max(this.first, this.loopSection?.start ?? this.first)
      if (this.loop && (t >= (this.loopSection?.end ?? s.duration) || t < start)) {
        void this.seek(start)
        return
      }
      if (t >= s.duration) {
        this.stopClock()
        this.at = s.duration
        this.set({ playing: false, time: s.duration })
        return
      }
      if (this.next && this.next.timestamp <= t) {
        this.draw(this.next)
        this.next = null
        void this.fetchNext(this.epoch)
      } else if (!this.next && this.shown && t > this.shown.timestamp + this.shown.duration + STALL_SECONDS) {
        // Behind: stop the clock at the last frame shown until the next one comes.
        this.stopClock()
        this.at = this.shown.timestamp + this.shown.duration
        this.set({ waiting: true, time: this.at })
        return
      }
    }
    if (Math.abs(t - s.time) >= 1 / 60) this.set({ time: t })
  }

  private startAudio() {
    if (!this.audioSink || !this.audio || !this.gain) return
    const audio = this.audio
    const gain = this.gain
    const epoch = this.epoch
    const sounds = this.audioSink.buffers(this.at)
    this.sounds = sounds
    const startedAt = this.startedAt
    const from = this.at
    void (async () => {
      for await (const { buffer, timestamp } of sounds) {
        if (epoch !== this.epoch || sounds !== this.sounds) return
        const node = audio.createBufferSource()
        node.buffer = buffer
        node.connect(gain)
        const when = Math.round((startedAt + timestamp - from) * audio.sampleRate) / audio.sampleRate
        if (when >= audio.currentTime) node.start(when)
        else node.start(audio.currentTime, audio.currentTime - when)
        this.queued.add(node)
        node.onended = () => this.queued.delete(node)
        // Stay about a second ahead of the clock.
        while (timestamp - this.time() >= 1 && epoch === this.epoch && sounds === this.sounds) await sleep(100)
      }
    })().catch(() => {})
  }

  private stopAudio() {
    void this.sounds?.return()
    this.sounds = null
    for (const n of this.queued) n.stop()
    this.queued.clear()
  }

  private resumeClock() {
    this.startedAt = this.now()
    this.set({ waiting: false, time: this.at })
    this.startAudio()
  }

  private stopClock() {
    this.at = this.time()
    this.stopAudio()
  }

  async play() {
    const s = this.state
    if (!s.ready || s.playing) return
    if (this.audio?.state === 'suspended') await this.audio.resume()
    if (this.time() >= s.duration - 1e-3) {
      this.at = this.first
      await this.restartFrames()
    } else if (!this.frames) {
      await this.restartFrames()
    }
    this.startedAt = this.now()
    this.set({ playing: true, waiting: false })
    this.startAudio()
  }

  pause() {
    this.resume = false
    if (!this.state.playing) return
    this.stopClock()
    this.set({ playing: false, waiting: false, time: this.at })
  }

  async seek(t: number) {
    if (!this.state.ready) return
    if (this.state.playing) {
      this.stopClock()
      // Seeks while scrubbing overlap: the last one to land plays on.
      this.resume = true
    }
    this.at = clamp(t, this.first, this.state.duration)
    this.set({ playing: false, waiting: false, time: this.at })
    const epoch = await this.restartFrames()
    if (epoch === this.epoch && this.resume && !this.disposed) {
      this.resume = false
      await this.play()
    }
  }

  /** One frame forward or back (pausing first). Held-down keys queue up. */
  step(dir: 1 | -1): Promise<void> {
    this.steps = this.steps.then(() => this.stepOnce(dir)).catch(() => {})
    return this.steps
  }

  private async stepOnce(dir: 1 | -1) {
    if (!this.state.ready || !this.videoSink || this.disposed) return
    this.pause()
    const cur = this.shown ?? { timestamp: this.at, duration: this.state.fps > 0 ? 1 / this.state.fps : 1 / 30 }
    // getCanvas answers the frame starting at or before t: aim inside the neighbour.
    const t = dir > 0 ? cur.timestamp + cur.duration + 1e-4 : cur.timestamp - 1e-4
    if (t < this.first || t >= this.state.duration) return
    const epoch = ++this.epoch
    void this.frames?.return()
    this.frames = null
    this.next = null
    const f = await this.videoSink.getCanvas(t)
    if (!f || epoch !== this.epoch) return
    this.draw(f)
    this.at = f.timestamp
    this.set({ time: this.at })
    // Playing on from here starts a fresh iterator (play() makes it): not
    // made now, as it decodes ahead and stepping would pay for that each time.
  }

  setVolume(volume: number, muted: boolean) {
    if (this.gain) this.gain.gain.value = muted ? 0 : volume * volume
    this.set({ volume, muted })
  }

  dispose() {
    this.disposed = true
    this.epoch++
    cancelAnimationFrame(this.raf)
    clearInterval(this.timer)
    this.stopAudio()
    void this.frames?.return()
    void this.audio?.close().catch(() => {})
    this.input?.dispose()
  }
}

async function frameRate(video: InputVideoTrack): Promise<number> {
  try {
    const stats = await video.computePacketStats(60)
    return stats.averagePacketRate
  } catch {
    return 0
  }
}

function clamp(t: number, lo: number, hi: number) {
  return Math.min(Math.max(t, lo), Math.max(lo, hi))
}

function sleep(ms: number) {
  return new Promise((r) => setTimeout(r, ms))
}
