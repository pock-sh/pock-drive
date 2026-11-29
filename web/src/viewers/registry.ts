import { matchTarget } from '../extensions/match'
import type { ViewerDefinition, ViewerFile } from './types'

// The viewer registry: definitions in, ranked candidates for a file out.
// Pure and synchronous; the host (ViewerHost.tsx) does the rest.

export interface Resolution {
  /** Matching viewers allowed here, best first. */
  candidates: ViewerDefinition[]
  /** A viewer that would rank first needs the file's signature, which isn't known yet. */
  needsSignature: boolean
}

export interface ResolveOptions {
  /** Ids switched off by the operator (DRIVE_VIEWERS_DISABLED). */
  disabled?: readonly string[]
}

export interface ViewerRegistry {
  /** Returns a function that removes it again (tests). */
  register<S>(def: ViewerDefinition<S>): () => void
  all(): readonly ViewerDefinition[]
  get(id: string): ViewerDefinition | undefined
  resolve(file: ViewerFile, opts?: ResolveOptions): Resolution
}

const ID = /^[a-z][a-z0-9-]*(\.[a-z0-9-]+)+$/

/** Is this definition allowed for this file at all (surface, size, feature, kill switch)? */
export function allowedHere(def: ViewerDefinition, file: ViewerFile, opts: ResolveOptions = {}): boolean {
  if (def.surfaces && !def.surfaces.includes(file.surface)) return false
  if (!file.large && def.small === 'skip') return false
  if (def.capabilities?.needs === 'databases' && !file.features.databases) return false
  if (opts.disabled?.includes(def.id)) return false
  return true
}

export function createViewerRegistry(): ViewerRegistry {
  const defs: ViewerDefinition[] = []
  return {
    register(def) {
      const d = def as ViewerDefinition
      if (!ID.test(d.id)) throw new Error(`viewer id "${d.id}" must look like vendor.name`)
      if (defs.some((x) => x.id === d.id)) throw new Error(`viewer "${d.id}" is registered twice`)
      if (!d.component === !d.load) throw new Error(`viewer "${d.id}" needs exactly one of component and load`)
      if (!Number.isFinite(d.priority)) throw new Error(`viewer "${d.id}" needs a priority`)
      defs.push(d)
      return () => {
        const i = defs.indexOf(d)
        if (i >= 0) defs.splice(i, 1)
      }
    },
    all: () => defs,
    get: (id) => defs.find((d) => d.id === id),
    resolve(file, opts = {}) {
      const matched: ViewerDefinition[] = []
      let pendingTop = -Infinity
      for (const d of defs) {
        if (!allowedHere(d, file, opts)) continue
        const r = matchTarget(d.match, file)
        if (r === 'yes') matched.push(d)
        else if (r === 'pending') pendingTop = Math.max(pendingTop, d.priority)
      }
      // Stable: equal priorities keep registration order.
      const candidates = matched.map((d, i) => ({ d, i })).sort((a, b) => b.d.priority - a.d.priority || a.i - b.i).map((x) => x.d)
      const best = candidates[0]?.priority ?? -Infinity
      return { candidates, needsSignature: pendingTop > best }
    },
  }
}
