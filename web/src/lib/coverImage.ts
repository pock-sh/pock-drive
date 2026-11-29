// Turning any image the browser can show into a small cover: decode (huge
// images without a full-size decode where the browser allows), scale to a
// 1024 px long edge, encode WebP (JPEG where WebP can't be encoded). SVGs are
// rasterised here too: the server only takes small rasters and refuses SVG.
//
// The maths (sizes, SVG geometry, halving steps, quality ladder) is pure and
// tested; the canvas work below it needs a real browser.

export const COVER_MAX_EDGE = 1024
/** The server's limit; encoding steps quality down rather than failing. */
export const COVER_MAX_BYTES = 8 * 1024 * 1024
export const QUALITY_STEPS = [0.85, 0.75, 0.62, 0.5, 0.38] as const

export interface Size {
  width: number
  height: number
}

/** Fit within `max` on the long edge, keeping the aspect. Never upscales. */
export function coverSize(width: number, height: number, max = COVER_MAX_EDGE): Size {
  if (!(width > 0) || !(height > 0)) return { width: 0, height: 0 }
  const scale = Math.min(1, max / Math.max(width, height))
  return { width: Math.max(1, Math.round(width * scale)), height: Math.max(1, Math.round(height * scale)) }
}

/**
 * Intermediate sizes for a big downscale: halve while half is still no smaller
 * than the target, then land on it (each step ≤ 2×). One drawImage across a
 * large ratio looks soft.
 */
export function halvingSteps(from: Size, to: Size): Size[] {
  const out: Size[] = []
  let w = from.width
  let h = from.height
  while (w / 2 >= to.width && h / 2 >= to.height && out.length < 12) {
    w = Math.round(w / 2)
    h = Math.round(h / 2)
    out.push({ width: w, height: h })
  }
  out.push(to)
  return out
}

// --- SVG geometry ------------------------------------------------------------

/** A plain length ("120", "120px", "8.5cm"); percentages and garbage are unknown (null). Units count loosely as px. */
export function parseLength(v: string | null | undefined): number | null {
  if (!v) return null
  const s = v.trim()
  if (!s || s.endsWith('%')) return null
  const n = parseFloat(s)
  return Number.isFinite(n) && n > 0 ? n : null
}

/** "0 0 800 600" or "0,0,800,600" → its size; null when malformed or empty. */
export function parseViewBox(v: string | null | undefined): Size | null {
  if (!v) return null
  const parts = v.trim().split(/[\s,]+/).map(Number)
  if (parts.length !== 4 || parts.some((n) => !Number.isFinite(n))) return null
  const [, , width, height] = parts as [number, number, number, number]
  return width > 0 && height > 0 ? { width, height } : null
}

export interface SvgGeometry {
  /** The size to render at: long edge exactly `max` (vectors scale up fine). */
  render: Size
  /** A viewBox to add when the file has none but states its size, so content scales with the new width/height. */
  addViewBox: string | null
}

/**
 * Aspect from the viewBox, else from width/height, else square. An SVG has no
 * pixels to protect, so it's always drawn at the full cover size.
 */
export function svgGeometry(attrs: { viewBox?: string | null; width?: string | null; height?: string | null }, max = COVER_MAX_EDGE): SvgGeometry {
  const vb = parseViewBox(attrs.viewBox)
  const w = parseLength(attrs.width)
  const h = parseLength(attrs.height)
  const natural = vb ?? (w && h ? { width: w, height: h } : null)
  const aspect = natural ? natural.width / natural.height : 1
  const render = aspect >= 1 ? { width: max, height: Math.max(1, Math.round(max / aspect)) } : { width: Math.max(1, Math.round(max * aspect)), height: max }
  return { render, addViewBox: !vb && w && h ? `0 0 ${w} ${h}` : null }
}

export function isSvg(file: { type: string; name?: string }) {
  return file.type === 'image/svg+xml' || (!file.type && !!file.name && /\.svgz?$/i.test(file.name))
}

/** Image types a browser can draw (so a file can be a cover without the server's thumbnail). */
export function browserRenderable(mime: string) {
  return /^image\/(png|jpe?g|pjpeg|webp|gif|svg\+xml|avif|bmp|x-icon|vnd\.microsoft\.icon|apng)$/i.test(mime)
}

// --- browser work ----------------------------------------------------------

export class CoverImageError extends Error {}

function loadImage(url: string): Promise<HTMLImageElement> {
  return new Promise((resolve, reject) => {
    const img = new Image()
    img.decoding = 'async'
    img.onload = () => resolve(img)
    img.onerror = () => reject(new CoverImageError('Your browser can’t read this image.'))
    img.src = url
  })
}

function canvasOf({ width, height }: Size) {
  const c = document.createElement('canvas')
  c.width = width
  c.height = height
  const ctx = c.getContext('2d')
  if (!ctx) throw new CoverImageError('Couldn’t prepare the image.')
  ctx.imageSmoothingEnabled = true
  ctx.imageSmoothingQuality = 'high'
  return { canvas: c, ctx }
}

function toBlob(canvas: HTMLCanvasElement, type: string, quality: number): Promise<Blob | null> {
  return new Promise((resolve, reject) => {
    try {
      canvas.toBlob(resolve, type, quality)
    } catch (e) {
      // A tainted canvas (old Safari drawing an SVG with foreignObject).
      reject((e as Error)?.name === 'SecurityError' ? new CoverImageError('This SVG can’t be converted in this browser.') : e)
    }
  })
}

/** WebP keeping transparency; JPEG on white where WebP can't be encoded. Quality steps down to fit the server's limit. */
export async function encodeCanvas(canvas: HTMLCanvasElement): Promise<Blob> {
  let flat: HTMLCanvasElement | null = null
  for (const q of QUALITY_STEPS) {
    const webp = await toBlob(canvas, 'image/webp', q)
    if (webp && webp.type === 'image/webp') {
      if (webp.size <= COVER_MAX_BYTES) return webp
      continue
    }
    if (!flat) {
      const { canvas: c, ctx } = canvasOf({ width: canvas.width, height: canvas.height })
      ctx.fillStyle = '#fff'
      ctx.fillRect(0, 0, c.width, c.height)
      ctx.drawImage(canvas, 0, 0)
      flat = c
    }
    const jpeg = await toBlob(flat, 'image/jpeg', q)
    if (jpeg && jpeg.size <= COVER_MAX_BYTES) return jpeg
  }
  throw new CoverImageError('Couldn’t make this image small enough for a cover.')
}

async function rasterCanvas(blob: Blob): Promise<HTMLCanvasElement> {
  const url = URL.createObjectURL(blob)
  try {
    // The <img> tells us the (orientation-corrected) size without drawing it.
    const img = await loadImage(url)
    const from = { width: img.naturalWidth, height: img.naturalHeight }
    const to = coverSize(from.width, from.height)
    if (!to.width) throw new CoverImageError('This image has no size.')
    // Let the decoder scale where it can, so a huge photo isn't decoded at full size.
    if (typeof createImageBitmap === 'function') {
      try {
        const bmp = await createImageBitmap(blob, { resizeWidth: to.width, resizeHeight: to.height, resizeQuality: 'high', imageOrientation: 'from-image' })
        const { canvas, ctx } = canvasOf(to)
        ctx.drawImage(bmp, 0, 0, to.width, to.height)
        bmp.close()
        return canvas
      } catch {
        // fall through to the <img> path
      }
    }
    let source: CanvasImageSource = img
    for (const step of halvingSteps(from, to)) {
      const { canvas, ctx } = canvasOf(step)
      ctx.drawImage(source, 0, 0, step.width, step.height)
      source = canvas
    }
    return source as HTMLCanvasElement
  } finally {
    URL.revokeObjectURL(url)
  }
}

async function svgCanvas(blob: Blob): Promise<HTMLCanvasElement> {
  const doc = new DOMParser().parseFromString(await blob.text(), 'image/svg+xml')
  const svg = doc.documentElement
  if (doc.getElementsByTagName('parsererror').length > 0 || svg.localName !== 'svg') throw new CoverImageError('This SVG file couldn’t be read.')
  const g = svgGeometry({ viewBox: svg.getAttribute('viewBox'), width: svg.getAttribute('width'), height: svg.getAttribute('height') })
  if (g.addViewBox) svg.setAttribute('viewBox', g.addViewBox)
  svg.setAttribute('width', String(g.render.width))
  svg.setAttribute('height', String(g.render.height))
  // Loaded as an image: no scripts run and nothing external is fetched.
  const url = URL.createObjectURL(new Blob([new XMLSerializer().serializeToString(doc)], { type: 'image/svg+xml' }))
  try {
    const img = await loadImage(url).catch(() => {
      throw new CoverImageError('This SVG couldn’t be drawn.')
    })
    const { canvas, ctx } = canvasOf(g.render)
    ctx.drawImage(img, 0, 0, g.render.width, g.render.height)
    return canvas
  } finally {
    URL.revokeObjectURL(url)
  }
}

/** Any image the browser can show → a cover-sized WebP/JPEG for PUT /cover. */
export async function rasterizeCover(blob: Blob, name?: string): Promise<Blob> {
  const canvas = isSvg({ type: blob.type, name }) ? await svgCanvas(blob) : await rasterCanvas(blob)
  return encodeCanvas(canvas)
}
