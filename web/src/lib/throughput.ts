// Upload speed and time left for the tray, from its running byte count
// sampled about once a second. Pure, so it's tested without timers.

import { formatBytes } from './format'

/** Seconds of speed history the tray charts. */
export const HISTORY_SECONDS = 60

export interface Throughput {
  /** Bytes per second over each sample interval, oldest first. */
  readonly history: readonly number[]
  /** Smoothed current speed, bytes per second. */
  readonly rate: number
  readonly lastLoaded: number
  /** When the last sample was taken (ms); 0 before the first. */
  readonly lastAt: number
}

export const noThroughput: Throughput = { history: [], rate: 0, lastLoaded: 0, lastAt: 0 }

/** Folds in a sample: `loaded` bytes sent so far, at `at` (ms). A drop (a
 *  file canceled or started again) counts as no progress, not negative. */
export function sample(prev: Throughput, loaded: number, at: number): Throughput {
  if (prev.lastAt === 0) return { ...prev, lastLoaded: loaded, lastAt: at }
  const dt = (at - prev.lastAt) / 1000
  if (dt <= 0) return prev
  const bps = Math.max(0, loaded - prev.lastLoaded) / dt
  const history = [...prev.history, bps].slice(-HISTORY_SECONDS)
  // Exponential average over ~5 s: steady enough for a time-left guess,
  // quick enough to follow a change of network.
  const rate = prev.history.length === 0 ? bps : prev.rate + (1 - Math.exp(-dt / 5)) * (bps - prev.rate)
  return { history, rate, lastLoaded: loaded, lastAt: at }
}

/** Seconds left at the current speed, or null when there's no fair guess:
 *  under 3 s of history, or nothing sent for the last 5 s. */
export function secondsLeft(t: Throughput, remaining: number): number | null {
  if (remaining <= 0 || t.history.length < 3 || t.rate <= 0) return null
  if (t.history.length >= 5 && t.history.slice(-5).every((b) => b === 0)) return null
  return remaining / t.rate
}

/** "About 3 min left", rounded coarsely so it doesn't jitter each second. */
export function formatEta(seconds: number | null): string | null {
  if (seconds === null || !Number.isFinite(seconds)) return null
  if (seconds < 10) return 'A few seconds left'
  if (seconds < 60) return `About ${Math.ceil(seconds / 10) * 10} s left`
  const min = Math.round(seconds / 60)
  if (min < 60) return `About ${min} min left`
  const h = Math.floor(min / 60)
  if (h >= 48) return `About ${Math.round(h / 24)} days left`
  const m = min % 60
  return m === 0 ? `About ${h} h left` : `About ${h} h ${m} min left`
}

export function formatRate(bytesPerSecond: number): string {
  return `${formatBytes(Math.round(bytesPerSecond))}/s`
}
