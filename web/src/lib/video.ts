// Which player a video gets, and the small pieces of the in-page one that
// don't need the decoder library (so they load with the app and are tested).

/**
 * Codecs the browser's own <video> can't show, that our player decodes
 * itself (ProRes, through a WebAssembly decoder). Chrome doesn't fail on a
 * ProRes .mov with sound: it plays the sound over a black picture, so these
 * go to our player up front rather than after an error.
 */
const DECODED_IN_PAGE = new Set(['prores'])

export function decodedInPage(codec: unknown): boolean {
  return typeof codec === 'string' && DECODED_IN_PAGE.has(codec.toLowerCase())
}

/** QuickTime and MXF: the containers ProRes comes in, worth waiting on the codec for. */
export function mayHoldProRes(name: string, mime: string): boolean {
  return mime === 'video/quicktime' || mime === 'application/mxf' || /\.(mov|mxf)$/i.test(name)
}

/** Seconds from a "t=83" or "t=83.5" fragment (a passage link), else null. */
export function startSeconds(fragment: string | undefined): number | null {
  const m = /^t=(\d+(?:\.\d+)?)$/.exec(fragment ?? '')
  return m ? Number(m[1]) : null
}

/** Signed object URLs last an hour; fetch a new one well before that. */
const SIGNED_URL_MAX_AGE_MS = 45 * 60_000

/**
 * A fetch for the player's range requests that goes to the file's signed
 * object URL, whatever URL it is asked for, getting a new one when it is old
 * or the bucket refuses it (an expired signature is a 403).
 */
export function signedFetch(resolve: () => Promise<string>, fetchImpl: typeof fetch = fetch, now: () => number = Date.now): typeof fetch {
  let url: Promise<string> | null = null
  let at = 0
  const current = (renew: boolean) => {
    if (renew || !url || now() - at > SIGNED_URL_MAX_AGE_MS) {
      at = now()
      const next = resolve()
      url = next
      next.catch(() => {
        if (url === next) url = null
      })
    }
    return url
  }
  return async (_input, init) => {
    const res = await fetchImpl(await current(false), init)
    if (res.status !== 403) return res
    void res.body?.cancel().catch(() => {})
    return fetchImpl(await current(true), init)
  }
}

/** "0:12.04": minutes, seconds and the frame within the second, for stepping. */
export function timecode(t: number, fps: number): string {
  const s = Math.max(0, t)
  const whole = Math.floor(s + 1e-3)
  const m = Math.floor(whole / 60)
  const h = Math.floor(m / 60)
  const pad = (n: number) => String(n).padStart(2, '0')
  const clock = h > 0 ? `${h}:${pad(m % 60)}:${pad(whole % 60)}` : `${m}:${pad(whole % 60)}`
  if (!(fps > 0)) return clock
  const frame = Math.min(Math.ceil(fps) - 1, Math.max(0, Math.floor((s - whole) * fps + 1e-3)))
  return `${clock}.${pad(frame)}`
}

/** A review time entered as seconds, m:ss or h:mm:ss, optionally with fractional seconds. */
export function parseReviewTime(input: string): number | null {
  const parts = input.trim().split(':')
  if (parts.length > 3 || !parts.every((part, i) =>
    (i === parts.length - 1 ? /^\d+(?:\.\d+)?$/ : /^\d+$/).test(part) && (i === 0 || Number(part) < 60)
  )) return null
  const seconds = parts.reduce((total, part) => total * 60 + Number(part), 0)
  return Number.isFinite(seconds) ? seconds : null
}

export type Backdrop = 'checker' | 'black' | 'white'
export const BACKDROPS: Backdrop[] = ['checker', 'black', 'white']
export const BACKDROP_LABEL: Record<Backdrop, string> = { checker: 'Checkerboard', black: 'Black', white: 'White' }
