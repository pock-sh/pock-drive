// A USD stage's own lighting for the 3D viewer: its UsdLux DomeLight as the
// scene environment (realtime and Render both read scene.environment,
// environmentIntensity and environmentRotation). Stages without one keep the
// viewer's RoomEnvironment.
//
// Interim: rosetta's scene stream doesn't carry lights yet
// (~/rosetta-inbox/REQUEST-usdlux-dome.md), so the page asks rosetta's
// `prims` for the root layer's light prims in a worker of their own. Lights
// authored in sublayers, references or payloads aren't seen until the
// stream carries them.

import { kitToneMapping } from '@mdl-web/three'
import { CustomToneMapping, DataTexture, EquirectangularReflectionMapping, FloatType, Matrix4, Quaternion, RGBAFormat, SRGBColorSpace, Texture, Vector3, type WebGPURenderer } from 'three/webgpu'
import type { PrimRecord, PrimValue, PrimsOutput } from '../../vendor/rosetta/js/src/index.js'
import { loadRosettaWorkerClient } from './rosettaLoad'

/** UsdLux light types the root-layer query asks for (DomeLight_1: UsdLux 24.05+'s schema). */
export const LIGHT_TYPES = ['DomeLight', 'DomeLight_1', 'DistantLight']

/**
 * Environment intensity per unit of UsdLux radiance (intensity × 2^exposure): mdl-web's calibration against
 * Omniverse RTX (M5, mdl-web tests/visual), so a dome-lit stage reads as it does in Kit.
 */
export const DOME_CALIBRATION = 1.7305e-2

/**
 * Kit's camera exposure, k = 64 × (ISO/100) × exposure time / f-number² (the ×64: DOME_CALIBRATION is defined at
 * f/8, 1 s). Kit 110's defaults (f/5, 1/50 s, ISO 100, auto-exposure off) give 0.0512. A stage's own
 * rtx:post:tonemap settings are layer metadata rosetta's prims doesn't return (asked for in
 * ~/rosetta-inbox/REQUEST-usdlux-dome.md), so the defaults stand for now.
 */
export function kitExposure({ fNumber = 5, shutter = 50, iso = 100 }: { fNumber?: number; shutter?: number; iso?: number } = {}): number {
  return (64 * (iso / 100) * (1 / shutter)) / fNumber ** 2
}

/**
 * Kit's display transform (its `acesApproximation`, the Narkowicz fit; mdl-web's kitToneMapping, ΔE2000 ≈ 0.5 against
 * Kit) as the renderer's tone mapping: three's CustomToneMapping slot, at `toneMappingExposure` = kitExposure().
 * Render takes the same operator from mdl-web's presenter (`toneMapping: 'kit-aces'`, lib/pathtrace.ts).
 */
export function useKitToneMapping(renderer: WebGPURenderer): void {
  renderer.library.addToneMapping(kitToneMapping as never, CustomToneMapping)
  renderer.toneMapping = CustomToneMapping
  renderer.toneMappingExposure = kitExposure()
}

export interface StageDome {
  path: string
  /** `texture:file` as authored (resolved against the root layer by the caller); null: a uniform dome. */
  texture: string | null
  /** scene.environmentIntensity: intensity × 2^exposure × DOME_CALIBRATION. */
  intensity: number
  /** scene.environmentRotation, in the viewer's Y-up world and Kit's lat-long frame: [x, y, z, w]. */
  quaternion: [number, number, number, number]
  /** Seen by the camera (visibleInPrimaryRay, Kit's default true): the background; otherwise the background is black. */
  visible: boolean
  /** What the viewer can't show of it (an authored colour tint, colour temperature). */
  ignored: string[]
}

export type DomeOutcome = { dome: StageDome } | { dome: null; reason: string }

/** The input named `name`, preferring UsdLux's `inputs:` names over the legacy ones (the Astronaut's). */
function input(p: PrimRecord, name: string): PrimValue | undefined {
  return p.attributes?.[`inputs:${name}`] ?? p.attributes?.[name]
}

function num(v: PrimValue | undefined, fallback: number): number {
  return typeof v?.value === 'number' && Number.isFinite(v.value) ? v.value : fallback
}

/** USD Z-up stage space → the viewer's Y-up world (rosetta-three rotates a Z-up stage −90° about X). */
const Z_UP = new Quaternion().setFromAxisAngle(new Vector3(1, 0, 0), -Math.PI / 2)

/**
 * Kit's lat-long frame in three's equirectangular one, after the stage's turn into the viewer's Y-up world: Kit's
 * frame is (−X, Z, Y) in a Y-up scene (mdl-web's calibration, tools/reference/make-stage.mjs), which leaves a turn
 * about +Y on a Z-up stage. As mdl-web's exporter applies it (tests/visual/astronaut-export.py, dome_quaternion).
 */
const KIT_FRAME = {
  Z: new Quaternion().setFromAxisAngle(new Vector3(0, 1, 0), Math.PI),
  Y: new Quaternion().setFromAxisAngle(new Vector3(0, 1, 1).normalize(), Math.PI),
}

/** The stage's dome from its light prims, or why there's none to use. */
export function readDome(prims: readonly PrimRecord[], upAxis: 'Y' | 'Z'): DomeOutcome {
  const domes = prims.filter((p) => (p.typeName === 'DomeLight' || p.typeName === 'DomeLight_1') && p.attributes?.visibility?.value !== 'invisible')
  const p = domes[0]
  if (!p) return { dome: null, reason: 'none' }
  const format = input(p, 'texture:format')?.value
  if (typeof format === 'string' && format !== 'automatic' && format !== 'latlong') return { dome: null, reason: `texture_format:${format}` }
  const file = input(p, 'texture:file')?.value
  const ignored: string[] = []
  const color = input(p, 'color')?.value
  if (Array.isArray(color) && color.some((c) => c !== 1)) ignored.push('color')
  if (input(p, 'enableColorTemperature')?.value === true) ignored.push('colorTemperature')
  // UsdLux radiance: intensity × 2^exposure. normalize changes nothing for a dome (it has no size to divide by).
  const intensity = num(input(p, 'intensity'), 1) * 2 ** num(input(p, 'exposure'), 0) * DOME_CALIBRATION
  const q = new Quaternion()
  const m = p.worldTransform
  if (m?.length === 4) {
    // Rows acting on column vectors: Matrix4.set takes them row by row. Scale is dropped.
    new Matrix4().set(...(m.flat() as Parameters<Matrix4['set']>)).decompose(new Vector3(), q, new Vector3())
  }
  if (upAxis === 'Z') q.premultiply(Z_UP).multiply(Z_UP.clone().invert())
  q.multiply(KIT_FRAME[upAxis])
  return { dome: { path: p.path, texture: typeof file === 'string' && file ? file : null, intensity, quaternion: [q.x, q.y, q.z, q.w], visible: input(p, 'visibleInPrimaryRay')?.value !== false, ignored } }
}

/**
 * Whether the light query runs for a root layer of `bytes` (up to `max`, the device's ViewerBudget.maxLightQueryBytes),
 * or the room stays and why. The query opens the layer a second time in its own worker, so a big USDC root would
 * double the open's memory and CPU; bigger stages wait for rosetta to stream lights.
 */
export function rootLightsGate(bytes: number, max: number): { query: true } | { query: false; reason: string } {
  return bytes <= max ? { query: true } : { query: false, reason: 'root too large for prims query; awaiting streamed lights' }
}

/**
 * The root layer's light prims (`prims` in a worker of its own). The bytes stay the caller's: the worker gets its own
 * copy as the message is sent, as the scene stream's worker does (which keeps a reference to the caller's buffer).
 */
export async function rootLights(bytes: Uint8Array, name: string, signal: AbortSignal): Promise<PrimsOutput> {
  const { RosettaWorker } = await loadRosettaWorkerClient()
  const worker = await RosettaWorker.create()
  const stop = () => worker.terminate()
  if (signal.aborted) {
    stop()
    throw new DOMException('Aborted', 'AbortError')
  }
  signal.addEventListener('abort', stop, { once: true })
  try {
    const [out] = await worker.derive(
      bytes,
      { open: { name }, tasks: [{ op: 'prims', request: { where: { typeName: LIGHT_TYPES }, include: ['typeName', 'attributes', 'worldTransform'], allowPartial: true } }] },
      { transfer: false },
    )
    if (!out?.ok) throw new Error(out ? `${out.error.code}: ${out.error.message}` : 'no output')
    return JSON.parse(new TextDecoder().decode(out.bytes)) as PrimsOutput
  } finally {
    stop()
    signal.removeEventListener('abort', stop)
  }
}

/** The dome's lat-long image as an environment map (.hdr, .exr, or an 8-bit image; rows as three's loaders give them); a white one for a uniform dome. */
export async function domeTexture(bytes: Uint8Array | null, file: string | null): Promise<Texture> {
  let texture: Texture
  const ext = file?.split(/[?#]/)[0]!.split('.').pop()?.toLowerCase()
  if (!bytes) {
    texture = new DataTexture(new Float32Array(4 * 2).fill(1), 2, 1, RGBAFormat, FloatType)
  } else if (ext === 'hdr') {
    const { HDRLoader } = await import('three/examples/jsm/loaders/HDRLoader.js')
    const d = new HDRLoader().parse(bytes.buffer.slice(bytes.byteOffset, bytes.byteOffset + bytes.byteLength) as ArrayBuffer)
    texture = new DataTexture(d.data, d.width, d.height, RGBAFormat, d.type)
    texture.flipY = d.flipY ?? true
  } else if (ext === 'exr') {
    const { EXRLoader } = await import('three/examples/jsm/loaders/EXRLoader.js')
    const d = new EXRLoader().parse(bytes.buffer.slice(bytes.byteOffset, bytes.byteOffset + bytes.byteLength) as ArrayBuffer)
    texture = new DataTexture(d.data, d.width, d.height, d.format, d.type)
    texture.flipY = d.flipY ?? false
  } else {
    // As TextureLoader would load it.
    texture = new Texture(await createImageBitmap(new Blob([bytes as BlobPart])))
    texture.flipY = true
    texture.colorSpace = SRGBColorSpace
  }
  texture.mapping = EquirectangularReflectionMapping
  texture.needsUpdate = true
  return texture
}
