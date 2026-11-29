// A library material package's manifest (`customLayerData.olsyn_manifestJson` in its root layer, lib/materialPackage.ts):
// each material's OpenPBR inputs as constants or textures in resolution tiers, its tile size, and the choices the
// material previewer makes from them. Pure; loaded with the previewer (Preview only needs lib/materialPackage.ts).

import { PackageError, usdStringValue } from './materialPackage'

// ---------- the manifest ----------

export interface ManifestTier {
  hash: string
  extension: string
  media_type?: string
  width?: number
  height?: number
}

export interface ManifestTexture {
  role?: string
  tiers: Record<string, ManifestTier>
  color_space?: string | null
  channel?: string | null
  normal_convention?: string | null
}

export type ManifestInput = { kind: 'texture'; texture: ManifestTexture } | { kind: 'constant'; value: number | number[] }

export interface Tiling {
  width_mm: number
  height_mm: number
  repeat?: string | null
}

export interface ManifestMaterial {
  id: string
  name?: string | null
  model?: string | null
  surface?: Record<string, ManifestInput | null> | null
  geometry?: Record<string, ManifestInput | null> | null
  tiling?: Tiling | null
}

export interface Manifest {
  schema_version: number
  materials: ManifestMaterial[]
}

// The manifest comes from the file: every field is checked and copied into a bounded shape here, at the boundary.
// Anything of the wrong type, out of range or past a limit is dropped (or the manifest refused), and records are built
// with explicit keys or null prototypes, so a `__proto__` or `constructor` key is just an unknown input.

/** Limits on what a manifest can make the preview do. */
export const MANIFEST_LIMITS = {
  materials: 256,
  inputs: 64,
  tiers: 8,
  text: 200,
  /** Tile sizes outside 0.1 mm – 1 km aren't a tile: treated as absent. */
  tileMinMm: 0.1,
  tileMaxMm: 1e6,
  texturePixels: 65536,
} as const

/** A plain JSON object (not an array, not null). */
function record(v: unknown): Record<string, unknown> | null {
  return v !== null && typeof v === 'object' && !Array.isArray(v) ? (v as Record<string, unknown>) : null
}

/** An own property only (never one from the prototype chain). */
function field(o: Record<string, unknown> | null, key: string): unknown {
  return o && Object.prototype.hasOwnProperty.call(o, key) ? o[key] : undefined
}

/** A string (or finite number), trimmed to `max` characters; anything else null. */
function text(v: unknown, max: number = MANIFEST_LIMITS.text): string | null {
  if (typeof v === 'string') return v.slice(0, max)
  if (typeof v === 'number' && Number.isFinite(v)) return String(v)
  return null
}

/** A finite number within [lo, hi]; anything else null. */
function number(v: unknown, lo: number, hi: number): number | null {
  const n = typeof v === 'number' ? v : typeof v === 'string' && v.trim() !== '' ? Number(v) : NaN
  return Number.isFinite(n) && n >= lo && n <= hi ? n : null
}

const KEY = /^[A-Za-z0-9_]{1,64}$/
const HASH = /^[A-Za-z0-9_-]{1,128}$/
const EXTENSION = /^[A-Za-z0-9]{1,8}$/
const MEDIA_TYPE = /^image\/(png|jpeg|webp|avif)$/

/** The layer's manifest (customLayerData.olsyn_manifestJson), checked and copied into the shape this preview reads. */
export function parseManifest(layer: string): Manifest {
  const raw = usdStringValue(layer, 'olsyn_manifestJson')
  if (raw === null) throw new PackageError('package.no_manifest', 'This package has no material manifest.')
  let json: unknown
  try {
    json = JSON.parse(raw)
  } catch {
    throw new PackageError('package.manifest_json', 'This package’s material manifest isn’t valid JSON.')
  }
  const m = record(json)
  const list = field(m, 'materials')
  if (!Array.isArray(list)) throw new PackageError('package.manifest_shape', 'This package’s material manifest has no materials list.')
  const materials: ManifestMaterial[] = []
  for (const x of list) {
    if (materials.length >= MANIFEST_LIMITS.materials) break
    const mat = cleanMaterial(x)
    if (mat) materials.push(mat)
  }
  if (!materials.length) throw new PackageError('package.no_materials', 'This package’s manifest lists no materials.')
  return { schema_version: number(field(m, 'schema_version'), 0, 1e6) ?? 0, materials }
}

function cleanMaterial(v: unknown): ManifestMaterial | null {
  const o = record(v)
  const id = text(field(o, 'id'))
  if (!o || !id) return null
  return {
    id,
    name: text(field(o, 'name')),
    model: text(field(o, 'model'), 64),
    surface: cleanInputs(field(o, 'surface')),
    geometry: cleanInputs(field(o, 'geometry')),
    tiling: validTiling(field(o, 'tiling')),
  }
}

/** A group of inputs (`surface`, `geometry`) as a null-prototype record of checked inputs. */
function cleanInputs(v: unknown): Record<string, ManifestInput | null> | null {
  const o = record(v)
  if (!o) return null
  const out: Record<string, ManifestInput | null> = Object.create(null)
  let n = 0
  for (const key of Object.keys(o)) {
    if (n >= MANIFEST_LIMITS.inputs) break
    if (!KEY.test(key)) continue
    n++
    out[key] = cleanInput(o[key])
  }
  return out
}

function cleanInput(v: unknown): ManifestInput | null {
  const o = record(v)
  const kind = field(o, 'kind')
  if (kind === 'constant') {
    const value = field(o, 'value')
    const scalar = number(value, -1e6, 1e6)
    if (scalar !== null && typeof value === 'number') return { kind: 'constant', value: scalar }
    if (Array.isArray(value) && value.length >= 1 && value.length <= 4) {
      const xs = value.map((x) => (typeof x === 'number' ? number(x, -1e6, 1e6) : null))
      if (xs.every((x): x is number => x !== null)) return { kind: 'constant', value: xs }
    }
    return null
  }
  if (kind !== 'texture') return null
  const t = record(field(o, 'texture'))
  const tiersIn = record(field(t, 'tiers'))
  if (!t || !tiersIn) return null
  const tiers: Record<string, ManifestTier> = Object.create(null)
  let n = 0
  for (const key of Object.keys(tiersIn)) {
    if (n >= MANIFEST_LIMITS.tiers) break
    const tier = record(tiersIn[key])
    const hash = field(tier, 'hash')
    const extension = field(tier, 'extension')
    if (!KEY.test(key) || typeof hash !== 'string' || !HASH.test(hash) || typeof extension !== 'string' || !EXTENSION.test(extension)) continue
    const mediaType = field(tier, 'media_type')
    tiers[key] = {
      hash,
      extension: extension.toLowerCase(),
      media_type: typeof mediaType === 'string' && MEDIA_TYPE.test(mediaType) ? mediaType : undefined,
      width: number(field(tier, 'width'), 1, MANIFEST_LIMITS.texturePixels) ?? undefined,
      height: number(field(tier, 'height'), 1, MANIFEST_LIMITS.texturePixels) ?? undefined,
    }
    n++
  }
  if (!n) return null
  const pick = (k: string, allowed: readonly string[]) => {
    const s = text(field(t, k), 32)?.toLowerCase() ?? null
    return s !== null && allowed.includes(s) ? s : null
  }
  return {
    kind: 'texture',
    texture: {
      role: text(field(t, 'role'), 32) ?? undefined,
      tiers,
      color_space: pick('color_space', ['srgb', 'linear', 'raw']),
      channel: pick('channel', ['r', 'g', 'b', 'a', 'rgb', 'rgba']),
      normal_convention: pick('normal_convention', ['open_gl', 'opengl', 'direct_x', 'directx']),
    },
  }
}

/** A material's tile size from the layer's own `customData.olsyn_tiling` (the manifest's, when it has none). */
export function layerTiling(layer: string): Tiling | null {
  const raw = usdStringValue(layer, 'olsyn_tiling')
  if (raw === null) return null
  try {
    return validTiling(JSON.parse(raw))
  } catch {
    return null
  }
}

/** A tile size in mm, both sides within MANIFEST_LIMITS; else null (no tile size). */
export function validTiling(t: unknown): Tiling | null {
  const o = record(t)
  const w = number(field(o, 'width_mm'), MANIFEST_LIMITS.tileMinMm, MANIFEST_LIMITS.tileMaxMm)
  const h = number(field(o, 'height_mm'), MANIFEST_LIMITS.tileMinMm, MANIFEST_LIMITS.tileMaxMm)
  if (w === null || h === null) return null
  return { width_mm: w, height_mm: h, repeat: text(field(o, 'repeat'), 32) }
}

// ---------- what the preview makes of it ----------

/** The slots the preview draws, in the info panel's order. */
export type MapSlot = 'baseColor' | 'roughness' | 'metalness' | 'normal' | 'opacity' | 'height' | 'ao' | 'emission' | 'specular' | 'coat' | 'transmission' | 'sheen'

export const SLOT_LABEL: Record<MapSlot, string> = {
  baseColor: 'Base colour',
  roughness: 'Roughness',
  metalness: 'Metallic',
  normal: 'Normal',
  opacity: 'Opacity',
  height: 'Height / bump',
  ao: 'Ambient occlusion',
  emission: 'Emission',
  specular: 'Specular',
  coat: 'Coat',
  transmission: 'Transmission',
  sheen: 'Fuzz (sheen)',
}

/** OpenPBR inputs (the manifest's `surface` and `geometry` keys) and the preview's slot for each. */
const INPUT_SLOT: Record<string, MapSlot> = {
  base_color: 'baseColor',
  specular_roughness: 'roughness',
  base_metalness: 'metalness',
  normal: 'normal',
  opacity: 'opacity',
  height: 'height',
  bump: 'height',
  ambient_occlusion: 'ao',
  emission_color: 'emission',
  specular_weight: 'specular',
  specular_ior: 'specular',
  coat_weight: 'coat',
  coat_roughness: 'coat',
  transmission_weight: 'transmission',
  transmission_thickness: 'transmission',
  fuzz_weight: 'sheen',
  fuzz_roughness: 'sheen',
}

/** Shading models the preview reads (as OpenPBR inputs). */
export const SUPPORTED_MODELS = new Set(['open_pbr'])

export interface PackageTexture {
  /** The manifest input it feeds (`base_color`, `normal`…). */
  input: string
  slot: MapSlot
  tiers: { key: string; width: number | null; height: number | null; path: string; mediaType: string | null }[]
  colorSpace: 'srgb' | 'linear'
  /** Which channel(s) to read: `r`, `g`, `b`, `a` or `rgb`. */
  channel: string
  /** For normal maps: green up (OpenGL, three's convention) or down (DirectX). */
  normalGreen: 'up' | 'down' | null
}

export interface PackageMaterial {
  id: string
  name: string
  model: string
  textures: PackageTexture[]
  /** Constant inputs by manifest key (`base_metalness: 0`, `base_color: [r, g, b]`). */
  constants: Record<string, number | number[]>
  /** Inputs the manifest lists that the preview doesn't draw (`subsurface_weight`…). */
  unshown: string[]
  tiling: Tiling | null
}

/** The manifest's materials as the preview uses them; `layerTile` fills in a tile size the manifest lacks. */
export function packageMaterials(manifest: Manifest, layerTile: Tiling | null = null): PackageMaterial[] {
  return manifest.materials.map((m) => {
    const textures: PackageTexture[] = []
    const constants: Record<string, number | number[]> = Object.create(null)
    const unshown: string[] = []
    for (const group of [m.surface, m.geometry]) {
      for (const [input, v] of Object.entries(group ?? {})) {
        if (!v) continue
        const slot = Object.prototype.hasOwnProperty.call(INPUT_SLOT, input) ? INPUT_SLOT[input] : undefined
        if (!slot) {
          unshown.push(input)
          continue
        }
        if (v.kind === 'constant') {
          constants[input] = v.value
          continue
        }
        if (v.kind !== 'texture' || !v.texture?.tiers) continue
        const t = v.texture
        const tiers = Object.entries(t.tiers)
          .filter(([, tier]) => tier && typeof tier.hash === 'string' && typeof tier.extension === 'string')
          .map(([key, tier]) => ({
            key,
            width: Number(tier.width) || null,
            height: Number(tier.height) || null,
            path: `textures/${tier.hash}.${tier.extension}`,
            mediaType: tier.media_type ?? null,
          }))
          .sort((a, b) => tierRank(a) - tierRank(b))
        if (!tiers.length) continue
        textures.push({
          input,
          slot,
          tiers,
          colorSpace: String(t.color_space ?? '').toLowerCase() === 'srgb' ? 'srgb' : 'linear',
          channel: String(t.channel ?? (slot === 'baseColor' || slot === 'normal' || slot === 'emission' ? 'rgb' : 'r')).toLowerCase(),
          normalGreen: slot === 'normal' ? (/direct/i.test(String(t.normal_convention ?? '')) ? 'down' : 'up') : null,
        })
      }
    }
    return {
      id: m.id,
      name: m.name || m.id,
      model: m.model || 'unknown',
      textures,
      constants,
      unshown,
      tiling: validTiling(m.tiling) ?? layerTile,
    }
  })
}

/** Known tier names, smallest first; others sort by their width. */
const TIER_ORDER = ['preview', '512', '1k', '2k', '4k', '8k']

function tierRank(t: { key: string; width: number | null }): number {
  const known = TIER_ORDER.indexOf(t.key)
  return t.width ?? (known >= 0 ? 512 * 2 ** Math.max(0, known - 1) : Number.MAX_SAFE_INTEGER)
}

/** The quality choices across a material's textures (tier keys, smallest first). */
export function qualityTiers(m: PackageMaterial): string[] {
  const seen = new Map<string, number>()
  for (const t of m.textures) for (const tier of t.tiers) seen.set(tier.key, Math.min(seen.get(tier.key) ?? Infinity, tierRank(tier)))
  return [...seen.entries()].sort((a, b) => a[1] - b[1]).map(([k]) => k)
}

/**
 * The tier of one texture for the wanted quality: that tier, else the largest one below it, else its smallest.
 * `want` null: the smallest (what opens first).
 */
export function chooseTier<T extends { key: string; width: number | null }>(tiers: readonly T[], want: string | null, order: readonly string[] = tiers.map((t) => t.key)): T {
  const sorted = [...tiers].sort((a, b) => tierRank(a) - tierRank(b))
  if (!want) return sorted[0]!
  const exact = sorted.find((t) => t.key === want)
  if (exact) return exact
  const rank = order.indexOf(want)
  const below = sorted.filter((t) => order.indexOf(t.key) >= 0 && order.indexOf(t.key) < rank)
  return below[below.length - 1] ?? sorted[0]!
}

/** A label for a tier key: `preview` is 512. */
export function tierLabel(key: string, width?: number | null): string {
  if (key === 'preview') return '512'
  if (/^\d+k$/i.test(key)) return key.toLowerCase()
  return width ? String(width) : key
}

/** The info panel's map rows: every slot the preview knows, with what the package gives it. */
export function mapRows(m: PackageMaterial, sizes: ReadonlyMap<string, { width: number; height: number }> = new Map()): { slot: MapSlot; label: string; value: string; present: boolean }[] {
  const order = Object.keys(SLOT_LABEL) as MapSlot[]
  const rows: { slot: MapSlot; label: string; value: string; present: boolean }[] = []
  for (const slot of order) {
    const tex = m.textures.filter((t) => t.slot === slot)
    const consts = Object.entries(m.constants).filter(([k]) => Object.prototype.hasOwnProperty.call(INPUT_SLOT, k) && INPUT_SLOT[k] === slot)
    const main = ['baseColor', 'roughness', 'metalness', 'normal', 'opacity', 'height', 'ao'].includes(slot)
    if (!tex.length && !consts.length && !main) continue
    const parts: string[] = []
    for (const t of tex) {
      const s = sizes.get(t.input)
      parts.push(`${s ? `${s.width} × ${s.height}` : 'texture'}${t.channel !== 'rgb' ? ` (${t.channel})` : ''}`)
    }
    for (const [k, v] of consts) parts.push(`${k.replace(/_/g, ' ')} ${formatConstant(v)}`)
    rows.push({ slot, label: SLOT_LABEL[slot], value: parts.length ? parts.join(' · ') : '—', present: parts.length > 0 })
  }
  return rows
}

export function formatConstant(v: number | number[]): string {
  const f = (n: number) => String(Math.round(n * 1000) / 1000)
  return Array.isArray(v) ? `(${v.map(f).join(', ')})` : f(v)
}

/** "2000 × 2000 mm" */
export function formatTile(t: Tiling | null): string | null {
  if (!t) return null
  const f = (n: number) => String(Math.round(n * 10) / 10)
  return `${f(t.width_mm)} × ${f(t.height_mm)} mm`
}

/** A readable name for a shading model id. */
export function modelLabel(model: string): string {
  return model === 'open_pbr' ? 'OpenPBR' : model
}
