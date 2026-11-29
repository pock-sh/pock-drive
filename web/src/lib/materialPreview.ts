// The material previewer's view state, pure: which mesh at what size, how a tile is projected onto it at its real
// size, and the lighting (which environment, its background, blur, turn, exposure and ground shadow). Also the
// procedural environments' radiance, their key lights and the exposure and white balance that make an 18% grey ball
// look the same in each, so the look is pinned by tests rather than by eye. components/MaterialViewer.tsx draws it.

import type { Tiling } from './materialManifest'

export type Shape = 'sphere' | 'cube' | 'ball' | 'plane'

export const SHAPES: { value: Shape; label: string }[] = [
  { value: 'sphere', label: 'Sphere' },
  { value: 'cube', label: 'Cube' },
  { value: 'ball', label: 'Ball' },
  { value: 'plane', label: 'Plane' },
]

/** Object sizes offered (metres): a sphere's diameter, a cube's edge, the ball-on-block's width, a plane's side. */
export const SIZES = [0.5, 1, 2, 5] as const
export type Size = (typeof SIZES)[number]

/** Each shape's size when it's picked: a 1 m ball or cube, a 2 m × 2 m floor patch. */
export const DEFAULT_SIZE: Record<Shape, Size> = { sphere: 1, cube: 1, ball: 1, plane: 2 }

/**
 * Each shape at size 1, resting on the ground (y = 0): the centre of its bounding sphere and that sphere's radius,
 * for framing the camera and keeping it outside. The ball is a rounded 1 × 0.5 × 1 block with a ball (radius 0.32)
 * sunk into its top.
 */
export const SHAPE_BOUNDS: Record<Shape, { centreY: number; radius: number }> = {
  sphere: { centreY: 0.5, radius: 0.5 },
  cube: { centreY: 0.5, radius: 0.87 },
  ball: { centreY: 0.45, radius: 0.84 },
  plane: { centreY: 0, radius: 0.71 },
}

export type Tiling2 = 'real' | 'stretch'

/**
 * Metres of surface one tile covers (u across, v up). The texture is projected from the three axes (box / triplanar
 * mapping) in world metres, so every shape shows a tile at the same physical size, with no seam or pinched pole.
 * Stretch (or no tile size in the package) fits one tile across the object.
 */
export function tileMetres(tile: Tiling | null, size: number, mode: Tiling2): { u: number; v: number } {
  if (mode === 'stretch' || !tile) return { u: size, v: size }
  return { u: tile.width_mm / 1000, v: tile.height_mm / 1000 }
}

/** "1 m sphere", "0.5 m cube", "1 m ball on a block", "2 × 2 m plane" */
export function sizeLabel(shape: Shape, size: number): string {
  const m = `${size} m`
  if (shape === 'plane') return `${size} × ${m} plane`
  if (shape === 'ball') return `${m} ball on a block`
  return `${m} ${shape}`
}

/** A sentence for the bar: what the person sees at what scale. */
export function scaleNote(tile: Tiling | null, shape: Shape, size: number, mode: Tiling2): string {
  if (!tile) return `${sizeLabel(shape, size)} · no tile size in the package: one tile across`
  const t = `tile ${round(tile.width_mm)} × ${round(tile.height_mm)} mm`
  if (mode === 'stretch') return `${sizeLabel(shape, size)} · ${t}, stretched to one across`
  const m = tileMetres(tile, size, mode)
  return `${sizeLabel(shape, size)} · ${t} · ${round(size / m.u, 100)} × ${round(size / m.v, 100)} tiles across`
}

function round(n: number, k = 10): string {
  return String(Math.round(n * k) / k)
}

// ---------- box (triplanar) projection ----------
// The shader (lib/materialProvider.ts) mirrors these: each axis projects the texture onto the faces facing it, upright
// on the sides and not mirrored on any face; the three are blended by the surface normal. A tangent-space normal map
// tilts the surface along that face's u (T) and v (B) directions, so T and B must be the directions in which u and v
// grow, on every face, or the relief lights from the wrong side there.

export type Vec3 = readonly [number, number, number]

/** The projection along axis 0 (x), 1 (y) or 2 (z) for the faces whose normal points `sign` along it. */
export function boxFrame(axis: 0 | 1 | 2, sign: 1 | -1): { t: Vec3; b: Vec3; n: Vec3 } {
  if (axis === 0) return { t: [0, 0, -sign], b: [0, 1, 0], n: [sign, 0, 0] }
  if (axis === 1) return { t: [1, 0, 0], b: [0, 0, -sign], n: [0, sign, 0] }
  return { t: [sign, 0, 0], b: [0, 1, 0], n: [0, 0, sign] }
}

/** A world point's texture coordinates (metres; the shader divides by the tile size) in that projection. */
export function boxUv(axis: 0 | 1 | 2, sign: 1 | -1, p: Vec3): [number, number] {
  if (axis === 0) return [-p[2] * sign, p[1]]
  if (axis === 1) return [p[0], -p[2] * sign]
  return [p[0] * sign, p[1]]
}

/** Blend weights from the surface normal: |n|^4, normalised, so faces between axes blend over a narrow band. */
export function boxWeights(n: Vec3, sharpness = 4): Vec3 {
  const w = n.map((c) => Math.pow(Math.abs(c), sharpness)) as [number, number, number]
  const s = w[0] + w[1] + w[2]
  return [w[0] / s, w[1] / s, w[2] / s]
}

/**
 * The surface normal from a tangent-space normal map sampled in each projection (`samples`, unpacked to −1…1 with
 * green up), blended "whiteout" style onto the geometry normal `ng`: per axis, ng + T·x + B·y + (z − 1)(ng·N)·N.
 */
export function boxNormal(ng: Vec3, samples: readonly [Vec3, Vec3, Vec3], sharpness = 4): Vec3 {
  const w = boxWeights(ng, sharpness)
  const out = [0, 0, 0]
  for (const axis of [0, 1, 2] as const) {
    const { t, b, n } = boxFrame(axis, ng[axis] >= 0 ? 1 : -1)
    const s = samples[axis]
    const k = (s[2] - 1) * dot(ng, n)
    for (let i = 0; i < 3; i++) out[i]! += w[axis] * (ng[i]! + t[i]! * s[0] + b[i]! * s[1] + n[i]! * k)
  }
  return normalize(out as unknown as Vec3)
}

// ---------- environments ----------

export type EnvId = 'studio' | 'outdoor' | 'overcast'

export interface EnvChoice {
  id: EnvId
  label: string
}

export const ENVIRONMENTS: readonly EnvChoice[] = [
  { id: 'studio', label: 'Studio' },
  { id: 'outdoor', label: 'Outdoor' },
  { id: 'overcast', label: 'Overcast' },
]

/** Background blur: enough that the place reads but doesn't compete with the material. */
export const DEFAULT_BLUR = 0.3
/** Exposure the person can add or take away, in stops. */
export const EV_RANGE = 2

export interface EnvState {
  id: EnvId
  /** Show the environment behind the object; off: the app's neutral backdrop. */
  background: boolean
  blur: number
  /** Turn of the environment and its key light about the vertical, degrees 0–360. */
  rotation: number
  /** Exposure on top of the environment's calibrated one, in stops (−2…2). */
  ev: number
  /** The ground's shadow under the object. */
  ground: boolean
}

export const INITIAL_ENV: EnvState = { id: 'studio', background: true, blur: DEFAULT_BLUR, rotation: 0, ev: 0, ground: true }

export type EnvAction =
  | { type: 'select'; id: EnvId }
  | { type: 'background'; on: boolean }
  | { type: 'blur'; value: number }
  | { type: 'rotate'; degrees: number }
  /** A shift-drag across the canvas: a full width turns the light once around. */
  | { type: 'drag'; dx: number; width: number }
  | { type: 'exposure'; ev: number }
  | { type: 'ground'; on: boolean }

export function envReducer(s: EnvState, a: EnvAction): EnvState {
  switch (a.type) {
    case 'select':
      return ENVIRONMENTS.some((e) => e.id === a.id) && a.id !== s.id ? { ...s, id: a.id } : s
    case 'background':
      return { ...s, background: a.on }
    case 'blur':
      return { ...s, blur: clamp(a.value, 0, 1) }
    case 'rotate':
      return { ...s, rotation: wrap(a.degrees) }
    case 'drag':
      return a.width > 0 ? { ...s, rotation: wrap(s.rotation + (a.dx / a.width) * 360) } : s
    case 'exposure':
      return { ...s, ev: Math.round(clamp(a.ev, -EV_RANGE, EV_RANGE) * 10) / 10 }
    case 'ground':
      return { ...s, ground: a.on }
  }
}

function clamp(n: number, lo: number, hi: number): number {
  return Number.isFinite(n) ? Math.min(hi, Math.max(lo, n)) : lo
}

function wrap(deg: number): number {
  if (!Number.isFinite(deg)) return 0
  return ((deg % 360) + 360) % 360
}

/** `v` turned `deg` about the vertical as three turns a scene's environment (Euler y): x′ = x cos + z sin. */
export function rotateY(v: Vec3, deg: number): Vec3 {
  const r = (deg * Math.PI) / 180
  const c = Math.cos(r)
  const s = Math.sin(r)
  return [v[0] * c + v[2] * s, v[1], -v[0] * s + v[2] * c]
}

/** A direction from its azimuth (degrees from the camera's side, +z, towards +x) and elevation. */
export function direction(azimuth: number, elevation: number): Vec3 {
  const a = (azimuth * Math.PI) / 180
  const e = (elevation * Math.PI) / 180
  return [Math.sin(a) * Math.cos(e), Math.sin(e), Math.cos(a) * Math.cos(e)]
}

/**
 * Each environment's key: a directional light (irradiance in the environment's units, so π × radiance of a uniform
 * sky) along the brightest thing in it, casting the shadow. It's what makes relief and roughness read; the image-based
 * light gives the fill and the reflections. `softness` is the shadow blur (three's shadow radius).
 */
export interface KeyLight {
  direction: Vec3
  irradiance: number
  color: Vec3
  softness: number
  /** How dark the ground's shadow gets (0–1). */
  shadow: number
}

/** Studio: a large soft box front-right and up, a dim fill left, a rim and a strip behind, on a light grey cyc. */
const STUDIO_KEY = direction(50, 35)
const STUDIO_FILL = direction(-70, 15)
const STUDIO_RIM = direction(180, 50)
/** A tall strip soft box behind the object, left: seen in the background, and a kicker on the object's far edge. */
const STUDIO_STRIP = direction(193, 10)
/** Outdoor: the sun 40° up, front-right of the default view. */
export const SUN = direction(50, 40)
/** The sun's angular radius in the background (radians): bigger than the real one so a 1024-wide map resolves it. */
export const SUN_RADIUS = (1.4 * Math.PI) / 180
const SUN_SOLID_ANGLE = 2 * Math.PI * (1 - Math.cos(SUN_RADIUS))

const RAW_KEYS: Record<EnvId, KeyLight> = {
  studio: { direction: STUDIO_KEY, irradiance: 5, color: [1, 1, 1], softness: 8, shadow: 0.5 },
  outdoor: { direction: SUN, irradiance: 12, color: [1, 0.95, 0.88], softness: 2, shadow: 0.55 },
  overcast: { direction: direction(25, 65), irradiance: 0.9, color: [1, 1, 1], softness: 16, shadow: 0.3 },
}

const ZENITH: Vec3 = [0.16, 0.32, 0.75]
const HORIZON: Vec3 = [0.75, 0.82, 0.92]

/** Studio cyc: a floor curving up into the wall with no line, darker towards the ceiling; soft boxes on it. */
export function studioRadiance(d: Vec3): Vec3 {
  const y = d[1]
  const floor = 0.48
  const wall = 0.08 + 0.32 * Math.pow(1 - Math.max(0, y), 2)
  const k = smoothstep(-0.06, 0.06, y)
  let v = floor * (1 - k) + wall * k
  v += 5 * softBox(d, STUDIO_KEY, 16, 12)
  v += 1.6 * softBox(d, STUDIO_FILL, 22, 16)
  v += 4 * softBox(d, STUDIO_RIM, 40, 5)
  v += 4 * softBox(d, STUDIO_STRIP, 9, 34)
  return [v, v, v]
}

/**
 * Clear sky without the sun's disc (the key light is the sun): blue overhead to a pale horizon, a glow round the sun,
 * a neutral grey ground fading into haze at the horizon.
 */
export function outdoorRadiance(d: Vec3): Vec3 {
  const y = d[1]
  const cos = Math.max(0, dot(d, SUN))
  const glow = Math.pow(cos, 48) * 1.2 + Math.pow(cos, 6) * 0.2
  if (y < 0) {
    const k = smoothstep(0, 0.12, -y)
    const haze = [HORIZON[0] * 1.1, HORIZON[1] * 1.1, HORIZON[2] * 1.1]
    // A light grey ground as the sun and sky light it (albedo about 0.2).
    const g = 0.85
    return [haze[0]! * (1 - k) + g * k, haze[1]! * (1 - k) + g * k, haze[2]! * (1 - k) + g * k]
  }
  const sky = mix(HORIZON, ZENITH, Math.pow(y, 0.45))
  return [sky[0] * 1.3 + glow, sky[1] * 1.3 + glow * 0.92, sky[2] * 1.3 + glow * 0.8]
}

/** The outdoor background: the sky with the sun's disc, carrying the key light's energy. */
export function outdoorBackground(d: Vec3): Vec3 {
  const sky = outdoorRadiance(d)
  if (Math.acos(Math.min(1, dot(d, SUN))) >= SUN_RADIUS) return sky
  const k = RAW_KEYS.outdoor
  const l = k.irradiance / SUN_SOLID_ANGLE
  return [sky[0] + l * k.color[0], sky[1] + l * k.color[1], sky[2] + l * k.color[2]]
}

/** CIE overcast sky (L = Lz (1 + 2 sin θ) / 3, three times brighter overhead than at the horizon), neutral ground. */
export function overcastRadiance(d: Vec3): Vec3 {
  const y = d[1]
  if (y < 0) {
    const k = smoothstep(0, 0.1, -y)
    const v = 0.55 * (1 - k) + 0.32 * k
    return [v, v, v]
  }
  const v = (1.65 * (1 + 2 * y)) / 3
  return [v, v, v]
}

const RAW_RADIANCE: Record<EnvId, { light: (d: Vec3) => Vec3; background: (d: Vec3) => Vec3 }> = {
  studio: { light: studioRadiance, background: studioRadiance },
  outdoor: { light: outdoorRadiance, background: outdoorBackground },
  overcast: { light: overcastRadiance, background: overcastRadiance },
}

/**
 * Per environment: the exposure (three's toneMappingExposure) and white-balance gain (applied to its light and
 * background) that render an 18% grey diffuse ball, seen from the default camera, at a mean of 0.18 linear, neutral
 * grey. Computed by `calibrate` and pinned here (materialPreview.test.ts recomputes them).
 */
export const CALIBRATION: Record<EnvId, { exposure: number; gain: Vec3 }> = {
  studio: { exposure: 0.8732, gain: [1, 1, 1] },
  outdoor: { exposure: 0.397, gain: [1.0069, 1.0028, 0.9542] },
  overcast: { exposure: 1.0609, gain: [1, 1, 1] },
}

/** The environment's light and background, white-balanced. */
export function envRadiance(id: EnvId, which: 'light' | 'background'): (d: Vec3) => Vec3 {
  const f = RAW_RADIANCE[id][which]
  const g = CALIBRATION[id].gain
  return (d) => {
    const c = f(d)
    return [c[0] * g[0], c[1] * g[1], c[2] * g[2]]
  }
}

/** The environment's key light, white-balanced. */
export function keyLight(id: EnvId): KeyLight {
  const k = RAW_KEYS[id]
  const g = CALIBRATION[id].gain
  return { ...k, color: [k.color[0] * g[0], k.color[1] * g[1], k.color[2] * g[2]] }
}

/** The camera's default direction from the object (slightly above). */
export const VIEW: Vec3 = normalize([0, 0.32, 1])

/**
 * Mean linear RGB of an 18% grey Lambertian ball under an environment (its light, plus the key at its irradiance)
 * as the camera at VIEW sees it: irradiance integrated over a lat-long grid, averaged over the visible disc.
 */
export function greyBall(light: (d: Vec3) => Vec3, key: Pick<KeyLight, 'direction' | 'irradiance' | 'color'>): Vec3 {
  const W = 96
  const H = 48
  const samples: { d: Vec3; l: Vec3 }[] = []
  for (let y = 0; y < H; y++) {
    for (let x = 0; x < W; x++) {
      const d = equirectDirection(x, y, W, H)
      const theta = ((y + 0.5) / H - 0.5) * Math.PI
      const dw = ((2 * Math.PI) / W) * (Math.PI / H) * Math.cos(theta)
      const c = light(d)
      samples.push({ d, l: [c[0] * dw, c[1] * dw, c[2] * dw] })
    }
  }
  const right = normalize(cross([0, 1, 0], VIEW))
  const up = cross(VIEW, right)
  const N = 24
  const sum = [0, 0, 0]
  let count = 0
  for (let j = 0; j < N; j++) {
    for (let i = 0; i < N; i++) {
      const px = ((i + 0.5) / N) * 2 - 1
      const py = ((j + 0.5) / N) * 2 - 1
      const r2 = px * px + py * py
      if (r2 >= 1) continue
      const pz = Math.sqrt(1 - r2)
      const n: Vec3 = [right[0] * px + up[0] * py + VIEW[0] * pz, right[1] * px + up[1] * py + VIEW[1] * pz, right[2] * px + up[2] * py + VIEW[2] * pz]
      const e = [0, 0, 0]
      for (const s of samples) {
        const c = dot(n, s.d)
        if (c <= 0) continue
        e[0]! += s.l[0] * c
        e[1]! += s.l[1] * c
        e[2]! += s.l[2] * c
      }
      const kc = Math.max(0, dot(n, key.direction)) * key.irradiance
      for (let c = 0; c < 3; c++) sum[c]! += (0.18 / Math.PI) * (e[c]! + kc * key.color[c]!)
      count++
    }
  }
  return [sum[0]! / count, sum[1]! / count, sum[2]! / count]
}

export function luminance(c: Vec3): number {
  return 0.2126 * c[0] + 0.7152 * c[1] + 0.0722 * c[2]
}

/** The calibration for an environment from its uncorrected light (what CALIBRATION pins). */
export function calibrate(id: EnvId): { exposure: number; gain: Vec3 } {
  const mean = greyBall(RAW_RADIANCE[id].light, RAW_KEYS[id])
  const y = luminance(mean)
  return { exposure: 0.18 / y, gain: [y / mean[0], y / mean[1], y / mean[2]] }
}

/** toneMappingExposure for an environment and the person's adjustment. */
export function exposureFor(id: EnvId, ev: number): number {
  return CALIBRATION[id].exposure * Math.pow(2, ev)
}

/**
 * The direction of an equirectangular pixel's centre, as three samples it (equirectUv: u = atan2(z, x) / 2π + 0.5,
 * v = asin(y) / π + 0.5) from a DataTexture, whose row 0 is v = 0: the bottom.
 */
export function equirectDirection(x: number, y: number, width: number, height: number): Vec3 {
  const phi = ((x + 0.5) / width - 0.5) * 2 * Math.PI
  const theta = ((y + 0.5) / height - 0.5) * Math.PI
  return [Math.cos(phi) * Math.cos(theta), Math.sin(theta), Math.sin(phi) * Math.cos(theta)]
}

/** Fills an RGBA float equirect (row 0 at the bottom, as a DataTexture) from a radiance function. */
export function equirectPixels(width: number, height: number, radiance: (d: Vec3) => Vec3): Float32Array {
  const out = new Float32Array(width * height * 4)
  for (let y = 0; y < height; y++) {
    for (let x = 0; x < width; x++) {
      const c = radiance(equirectDirection(x, y, width, height))
      const i = (y * width + x) * 4
      out[i] = c[0]
      out[i + 1] = c[1]
      out[i + 2] = c[2]
      out[i + 3] = 1
    }
  }
  return out
}

/** A rectangular soft box centred on `centre`, `w` × `h` degrees, with soft edges: 1 inside, 0 outside. */
function softBox(d: Vec3, centre: Vec3, w: number, h: number): number {
  const az = Math.atan2(d[0], d[2])
  const el = Math.asin(Math.max(-1, Math.min(1, d[1])))
  const caz = Math.atan2(centre[0], centre[2])
  const cel = Math.asin(centre[1])
  let da = az - caz
  if (da > Math.PI) da -= 2 * Math.PI
  if (da < -Math.PI) da += 2 * Math.PI
  const x = (Math.abs(da) * Math.cos(cel) * 180) / Math.PI / (w / 2)
  const y = (Math.abs(el - cel) * 180) / Math.PI / (h / 2)
  return (1 - smoothstep(0.8, 1.05, x)) * (1 - smoothstep(0.8, 1.05, y))
}

function smoothstep(a: number, b: number, x: number): number {
  const t = Math.min(1, Math.max(0, (x - a) / (b - a)))
  return t * t * (3 - 2 * t)
}

function dot(a: Vec3, b: Vec3): number {
  return a[0] * b[0] + a[1] * b[1] + a[2] * b[2]
}

function cross(a: Vec3, b: Vec3): Vec3 {
  return [a[1] * b[2] - a[2] * b[1], a[2] * b[0] - a[0] * b[2], a[0] * b[1] - a[1] * b[0]]
}

function mix(a: Vec3, b: Vec3, t: number): Vec3 {
  return [a[0] + (b[0] - a[0]) * t, a[1] + (b[1] - a[1]) * t, a[2] + (b[2] - a[2]) * t]
}

function normalize(v: Vec3): Vec3 {
  const l = Math.hypot(v[0], v[1], v[2])
  return [v[0] / l, v[1] / l, v[2] / l]
}
