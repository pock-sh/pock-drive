import { describe, expect, it } from 'vitest'
import {
  CALIBRATION,
  DEFAULT_BLUR,
  DEFAULT_SIZE,
  ENVIRONMENTS,
  INITIAL_ENV,
  SUN,
  boxFrame,
  boxNormal,
  boxUv,
  boxWeights,
  calibrate,
  envRadiance,
  envReducer,
  equirectDirection,
  equirectPixels,
  exposureFor,
  greyBall,
  keyLight,
  luminance,
  outdoorBackground,
  outdoorRadiance,
  overcastRadiance,
  rotateY,
  scaleNote,
  sizeLabel,
  studioRadiance,
  tileMetres,
  VIEW,
  type EnvId,
  type Vec3,
} from './materialPreview'

const tile = { width_mm: 2000, height_mm: 2000 }

describe('real-world tiling', () => {
  it('projects a tile at its size in metres, whatever the shape', () => {
    expect(tileMetres(tile, 1, 'real')).toEqual({ u: 2, v: 2 })
    expect(tileMetres({ width_mm: 500, height_mm: 250 }, 5, 'real')).toEqual({ u: 0.5, v: 0.25 })
  })

  it('fits one tile across the object when stretched or when the package has no tile size', () => {
    expect(tileMetres(tile, 0.5, 'stretch')).toEqual({ u: 0.5, v: 0.5 })
    expect(tileMetres(null, 2, 'real')).toEqual({ u: 2, v: 2 })
  })

  it('says the scale in words', () => {
    expect(DEFAULT_SIZE).toEqual({ sphere: 1, cube: 1, ball: 1, plane: 2 })
    expect(sizeLabel('plane', 2)).toBe('2 × 2 m plane')
    expect(sizeLabel('ball', 1)).toBe('1 m ball on a block')
    expect(scaleNote(tile, 'plane', 5, 'real')).toBe('5 × 5 m plane · tile 2000 × 2000 mm · 2.5 × 2.5 tiles across')
    expect(scaleNote(tile, 'sphere', 1, 'stretch')).toBe('1 m sphere · tile 2000 × 2000 mm, stretched to one across')
    expect(scaleNote(null, 'cube', 1, 'real')).toBe('1 m cube · no tile size in the package: one tile across')
  })
})

describe('box projection', () => {
  const faces = [0, 1, 2].flatMap((axis) => [1, -1].map((sign) => ({ axis: axis as 0 | 1 | 2, sign: sign as 1 | -1 })))
  const cross = (a: Vec3, b: Vec3): Vec3 => [a[1] * b[2] - a[2] * b[1], a[2] * b[0] - a[0] * b[2], a[0] * b[1] - a[1] * b[0]]
  const close = (a: Vec3, b: Vec3, digits = 6) => a.forEach((c, i) => expect(c).toBeCloseTo(b[i]!, digits))
  const norm = (v: Vec3): Vec3 => {
    const l = Math.hypot(...v)
    return [v[0] / l, v[1] / l, v[2] / l]
  }

  it.each(faces)('axis $axis, side $sign: T and B are where u and v grow, so a normal map tilts the right way', ({ axis, sign }) => {
    const { t, b, n } = boxFrame(axis, sign)
    const p: Vec3 = [0.3, -0.7, 1.1]
    const at = boxUv(axis, sign, p)
    const grad = (k: 0 | 1): Vec3 =>
      [0, 1, 2].map((i) => {
        const q = [...p] as [number, number, number]
        q[i]! += 1
        return boxUv(axis, sign, q)[k] - at[k]
      }) as unknown as Vec3
    close(grad(0), t)
    close(grad(1), b)
    // Seen from outside, not mirrored: T × B is the face's outward normal.
    close(cross(t, b), n)
  })

  it('keeps the sides upright', () => {
    for (const sign of [1, -1] as const) {
      expect(boxFrame(0, sign).b).toEqual([0, 1, 0])
      expect(boxFrame(2, sign).b).toEqual([0, 1, 0])
    }
  })

  it('blends by the normal, weights summing to one', () => {
    const w = boxWeights(norm([0.2, 0.9, 0.3]))
    expect(w[0] + w[1] + w[2]).toBeCloseTo(1)
    expect(w[1]).toBeGreaterThan(0.95)
    const even = boxWeights(norm([1, 0, 1]))
    expect(even[0]).toBeCloseTo(0.5)
    expect(even[2]).toBeCloseTo(0.5)
  })

  it('leaves the surface as it is under a flat normal map', () => {
    for (const ng of [norm([0.3, 0.8, -0.5]), norm([-1, 0.1, 0.2]), [0, -1, 0] as Vec3]) close(boxNormal(ng, [[0, 0, 1], [0, 0, 1], [0, 0, 1]]), ng)
  })

  it.each(faces)('axis $axis, side $sign: a ramp rising along u lights as a ramp (normal leans back along −T)', ({ axis, sign }) => {
    // Height h = a·u: the displaced surface's normal is normalize(N − a·T); an OpenGL normal map stores (−a, 0, 1).
    const a = 0.4
    const { t, b, n } = boxFrame(axis, sign)
    const s = norm([-a, 0, 1])
    close(boxNormal(n, [s, s, s]), norm([n[0] - a * t[0], n[1] - a * t[1], n[2] - a * t[2]]))
    // And along v, green up.
    const g = norm([0, -a, 1])
    close(boxNormal(n, [g, g, g]), norm([n[0] - a * b[0], n[1] - a * b[1], n[2] - a * b[2]]))
  })
})

describe('the environment state', () => {
  it('opens on the studio with its background, ground shadow, light blur and no exposure change', () => {
    expect(INITIAL_ENV).toEqual({ id: 'studio', background: true, blur: DEFAULT_BLUR, rotation: 0, ev: 0, ground: true })
    expect(DEFAULT_BLUR).toBeCloseTo(0.3)
  })

  it('switches environment, keeping the rest', () => {
    const s = envReducer({ ...INITIAL_ENV, blur: 0.6, ev: 1 }, { type: 'select', id: 'outdoor' })
    expect(s).toMatchObject({ id: 'outdoor', blur: 0.6, ev: 1, background: true })
    expect(envReducer(s, { type: 'select', id: 'outdoor' })).toBe(s)
    expect(envReducer(s, { type: 'select', id: 'nope' as never })).toBe(s)
  })

  it('turns the background and ground off and on, clamps blur, wraps rotation', () => {
    expect(envReducer(INITIAL_ENV, { type: 'background', on: false }).background).toBe(false)
    expect(envReducer(INITIAL_ENV, { type: 'ground', on: false }).ground).toBe(false)
    expect(envReducer(INITIAL_ENV, { type: 'blur', value: 3 }).blur).toBe(1)
    expect(envReducer(INITIAL_ENV, { type: 'blur', value: -1 }).blur).toBe(0)
    expect(envReducer(INITIAL_ENV, { type: 'rotate', degrees: 370 }).rotation).toBe(10)
    expect(envReducer(INITIAL_ENV, { type: 'rotate', degrees: -90 }).rotation).toBe(270)
  })

  it('holds exposure to ±2 stops in tenths', () => {
    expect(envReducer(INITIAL_ENV, { type: 'exposure', ev: 3 }).ev).toBe(2)
    expect(envReducer(INITIAL_ENV, { type: 'exposure', ev: -2.5 }).ev).toBe(-2)
    expect(envReducer(INITIAL_ENV, { type: 'exposure', ev: 0.34 }).ev).toBe(0.3)
    expect(exposureFor('studio', 1)).toBeCloseTo(2 * exposureFor('studio', 0))
  })

  it('turns the light once round per canvas width of shift-drag', () => {
    expect(envReducer(INITIAL_ENV, { type: 'drag', dx: 250, width: 1000 }).rotation).toBe(90)
    expect(envReducer(INITIAL_ENV, { type: 'drag', dx: -250, width: 1000 }).rotation).toBe(270)
    expect(envReducer(INITIAL_ENV, { type: 'drag', dx: 10, width: 0 })).toBe(INITIAL_ENV)
  })

  it('turns the key light as three turns the environment (Euler y)', () => {
    const v = rotateY([0, 0.5, 1], 90)
    expect(v[0]).toBeCloseTo(1)
    expect(v[1]).toBeCloseTo(0.5)
    expect(v[2]).toBeCloseTo(0)
  })
})

describe('calibration: an 18% grey ball looks the same in every environment', () => {
  it.each(ENVIRONMENTS.map((e) => e.id))('%s: the pinned exposure and white balance are what calibrate() computes', (id) => {
    const c = calibrate(id)
    expect(c.exposure).toBeCloseTo(CALIBRATION[id].exposure, 3)
    c.gain.forEach((g, i) => expect(g).toBeCloseTo(CALIBRATION[id].gain[i]!, 3))
  })

  // What "looks like the 3D viewer" means: the same display pipeline (three's NeutralToneMapping, sRGB out) with the
  // 3D viewer's convention that scene-linear 0.18 is mid grey at exposure 1. Neutral takes 0.18 to 0.14 (its toe
  // offset of 0.04; no shoulder below 0.76), which sRGB encodes as 0.410, 105 of 255. So an 18% grey Lambertian ball
  // at EV 0 must come out at 0.41 on screen, neutral, in every environment. Checked here independently of greyBall()
  // and calibrate(): the same radiance and key-light functions the shader is fed (envRadiance, keyLight; the shader
  // sees the light through a PMREM of a 512 lat-long of it), integrated per pixel of the ball's visible disc by
  // cosine-weighted hemisphere sampling, then exposed, tone mapped and encoded the way the renderer does.
  const neutral = (c: number[]): number[] => {
    const x = Math.min(...c)
    const offset = x < 0.08 ? x - 6.25 * x * x : 0.04
    const col = c.map((v) => v - offset)
    const peak = Math.max(...col)
    if (peak < 0.76) return col
    const d = 0.24
    const newPeak = 1 - (d * d) / (peak + d - 0.76)
    const scaled = col.map((v) => (v * newPeak) / peak)
    const g = 1 - 1 / (0.15 * (peak - newPeak) + 1)
    return scaled.map((v) => v + (newPeak - v) * g)
  }
  const srgb = (v: number) => (v <= 0.0031308 ? 12.92 * v : 1.055 * Math.pow(v, 1 / 2.4) - 0.055)
  /** Scene-linear RGB of each pixel of the 18% grey ball's disc as the camera at VIEW sees it. */
  const ballPixels = (id: EnvId): number[][] => {
    const light = envRadiance(id, 'light')
    const key = keyLight(id)
    const v = VIEW
    const right = [v[2], 0, -v[0]].map((x) => x / Math.hypot(v[2], v[0]))
    const up = [v[1] * right[2]! - v[2] * right[1]!, v[2] * right[0]! - v[0] * right[2]!, v[0] * right[1]! - v[1] * right[0]!]
    const S = 1024
    const golden = Math.PI * (3 - Math.sqrt(5))
    const out: number[][] = []
    for (let j = 0; j < 14; j++) {
      for (let i = 0; i < 14; i++) {
        const px = ((i + 0.5) / 14) * 2 - 1
        const py = ((j + 0.5) / 14) * 2 - 1
        if (px * px + py * py >= 1) continue
        const pz = Math.sqrt(1 - px * px - py * py)
        const n = [0, 1, 2].map((k) => right[k]! * px + up[k]! * py + v[k]! * pz)
        // A frame around n; cosine-weighted directions (Fibonacci spiral on the disc, lifted): E = π · mean(L).
        const t = Math.abs(n[1]!) < 0.9 ? [n[2]!, 0, -n[0]!] : [0, -n[2]!, n[1]!]
        const tl = Math.hypot(...t)
        const tx = t.map((x) => x / tl)
        const bx = [n[1]! * tx[2]! - n[2]! * tx[1]!, n[2]! * tx[0]! - n[0]! * tx[2]!, n[0]! * tx[1]! - n[1]! * tx[0]!]
        const e = [0, 0, 0]
        for (let s = 0; s < S; s++) {
          const r = Math.sqrt((s + 0.5) / S)
          const a = s * golden
          const z = Math.sqrt(1 - r * r)
          const d = [0, 1, 2].map((k) => tx[k]! * r * Math.cos(a) + bx[k]! * r * Math.sin(a) + n[k]! * z) as [number, number, number]
          const l = light(d)
          for (let c = 0; c < 3; c++) e[c]! += (Math.PI * l[c]) / S
        }
        const kc = Math.max(0, n[0]! * key.direction[0] + n[1]! * key.direction[1] + n[2]! * key.direction[2]) * key.irradiance
        out.push([0, 1, 2].map((c) => (0.18 / Math.PI) * (e[c]! + kc * key.color[c]!)))
      }
    }
    return out
  }

  it('the target: Neutral tone mapping shows scene-linear 0.18 as 0.14, sRGB 0.410 (105/255)', () => {
    expect(neutral([0.18, 0.18, 0.18])[0]).toBeCloseTo(0.14, 6)
    expect(srgb(0.14)).toBeCloseTo(0.41, 2)
    expect(Math.round(srgb(0.14) * 255)).toBe(105)
  })

  it.each(ENVIRONMENTS.map((e) => e.id))('%s: an 18%% grey ball shows at sRGB 0.41 at EV 0, neutral', (id) => {
    const pixels = ballPixels(id)
    const exposure = exposureFor(id, 0)
    const mean = [0, 1, 2].map((c) => pixels.reduce((s, p) => s + p[c]!, 0) / pixels.length)
    // The ball's average (a grey card reading), through the renderer's tone mapper and output encoding.
    const shown = neutral(mean.map((c) => c * exposure)).map(srgb)
    for (const c of shown) expect(c).toBeCloseTo(0.41, 2)
    expect(Math.max(...shown) - Math.min(...shown)).toBeLessThan(0.005)
    // And at ±1 EV it moves a stop either way (not clipped, not crushed).
    const up = neutral(mean.map((c) => c * exposureFor(id, 1))).map(srgb)
    const down = neutral(mean.map((c) => c * exposureFor(id, -1))).map(srgb)
    expect(up[1]).toBeGreaterThan(0.5)
    expect(down[1]).toBeLessThan(0.32)
  })

  it('lights with a key that dominates the fill outdoors and in the studio, softer under cloud', () => {
    const keyShare = (id: 'studio' | 'outdoor' | 'overcast') => {
      const all = luminance(greyBall(envRadiance(id, 'light'), keyLight(id)))
      const fill = luminance(greyBall(envRadiance(id, 'light'), { ...keyLight(id), irradiance: 0 }))
      return (all - fill) / all
    }
    expect(keyShare('studio')).toBeGreaterThan(0.5)
    expect(keyShare('outdoor')).toBeGreaterThan(0.6)
    expect(keyShare('overcast')).toBeLessThan(0.3)
  })
})

describe('procedural environments', () => {
  const lum = (c: readonly number[]) => 0.2126 * c[0]! + 0.7152 * c[1]! + 0.0722 * c[2]!

  it('lays out the lat-long as three samples it: row 0 at the bottom', () => {
    expect(equirectDirection(0, 0, 8, 4)[1]).toBeLessThan(-0.5)
    expect(equirectDirection(0, 3, 8, 4)[1]).toBeGreaterThan(0.5)
    const px = equirectPixels(8, 4, (d) => [d[1], 0, 0])
    expect(px[0]).toBeLessThan(0)
    expect(px[3 * 8 * 4]).toBeGreaterThan(0)
  })

  it('studio: a seamless cyc (no line at the horizon), soft boxes brighter than it, the key where its soft box is', () => {
    expect(Math.abs(lum(studioRadiance([0, 0.005, -1])) - lum(studioRadiance([0, -0.005, -1])))).toBeLessThan(0.02)
    expect(lum(studioRadiance([0, -1, 0]))).toBeGreaterThan(lum(studioRadiance([0, 1, 0])))
    expect(lum(studioRadiance(keyLight('studio').direction))).toBeGreaterThan(4 * lum(studioRadiance([0, 0.2, -1])))
  })

  it('outdoor: the sun is in the background (far brighter than the sky) and is the key light, not in the image light', () => {
    expect(keyLight('outdoor').direction).toBe(SUN)
    expect(lum(outdoorBackground(SUN))).toBeGreaterThan(1000 * lum(outdoorRadiance([0, 1, 0])))
    expect(lum(outdoorRadiance(SUN))).toBeLessThan(5)
    const zenith = outdoorRadiance([0, 1, 0])
    expect(zenith[2]).toBeGreaterThan(zenith[0])
  })

  it('outdoor and overcast: a neutral grey ground', () => {
    for (const f of [outdoorRadiance, overcastRadiance]) {
      const g = f([0, -1, 0])
      expect(Math.max(...g) - Math.min(...g)).toBeLessThan(0.01)
    }
  })

  it('overcast: three times brighter overhead than at the horizon', () => {
    const z = overcastRadiance([0, 1, 0])
    const h = overcastRadiance([1, 0, 0])
    expect(z[0] / h[0]).toBeCloseTo(3)
  })
})
