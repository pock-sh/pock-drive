// Live MDL in the 3D viewer: where the Omni core modules are served, and the
// one URL space the MDL compiler resolves in. Rosetta hands each MDL material's
// UsdShade record (`mdlRecord`); mdl-web compiles it in a Web Worker. Its
// modules and textures come through the same drive files the scene came from
// (`drive://ns/<namespace path>`), the core modules from our own origin, and
// vMaterials from the public URLs the records carry; `omniverse://` modules are
// declined like any other unknown URL. No React and no browser globals at
// import: vite.config.ts imports this file too.

import pin from '../../vendor/mdl-web/PROVENANCE.json'
import type { MdlShaderRecord } from '../../vendor/rosetta/js/src/index.js'

/** Where the BSD-3 Omni core modules (vendor/mdl-web omni-core tarball) are served. */
export const MDL_OMNI_CORE_BASE = `/assets/mdl-omni-core-${pin.tag.replace(/^v/, '')}/`

/** The drive files namespace as URLs the MDL resolver can compose relative paths in. */
export const DRIVE_NS = 'drive://ns/'

/** The stage's location for record asset paths (anchored to the root stage). */
export function stageLocation(sourcePath: string): string {
  return DRIVE_NS + sourcePath.split('/').map(encodeURIComponent).join('/')
}

/**
 * Image formats mdl-web's texture loader decodes (createImageBitmap's, plus HDR, EXR and TGA; KTX2 and DDS BC1–7 by
 * signature, since 0.1.8). Not TIFF.
 */
export const MDL_TEXTURE_FORMATS = new Set(['png', 'jpg', 'jpeg', 'webp', 'gif', 'bmp', 'avif', 'hdr', 'exr', 'tga', 'ktx2', 'dds'])

const relativePath = (p: string) => !!p && !/^[a-z][a-z\d+.-]*:/i.test(p) && !p.startsWith('/') && !/^[a-z]:[/\\]/i.test(p)
const nsLocation = (p: string) => DRIVE_NS + p.split('/').map(encodeURIComponent).join('/')

/**
 * The record with its texture paths where mdl-web finds them. rosetta roots a texture's path at the namespace root:
 * `resolvedPath` (a texture authored in the root layer, whose `value` stays as authored), or `value` itself (one
 * authored in another layer: `Corpus/x/SubUSDs/textures/a.dds` for a stage at `Corpus/x/`). mdl-web prefers
 * resolvedPath and composes a relative one against the stage's folder, which would name the folder twice: each
 * becomes an absolute `drive://ns/` location. A value with no resolvedPath that doesn't start with the stage's folder
 * is stage-relative and stays.
 */
export function mdlRecordForDrive(record: MdlShaderRecord, sourcePath: string | null): MdlShaderRecord {
  if (!sourcePath) return record
  const folder = sourcePath.includes('/') ? sourcePath.slice(0, sourcePath.lastIndexOf('/') + 1) : ''
  let inputs: MdlShaderRecord['inputs'] | null = null
  for (const [name, input] of Object.entries(record.inputs ?? {})) {
    if (input?.type !== 'asset') continue
    const value = typeof input.value === 'string' ? input.value : ''
    const rooted = input.resolvedPath && relativePath(input.resolvedPath) ? input.resolvedPath : !input.resolvedPath && folder && relativePath(value) && value.startsWith(folder) ? value : null
    if (!rooted) continue
    inputs ??= { ...record.inputs }
    inputs[name] = { ...input, resolvedPath: nsLocation(rooted) }
  }
  return inputs ? { ...record, inputs } : record
}

/**
 * What of the record's textures live MDL can't draw (empty: all of it): formats mdl-web can't decode, and
 * `unresolved` for a texture input connected elsewhere (a material interface, a node graph) that the record carries
 * no value for (Marbles' OmniPBR materials): compiled, it would draw untextured where rosetta's material has the
 * textures.
 */
export function mdlUndecodable(record: MdlShaderRecord): string[] {
  const out = new Set<string>()
  for (const input of Object.values(record.inputs ?? {})) {
    if (input?.type === 'asset' && input.connected && (typeof input.value !== 'string' || !input.value)) {
      out.add('unresolved')
      continue
    }
    if (input?.type !== 'asset' || typeof input.value !== 'string' || !input.value) continue
    const ext = (input.resolvedPath || input.value).split(/[?#]/)[0]!.split('.').pop()!.toLowerCase()
    if (!MDL_TEXTURE_FORMATS.has(ext)) out.add(ext)
  }
  return [...out]
}

/** Where NVIDIA's MDL library (vMaterials, the Kit materials) sits on its public content host. */
export const MDL_PUBLIC_ROOT = 'https://omniverse-content-production.s3-us-west-2.amazonaws.com/Materials/'

/**
 * MDL search roots, first match wins: the Omni core modules from our origin, then the stage's own folder
 * (collected dependencies) and its namespace root (record paths are rooted
 * there). Misses are cached for the open, so each module costs each root one
 * lookup at most. NVIDIA's public content is never a search root: the
 * compiler joins every path it looks up onto every root, which would send the
 * project's own paths to NVIDIA's host. Public URLs a record names are still
 * fetched (MDL_PUBLIC_ROOT).
 */
export function mdlSearchPaths(origin: string, sourcePath: string | null): string[] {
  const roots = [`${origin}${MDL_OMNI_CORE_BASE}Base/`, `${origin}${MDL_OMNI_CORE_BASE}mdl/`]
  if (sourcePath) roots.push(new URL('.', stageLocation(sourcePath)).href, DRIVE_NS)
  return roots
}

/**
 * Hosts whose MDL modules and textures the viewer fetches itself (CORS-readable, no credentials): our own
 * origin's core modules, and NVIDIA's public content (vMaterials). Anything else is declined.
 */
export const MDL_PUBLIC_HOSTS = [/^omniverse-content-production\.s3[.-]us-west-2\.amazonaws\.com$/, /^omniverse-content-production\.s3\.amazonaws\.com$/]

export type MdlLocation =
  | { kind: 'drive'; path: string }
  | { kind: 'fetch'; url: string; source: 'origin' | 'public' }
  | { kind: 'decline' }

/**
 * Where an MDL module or texture the compiler asks for comes from. A
 * namespace path is a drive path; any other URL (`omniverse://` included) is
 * declined unless it's one the viewer fetches itself (MDL_PUBLIC_HOSTS, our
 * own core modules).
 */
export function mdlLocation(location: string, origin: string): MdlLocation {
  if (location.startsWith(DRIVE_NS)) {
    const path = location.slice(DRIVE_NS.length).split(/[?#]/)[0]!.split('/').map(safeDecode).join('/')
    return path && !path.split('/').some((s) => s === '..' || s === '.') ? { kind: 'drive', path } : { kind: 'decline' }
  }
  let url: URL
  try {
    url = new URL(location)
  } catch {
    return { kind: 'decline' }
  }
  if (url.origin === origin && url.pathname.startsWith(MDL_OMNI_CORE_BASE)) return { kind: 'fetch', url: url.href, source: 'origin' }
  if (url.protocol === 'https:' && MDL_PUBLIC_HOSTS.some((h) => h.test(url.hostname))) return { kind: 'fetch', url: url.href, source: 'public' }
  return { kind: 'decline' }
}

function safeDecode(s: string): string {
  try {
    return decodeURIComponent(s)
  } catch {
    return s
  }
}
