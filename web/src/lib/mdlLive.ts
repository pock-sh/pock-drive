// Live MDL for a streamed rosetta scene: every material rosetta read with an
// MDL shader record (`mdlRecord`) is compiled by mdl-web in a Web Worker and
// swapped in for rosetta's approximate material once ready, never blocking the
// first picture (constants first, textures after). Modules and textures come
// through the drive with the viewer's access, the Omni core modules from our
// origin, vMaterials from NVIDIA's public content. Browser only; loaded with
// the viewer.

import { createCompilerWorker, type CompilerWorker } from '@mdl-web/core'
// The compiler's worker, bundled as its own module (mdl-web's default `new URL('./worker.js')` isn't one Vite can see).
import mdlWorkerUrl from '@mdl-web/core/worker?worker&url'
import { createMdlMaterial, type MdlMaterialHandle } from '@mdl-web/three'
import { Mesh, type Material, type Object3D, type WebGPURenderer } from 'three/webgpu'
import type { MdlShaderRecord } from '../../vendor/rosetta/js/src/index.js'
import { mdlLocation, mdlRecordForDrive, mdlSearchPaths, mdlUndecodable, stageLocation } from './mdl'

export interface LiveMdlOptions {
  root: Object3D
  renderer: WebGPURenderer
  /** The stage's namespace path (rosetta's sourcePath); null when it opened on its own. */
  sourcePath: string | null
  /** Bytes by namespace path (lib/rosettaHost.sceneResolver), or null to decline. */
  driveBytes: (path: string) => Promise<Uint8Array | null>
  signal: AbortSignal
  /** A material changed on screen: redraw. */
  onChange: () => void
  /** rosetta's own textures applied (SceneAdapter.texturesReady), for materials whose textures MDL can't decode. */
  texturesReady?: Promise<unknown> | null
}

export interface LiveMdlReport {
  /** Distinct MDL materials (record and side) in the scene. */
  materials: number
  /** Swapped in (constants or better). */
  compiled: number
  /** Kept the approximate material: compile failed. */
  failed: number
  /** Left to rosetta's material: textures in a format live MDL can't decode (DDS…), which rosetta drew. */
  rosetta?: number
  /** Time from start to the last swap, and to the last textured material. */
  firstMs?: number
  compiledMs?: number
  texturedMs?: number
  /** Failure and diagnostic codes, by count. */
  codes: Record<string, number>
  /** Modules and textures the compiler asked for, by where they came from. */
  loads: Record<string, number>
  /** Each MDL module read, and which source served it: `public`, `origin` or `drive`. */
  modules?: Record<string, MdlSource>
}

export type MdlSource = 'public' | 'origin' | 'drive'

interface Target {
  record: MdlShaderRecord
  side: Material['side']
  meshes: Mesh[]
}

/** Materials compiled at once: they share one compiler worker and the texture decode pool. */
const CONCURRENCY = 3

/** Starts compiling; resolves with the report once every material is settled. dispose() stops and frees everything. */
export function liveMdl(o: LiveMdlOptions): { done: Promise<LiveMdlReport>; dispose: () => void } {
  const handles: MdlMaterialHandle[] = []
  let compiler: CompilerWorker | null = null
  let disposed = false
  const report: LiveMdlReport = { materials: 0, compiled: 0, failed: 0, codes: {}, loads: {}, modules: {} }
  const count = (bag: Record<string, number>, key: string) => (bag[key] = (bag[key] ?? 0) + 1)

  const done = (async () => {
    // Paths as mdl-web finds them. A material with textures MDL can't decode (DDS…) waits for rosetta's textures.
    const targets: Target[] = []
    const later: Target[] = []
    for (const t of collect(o.root)) {
      const target = { ...t, record: mdlRecordForDrive(t.record, o.sourcePath) }
      const undecodable = mdlUndecodable(target.record)
      for (const ext of undecodable) count(report.codes, ext === 'unresolved' ? 'mdl.texture_unresolved' : `mdl.texture_format:${ext}`)
      ;(undecodable.length ? later : targets).push(target)
    }
    report.materials = targets.length + later.length
    if (!report.materials) return report
    const started = performance.now()
    const origin = location.origin
    const created = await createCompilerWorker({
      workerUrl: mdlWorkerUrl,
      resolve: async (loc: string) => {
        const where = mdlLocation(loc, origin)
        count(report.loads, where.kind)
        const served = (source: MdlSource, bytes: Uint8Array | null) => {
          if (bytes && /\.mdl$/i.test(loc.split(/[?#]/)[0]!)) report.modules![loc] = source
          return bytes
        }
        if (where.kind === 'drive') return served('drive', await o.driveBytes(where.path))
        if (where.kind === 'decline') return null
        // A module or texture that can't be fetched is missing (the material keeps its approximation), not an error.
        try {
          const r = await fetch(where.url, { signal: o.signal, credentials: 'omit' })
          return served(where.source, r.ok ? new Uint8Array(await r.arrayBuffer()) : null)
        } catch (e) {
          if (o.signal.aborted) throw e
          return null
        }
      },
      resolverOptions: { searchPaths: mdlSearchPaths(origin, o.sourcePath), signal: o.signal },
    })
    // Closed while the compiler was starting: dispose() found nothing to free, so free it here.
    if (disposed) {
      created.dispose()
      return report
    }
    compiler = created
    const stage = o.sourcePath ? stageLocation(o.sourcePath) : undefined
    const queue = [...targets]
    const textured: Promise<void>[] = []
    const work = async () => {
      for (let t = queue.shift(); t && !disposed; t = queue.shift()) {
        const target = t
        const apply = (material: Material) => {
          material.side = target.side
          for (const mesh of target.meshes) mesh.material = material
          o.onChange()
        }
        try {
          const handle = await createMdlMaterial(target.record as never, {
            compiler: compiler!,
            renderer: o.renderer,
            stageLocation: stage,
            progressive: true,
            signal: o.signal,
            onRecompile: (h) => apply(h.material as Material),
          })
          if (disposed) {
            handle.dispose()
            return
          }
          handles.push(handle)
          apply(handle.material as Material)
          report.compiled++
          report.firstMs ??= Math.round(performance.now() - started)
          for (const d of handle.diagnostics) count(report.codes, d.code)
          textured.push(handle.ready.then(() => void (report.texturedMs = Math.round(performance.now() - started))).catch(() => {}))
        } catch (e) {
          if (o.signal.aborted || disposed) return
          report.failed++
          const diagnostics = (e as { diagnostics?: { code: string }[] }).diagnostics
          if (diagnostics?.length) for (const d of diagnostics) count(report.codes, d.code)
          else count(report.codes, 'mdl.compile_failed')
        }
      }
    }
    await Promise.all(Array.from({ length: Math.min(CONCURRENCY, targets.length) }, work))
    if (later.length && !disposed) {
      // rosetta's material stays where it drew those textures; where it couldn't either, MDL's untextured one is
      // still the better look (its constants and lighting).
      await Promise.resolve(o.texturesReady).catch(() => {})
      for (const t of later) {
        if (rosettaTextured(t)) {
          report.rosetta = (report.rosetta ?? 0) + 1
          report.materials--
        } else queue.push(t)
      }
      await Promise.all(Array.from({ length: Math.min(CONCURRENCY, queue.length) }, work))
    }
    report.compiledMs = Math.round(performance.now() - started)
    await Promise.all(textured)
    return report
  })()

  return {
    done,
    dispose: () => {
      disposed = true
      for (const h of handles) h.dispose()
      handles.length = 0
      compiler?.dispose()
      compiler = null
    },
  }
}

/** rosetta's material on the target's meshes has a texture applied. */
function rosettaTextured(t: Target): boolean {
  const m = t.meshes[0]?.material as Partial<Record<'map' | 'normalMap' | 'roughnessMap' | 'metalnessMap' | 'emissiveMap' | 'aoMap' | 'alphaMap', unknown>> | undefined
  return !!m && !!(m.map || m.normalMap || m.roughnessMap || m.metalnessMap || m.emissiveMap || m.aoMap || m.alphaMap)
}

/** The scene's MDL materials: one target per record and side, with the meshes drawing it. */
function collect(root: Object3D): Target[] {
  const targets = new Map<string, Target>()
  root.traverse((o) => {
    if (!(o instanceof Mesh) || Array.isArray(o.material)) return
    const material = o.material as Material
    const record = (material.userData?.source as { mdlRecord?: MdlShaderRecord } | undefined)?.mdlRecord
    if (!record) return
    const key = `${material.side}:${JSON.stringify(record)}`
    let t = targets.get(key)
    if (!t) targets.set(key, (t = { record, side: material.side, meshes: [] }))
    t.meshes.push(o)
  })
  return [...targets.values()]
}
