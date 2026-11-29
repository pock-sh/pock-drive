// Where the material previewer's materials come from: a provider lists a file's materials (for the picker and the
// info panel) and builds one as a three material. The manifest provider reads a library package's own manifest and
// textures (lib/materialPackage.ts) and approximates OpenPBR with three's physical material, its textures projected
// from the three axes in world metres (box / triplanar mapping, lib/materialPreview.ts boxFrame), so a tile shows at
// its real size on any shape without seams or pinched poles. Browser only: loaded with components/MaterialViewer.tsx.

import {
  Color,
  LinearMipmapLinearFilter,
  MeshPhysicalNodeMaterial,
  NoColorSpace,
  RepeatWrapping,
  SRGBColorSpace,
  Texture,
  Vector2,
  type Material,
} from 'three/webgpu'
import { abs, cameraViewMatrix, dot, float, normalWorldGeometry, positionWorld, pow, select, texture, transformDirection, uniform, vec2, vec3 } from 'three/tsl'
import { PackageError } from './materialPackage'
import { chooseTier, layerTiling, packageMaterials, parseManifest, qualityTiers, SUPPORTED_MODELS, modelLabel, type PackageMaterial, type PackageTexture } from './materialManifest'
import { MAX_ENTRY, readEntry, type ByteSource, type PackageProbe } from './materialSource'
import { MAX_TEXTURE_SIDE, fitTier, pixelCounter, tierSide } from './materialLoad'

export { MAX_TEXTURE_SIDE, tierSide }

export interface BuiltMaterial {
  material: Material
  /** The quality read (the one asked for, or lower to fit the device's budget: `capped`). Absent: the one asked for. */
  tier?: string | null
  capped?: boolean
  /** The tier each texture was drawn at, and its pixel size (as decoded), by manifest input. */
  sizes: Map<string, { width: number; height: number; tier: string }>
  /** Textures the manifest lists that the package doesn't hold (or that wouldn't decode), in plain words. */
  missing: string[]
  /** Inputs it has that this preview doesn't draw, in plain words. */
  undrawn: string[]
  /** One tile covers `u` × `v` metres of surface. */
  setTileMetres(u: number, v: number): void
  dispose(): void
}

export interface MaterialProvider {
  /** `manifest`: the package's manifest, drawn by the page (approximate). `adapter`: rosetta's SceneAdapter. */
  kind: 'manifest' | 'adapter'
  materials: PackageMaterial[]
  /** How the shading is drawn, for the info panel. */
  shading(m: PackageMaterial): string
  /**
   * Builds `id` at quality `tier` (null: the smallest tier), decoding at most `maxPixels` (lib/materialLoad.ts
   * textureBudget). Throws a PackageError for what it can't show; given up on (`signal`), it frees what it made.
   */
  build(id: string, tier: string | null, opts: { signal: AbortSignal; anisotropy: number; maxPixels?: number }): Promise<BuiltMaterial>
}

/** OpenPBR's own defaults, for inputs a manifest leaves out. */
const OPENPBR_DEFAULTS = { base_color: [0.8, 0.8, 0.8], base_metalness: 0, specular_roughness: 0.3, specular_ior: 1.5, specular_weight: 1 }

/** Scalar inputs drawn through a node of three's physical material, by manifest input. */
const SCALAR_NODES: Record<string, keyof MeshPhysicalNodeMaterial> = {
  specular_roughness: 'roughnessNode',
  base_metalness: 'metalnessNode',
  opacity: 'opacityNode',
  ambient_occlusion: 'aoNode',
  specular_weight: 'specularIntensityNode',
  coat_weight: 'clearcoatNode',
  coat_roughness: 'clearcoatRoughnessNode',
  transmission_weight: 'transmissionNode',
  transmission_thickness: 'thicknessNode',
  fuzz_roughness: 'sheenRoughnessNode',
}

/** The same inputs as plain material values, for constants. */
const SCALAR_VALUES: Record<string, string> = {
  specular_roughness: 'roughness',
  base_metalness: 'metalness',
  opacity: 'opacity',
  specular_weight: 'specularIntensity',
  specular_ior: 'ior',
  coat_weight: 'clearcoat',
  coat_roughness: 'clearcoatRoughness',
  transmission_weight: 'transmission',
  transmission_thickness: 'thickness',
  fuzz_weight: 'sheen',
  fuzz_roughness: 'sheenRoughness',
}

/** A library package (its root layer already read by the probe): its manifest's materials, built from its textures. */
export async function manifestProvider(src: ByteSource, probe: PackageProbe, signal: AbortSignal): Promise<MaterialProvider> {
  const manifest = parseManifest(probe.layer)
  const materials = packageMaterials(manifest, layerTiling(probe.layer))
  // The probe read the zip directory already (nothing is read twice).
  const entries = probe.entries
  if (signal.aborted) throw new DOMException('Aborted', 'AbortError')
  return {
    kind: 'manifest',
    materials,
    shading: (m) => (SUPPORTED_MODELS.has(m.model) ? `${modelLabel(m.model)}, approximated with three’s physical material` : `${modelLabel(m.model)} (not supported)`),
    async build(id, tier, { signal, anisotropy, maxPixels = Infinity }) {
      const m = materials.find((x) => x.id === id)
      if (!m) throw new PackageError('package.material_unknown', `The package has no material “${id}”.`)
      if (!SUPPORTED_MODELS.has(m.model)) {
        throw new PackageError('package.model_unsupported', `Its shading model “${m.model}” isn’t one this preview can show (it shows OpenPBR).`)
      }
      const order = qualityTiers(m)
      const sizes: BuiltMaterial['sizes'] = new Map()
      const missing: string[] = []
      /** Every texture made, kept as soon as it exists: all of them are freed if the build is given up on. */
      const textures: Texture[] = []
      for (const t of m.textures.slice(MAX_TEXTURES)) missing.push(`${label(t)} (more than ${MAX_TEXTURES} textures)`)
      const drawn = m.textures.slice(0, MAX_TEXTURES)
      // The quality that fits the device's budget; the counter holds the decoded total to it whatever the headers say.
      const fitted = fitTier(drawn, tier, order, maxPixels)
      const pixels = pixelCounter(maxPixels)
      // Settled, not Promise.all: one read aborting mustn't leave the others' textures unfreed.
      const settled = await Promise.allSettled(
        drawn.map(async (t) => {
          const want = chooseTier(t.tiers, fitted.tier, order)
          const entry = entries.get(want.path)
          if (!entry) {
            missing.push(`${label(t)} (${want.key}) isn’t in the package`)
            return null
          }
          const side = tierSide(want)
          if (entry.compressedSize > entryBudget(side)) {
            missing.push(`${label(t)} (${want.key}) is too big to read for its size`)
            return null
          }
          try {
            const bytes = await readEntry(src, entry, signal, entryBudget(side))
            if (signal.aborted) throw new DOMException('Aborted', 'AbortError')
            const tex = await decodeTexture(bytes, want.mediaType, t, pixels)
            textures.push(tex)
            if (signal.aborted) throw new DOMException('Aborted', 'AbortError')
            tex.anisotropy = anisotropy
            const image = tex.image as { width: number; height: number }
            sizes.set(t.input, { width: image.width, height: image.height, tier: want.key })
            return { t, tex }
          } catch (e) {
            if (signal.aborted) throw e
            missing.push(e instanceof PackageError && e.code === 'package.texture_budget' ? `${label(t)} (${want.key}) is past this device’s texture budget` : `${label(t)} (${want.key}) wouldn’t decode`)
            return null
          }
        }),
      )
      if (signal.aborted) {
        for (const t of textures) disposeTexture(t)
        throw new DOMException('Aborted', 'AbortError')
      }
      const decoded = settled.map((s) => (s.status === 'fulfilled' ? s.value : null))
      if (m.textures.length && decoded.every((d) => !d) && !Object.keys(m.constants).length) {
        throw new PackageError('package.textures_missing', `None of its textures could be read: ${missing.join('; ')}.`)
      }
      const { material, tileScale, undrawn } = openPbrMaterial(m, decoded.filter((d): d is { t: PackageTexture; tex: Texture } => !!d))
      return {
        material,
        tier: fitted.tier,
        capped: fitted.capped,
        sizes,
        missing,
        undrawn,
        setTileMetres: (u, v) => {
          tileScale.value.set(1 / u, 1 / v)
        },
        dispose: () => {
          material.dispose()
          for (const t of textures) disposeTexture(t)
        },
      }
    },
  }
}

function label(t: PackageTexture): string {
  return t.input.replace(/_/g, ' ')
}

/** Textures one material may draw (OpenPBR has about a dozen texturable inputs). */
export const MAX_TEXTURES = 16

/** The most an image of `side` × `side` may take in the package: 16-bit RGBA uncompressed and some, at most MAX_ENTRY. */
export function entryBudget(side: number): number {
  return Math.min(MAX_ENTRY, side * side * 8 + 1024 * 1024)
}

/** An image's pixel size from its header (PNG, JPEG, WebP), without decoding it; null when it can't tell. */
export function imageSize(b: Uint8Array): { width: number; height: number } | null {
  const v = new DataView(b.buffer, b.byteOffset, b.byteLength)
  // PNG: IHDR right after the signature.
  if (b.length >= 24 && v.getUint32(0) === 0x89504e47 && v.getUint32(12) === 0x49484452) return { width: v.getUint32(16), height: v.getUint32(20) }
  // JPEG: the first start-of-frame marker.
  if (b.length >= 4 && v.getUint16(0) === 0xffd8) {
    let at = 2
    while (at + 9 < b.length) {
      if (b[at] !== 0xff) return null
      const marker = b[at + 1]!
      if (marker === 0xff) {
        at++
        continue
      }
      const len = v.getUint16(at + 2)
      if (marker >= 0xc0 && marker <= 0xcf && marker !== 0xc4 && marker !== 0xc8 && marker !== 0xcc) return { width: v.getUint16(at + 7), height: v.getUint16(at + 5) }
      at += 2 + len
    }
    return null
  }
  // WebP: RIFF….WEBP then VP8 / VP8L / VP8X.
  if (b.length >= 30 && v.getUint32(0) === 0x52494646 && v.getUint32(8) === 0x57454250) {
    const chunk = String.fromCharCode(b[12]!, b[13]!, b[14]!, b[15]!)
    if (chunk === 'VP8X') return { width: 1 + (b[24]! | (b[25]! << 8) | (b[26]! << 16)), height: 1 + (b[27]! | (b[28]! << 8) | (b[29]! << 16)) }
    if (chunk === 'VP8L') {
      const bits = v.getUint32(21, true)
      return { width: (bits & 0x3fff) + 1, height: ((bits >> 14) & 0x3fff) + 1 }
    }
    if (chunk === 'VP8 ') return { width: v.getUint16(26, true) & 0x3fff, height: v.getUint16(28, true) & 0x3fff }
  }
  return null
}

/** Frees a texture and its decoded image (if it never reached the GPU, where onUpdate closes it). */
function disposeTexture(t: Texture): void {
  t.dispose()
  ;(t.image as ImageBitmap | null)?.close?.()
}

/**
 * The box projection in the shader, as lib/materialPreview.ts boxFrame / boxUv / boxWeights / boxNormal describe it
 * (and test): per axis, world metres × `scale` (1 / tile metres) as uv, blended by |n|⁴.
 */
const tileScaleUniform = () => uniform(new Vector2(1, 1))
type TileScale = ReturnType<typeof tileScaleUniform>

function boxProjection(scale: TileScale) {
  const ng = normalWorldGeometry.normalize()
  const p = positionWorld
  const sx = select(ng.x.greaterThanEqual(0), float(1), float(-1))
  const sy = select(ng.y.greaterThanEqual(0), float(1), float(-1))
  const sz = select(ng.z.greaterThanEqual(0), float(1), float(-1))
  const uvs = [vec2(p.z.mul(sx).negate(), p.y).mul(scale), vec2(p.x, p.z.mul(sy).negate()).mul(scale), vec2(p.x.mul(sz), p.y).mul(scale)] as const
  const w4 = pow(abs(ng), vec3(4))
  const w = w4.div(w4.x.add(w4.y).add(w4.z))
  const sample = (tex: Texture) =>
    texture(tex, uvs[0])
      .mul(w.x)
      .add(texture(tex, uvs[1]).mul(w.y))
      .add(texture(tex, uvs[2]).mul(w.z))
  /** The view-space normal from a tangent-space map (green up when `green` is 1, down when −1), whiteout-blended. */
  const normal = (tex: Texture, green: number) => {
    const unpack = (i: 0 | 1 | 2) => {
      const s = texture(tex, uvs[i]).xyz.mul(2).sub(1)
      return vec3(s.x, s.y.mul(green), s.z)
    }
    const frames = [
      { t: vec3(0, 0, sx.negate()), b: vec3(0, 1, 0), n: vec3(sx, 0, 0), wi: w.x },
      { t: vec3(1, 0, 0), b: vec3(0, 0, sy.negate()), n: vec3(0, sy, 0), wi: w.y },
      { t: vec3(sz, 0, 0), b: vec3(0, 1, 0), n: vec3(0, 0, sz), wi: w.z },
    ]
    const parts = frames.map(({ t, b, n, wi }, i) => {
      const s = unpack(i as 0 | 1 | 2)
      return ng.add(t.mul(s.x)).add(b.mul(s.y)).add(n.mul(s.z.sub(1).mul(dot(ng, n)))).mul(wi)
    })
    const world = parts[0]!.add(parts[1]!).add(parts[2]!).normalize()
    return transformDirection(world, cameraViewMatrix)
  }
  return { sample, normal }
}

/**
 * OpenPBR inputs on three's physical material: constants as values, textures box-projected in world metres (the
 * returned `tileScale` is 1 / the tile's metres) and read from their channel.
 */
export function openPbrMaterial(
  m: PackageMaterial,
  maps: { t: PackageTexture; tex: Texture }[],
): { material: MeshPhysicalNodeMaterial; tileScale: TileScale; undrawn: string[] } {
  const tileScale = tileScaleUniform()
  const box = boxProjection(tileScale)
  const undrawn: string[] = []
  const mat = new MeshPhysicalNodeMaterial()
  mat.name = m.name
  const c: Record<string, number | number[]> = { ...OPENPBR_DEFAULTS, ...m.constants }
  const bc = c.base_color!
  mat.color = Array.isArray(bc) ? new Color(bc[0] ?? 0.8, bc[1] ?? 0.8, bc[2] ?? 0.8) : new Color(bc, bc, bc)
  const values = mat as unknown as Record<string, number>
  for (const [input, value] of Object.entries(c)) {
    const prop = SCALAR_VALUES[input]
    if (prop && typeof value === 'number') values[prop] = value
  }
  if (typeof c.emission_color !== 'undefined') {
    const e = c.emission_color
    mat.emissive = Array.isArray(e) ? new Color(e[0] ?? 0, e[1] ?? 0, e[2] ?? 0) : new Color(e, e, e)
  }
  if (typeof c.opacity === 'number' && c.opacity < 1) mat.transparent = true
  const nodes = mat as unknown as Record<string, unknown>
  for (const { t, tex } of maps) {
    switch (t.input) {
      case 'base_color':
        mat.colorNode = box.sample(tex)
        break
      case 'normal':
        // Green up is three's (OpenGL) convention; DirectX maps flip it.
        mat.normalNode = box.normal(tex, t.normalGreen === 'down' ? -1 : 1)
        break
      case 'height':
      case 'bump':
        undrawn.push(`${t.input} (not drawn on the box projection)`)
        break
      case 'emission_color':
        mat.emissiveNode = box.sample(tex).rgb
        break
      default: {
        const prop = SCALAR_NODES[t.input]
        if (!prop) break
        const sample = box.sample(tex)
        const ch = t.channel === 'g' ? sample.g : t.channel === 'b' ? sample.b : t.channel === 'a' ? sample.a : sample.r
        nodes[prop] = prop === 'opacityNode' && typeof c.opacity === 'number' ? ch.mul(float(c.opacity)) : ch
        if (t.input === 'opacity') mat.transparent = true
      }
    }
  }
  mat.needsUpdate = true
  return { material: mat, tileScale, undrawn }
}

/** An image entry as a three texture: USD's st has its origin bottom-left, so rows flip; colour as the manifest says. */
async function decodeTexture(bytes: Uint8Array, mediaType: string | null, t: PackageTexture, pixels: ReturnType<typeof pixelCounter>): Promise<Texture> {
  // Too big to decode: refused from its header, before any pixels are made.
  const head = imageSize(bytes)
  if (head && (head.width > MAX_TEXTURE_SIDE || head.height > MAX_TEXTURE_SIDE || !head.width || !head.height)) {
    throw new PackageError('package.texture_too_big', `${label(t)} is ${head.width} × ${head.height}; this preview reads up to ${MAX_TEXTURE_SIDE}.`)
  }
  const overBudget = () => new PackageError('package.texture_budget', `${label(t)} is past this device’s texture budget.`)
  // Its pixels are counted against the material's budget before they're made (from the header when it has one).
  const counted = head ? head.width * head.height : 0
  if (head && !pixels.take(counted)) throw overBudget()
  const blob = new Blob([bytes as BlobPart], mediaType ? { type: mediaType } : undefined)
  let bitmap: ImageBitmap
  try {
    bitmap = await createImageBitmap(blob, { imageOrientation: 'flipY', premultiplyAlpha: 'none', colorSpaceConversion: 'none' })
  } catch (e) {
    pixels.give(counted)
    throw e
  }
  if (bitmap.width > MAX_TEXTURE_SIDE || bitmap.height > MAX_TEXTURE_SIDE) {
    bitmap.close()
    pixels.give(counted)
    throw new PackageError('package.texture_too_big', `${label(t)} is ${bitmap.width} × ${bitmap.height}; this preview reads up to ${MAX_TEXTURE_SIDE}.`)
  }
  // No header to tell from (or one that lied): counted as decoded, and dropped when it doesn't fit.
  const actual = bitmap.width * bitmap.height
  if (actual !== counted) {
    pixels.give(counted)
    if (!pixels.take(actual)) {
      bitmap.close()
      throw overBudget()
    }
  }
  const tex = new Texture(bitmap)
  // The pixels live on the GPU once uploaded: the decoded copy goes then.
  tex.onUpdate = () => {
    tex.onUpdate = null
    bitmap.close()
  }
  tex.flipY = false
  tex.wrapS = tex.wrapT = RepeatWrapping
  // Mipmapped (and anisotropic, set by the caller) so the surface doesn't shimmer or smear at grazing angles.
  tex.generateMipmaps = true
  tex.minFilter = LinearMipmapLinearFilter
  tex.colorSpace = t.colorSpace === 'srgb' && (t.slot === 'baseColor' || t.slot === 'emission') ? SRGBColorSpace : NoColorSpace
  tex.name = t.input
  tex.needsUpdate = true
  return tex
}

/**
 * TODO(rosetta materials:"all"): rosetta is adding an opt-in openScene request that streams every material of a
 * mesh-less stage into SceneAdapter.materials (with textures via texturesReady, MDL records in materialSources). When
 * a pin has it, this provider builds from `adapter.materials.get(id)` (and lib/mdlLive.ts swaps MDL in, as the 3D
 * viewer does), and stages without a manifest (UsdPreviewSurface, OmniPBR) can open here too. Not wired, not tested.
 */
export function adapterProvider(): MaterialProvider {
  throw new PackageError('package.adapter_unavailable', 'The pinned 3D reader can’t stream the materials of a stage without meshes yet.')
}
