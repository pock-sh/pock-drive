import { expect } from 'vitest'
import { bareMime } from '../extensions/match'
import { extension } from '../lib/format'
import { createViewerRegistry } from './registry'
import type { Signature, ViewerDefinition, ViewerFile } from './types'

// Test helpers for viewer definitions (docs/viewers.md, "Testing a viewer").

/** A file as a matcher sees it, from a name and a few overrides. */
export function fileFor(name: string, over: Partial<ViewerFile> & { mime?: string; signature?: Signature | null } = {}): ViewerFile {
  const mime = over.mime ?? ''
  return {
    kind: 'file',
    name,
    ext: extension(name),
    mime: bareMime(mime),
    rawMime: mime,
    size: 1000,
    surface: 'drive',
    large: true,
    features: {},
    textAvailable: true,
    hasDerivatives: true,
    ...over,
  }
}

/**
 * Checks a definition on its own: it registers (valid id, one of component/load,
 * a priority), every `matches` file matches it, and no `ignores` file does.
 */
export function assertViewer(def: ViewerDefinition, cases: { matches: ViewerFile[]; ignores: ViewerFile[] }): void {
  const reg = createViewerRegistry()
  reg.register(def)
  for (const f of cases.matches) expect(reg.resolve(f).candidates.map((d) => d.id), `${def.id} should match ${f.name}`).toEqual([def.id])
  for (const f of cases.ignores) expect(reg.resolve(f).candidates.map((d) => d.id), `${def.id} should ignore ${f.name}`).toEqual([])
}

/** A SQLite header with the given application id and user_version. */
export function sqliteHead(applicationId: number, userVersion: number, length = 100): Uint8Array<ArrayBuffer> {
  const b = new Uint8Array(new ArrayBuffer(length))
  const magic = 'SQLite format 3\0'
  for (let i = 0; i < magic.length && i < length; i++) b[i] = magic.charCodeAt(i)
  if (length >= 72) {
    const v = new DataView(b.buffer)
    v.setInt32(60, userVersion, false)
    v.setInt32(68, applicationId, false)
  }
  return b
}
