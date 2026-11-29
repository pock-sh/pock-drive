// Library material packages (usd-toolbox's `.usdz`, as the material library builds them), read in the page without rosetta: the
// pinned rosetta refuses them (the manifest string trips usd.text_token_limit, OpenPBR on the universal
// outputs:surface is usd.shader_unsupported, and a stage with no meshes is scene.empty). A package is a stored
// (uncompressed) zip whose root layer is `material.usda`; its `customLayerData.olsyn_manifestJson` lists each
// material's OpenPBR inputs, as constants or textures in resolution tiers (`preview` 512, `1k`, `2k`) at
// `textures/<sha256>.<ext>`, and its tile size in mm. Pure logic here (no fetches, no three): zip records, the USD
// string literal, the manifest and the choices made from it.

// ---------- zip (the parts a usdz uses: stored entries, no zip64) ----------

export interface ZipEntry {
  name: string
  /** 0 stored; anything else isn't a valid usdz entry. */
  method: number
  size: number
  compressedSize: number
  /** Where its local header starts. */
  offset: number
}

const LOCAL = 0x04034b50
const CENTRAL = 0x02014b50
const END = 0x06054b50

/** Bytes to read from the end of a zip to be sure of its end record (22 bytes plus a comment of up to 64 KiB). */
export const ZIP_TAIL = 22 + 0xffff

export class PackageError extends Error {
  constructor(
    readonly code: string,
    message: string,
  ) {
    super(message)
  }
}

function view(b: Uint8Array): DataView {
  return new DataView(b.buffer, b.byteOffset, b.byteLength)
}

const utf8 = new TextDecoder()

/** The end record in a zip's last bytes (`tail`, which ends at the end of the file). */
export function readEndRecord(tail: Uint8Array): { entries: number; cdSize: number; cdOffset: number } {
  const v = view(tail)
  for (let i = tail.length - 22; i >= 0; i--) {
    if (v.getUint32(i, true) !== END) continue
    const entries = v.getUint16(i + 10, true)
    const cdSize = v.getUint32(i + 12, true)
    const cdOffset = v.getUint32(i + 16, true)
    if (cdOffset === 0xffffffff || cdSize === 0xffffffff || entries === 0xffff) throw new PackageError('package.zip64', 'This package is a zip64 archive, which the preview can’t read.')
    return { entries, cdSize, cdOffset }
  }
  throw new PackageError('package.not_zip', 'This isn’t a readable USDZ package (no zip directory).')
}

/** The most entries a package's directory may list (the library's hold a few dozen: a layer, provenance, textures by tier). */
export const MAX_ZIP_ENTRIES = 4096
/** The most bytes its directory may be (46 bytes a record plus its name: 4096 records of names up to ~200 bytes). */
export const MAX_CENTRAL_DIRECTORY = 1024 * 1024
/** A directory record with no name. */
const CENTRAL_RECORD = 46

/**
 * Refuses a directory before it's fetched: more entries or bytes than a package has (MAX_ZIP_ENTRIES,
 * MAX_CENTRAL_DIRECTORY), fewer bytes than its entries need, or one that runs past the file (`fileSize`).
 */
export function checkCentralDirectory(end: { entries: number; cdSize: number; cdOffset: number }, fileSize: number): void {
  if (end.entries > MAX_ZIP_ENTRIES || end.cdSize > MAX_CENTRAL_DIRECTORY) {
    throw new PackageError('package.directory_too_big', `The package lists ${end.entries} files in ${end.cdSize} bytes, more than a material package holds.`)
  }
  if (end.cdSize < end.entries * CENTRAL_RECORD || end.cdOffset + end.cdSize > fileSize) {
    throw new PackageError('package.not_zip', 'This isn’t a readable USDZ package (its zip directory doesn’t fit the file).')
  }
}

/** The central directory's records (at most `maxEntries`). */
export function readCentralDirectory(cd: Uint8Array, maxEntries: number = MAX_ZIP_ENTRIES): ZipEntry[] {
  const v = view(cd)
  const out: ZipEntry[] = []
  let at = 0
  while (out.length < maxEntries && at + CENTRAL_RECORD <= cd.length && v.getUint32(at, true) === CENTRAL) {
    const nameLen = v.getUint16(at + 28, true)
    const extraLen = v.getUint16(at + 30, true)
    const commentLen = v.getUint16(at + 32, true)
    out.push({
      name: utf8.decode(cd.subarray(at + CENTRAL_RECORD, at + CENTRAL_RECORD + nameLen)),
      method: v.getUint16(at + 10, true),
      compressedSize: v.getUint32(at + 20, true),
      size: v.getUint32(at + 24, true),
      offset: v.getUint32(at + 42, true),
    })
    at += CENTRAL_RECORD + nameLen + extraLen + commentLen
  }
  return out
}

/** A local header at the start of `b`: the entry's name and where its data sits relative to the header. */
export function readLocalHeader(b: Uint8Array): { name: string; method: number; compressedSize: number; dataStart: number; dataEnd: number } | null {
  if (b.length < 30) return null
  const v = view(b)
  if (v.getUint32(0, true) !== LOCAL) return null
  const nameLen = v.getUint16(26, true)
  const extraLen = v.getUint16(28, true)
  if (b.length < 30 + nameLen) return null
  const compressedSize = v.getUint32(18, true)
  const dataStart = 30 + nameLen + extraLen
  return { name: utf8.decode(b.subarray(30, 30 + nameLen)), method: v.getUint16(8, true), compressedSize, dataStart, dataEnd: dataStart + compressedSize }
}

// ---------- the USD string literal ----------

const SIMPLE_ESCAPES: Record<string, string> = { n: '\n', t: '\t', r: '\r', a: '\x07', b: '\b', f: '\f', v: '\v', '\\': '\\', '"': '"', "'": "'", '?': '?' }

/**
 * The USD (Sdf text) string literal starting at `at`: '…', "…", '''…''' or """…""", with C escapes (\" \\ \n \t,
 * \xHH, octal). Bytes from \x and octal escapes are UTF-8, decoded as such. Returns the value and the index after it.
 */
export function readUsdString(text: string, at: number): { value: string; end: number } {
  const q = text[at]
  if (q !== '"' && q !== "'") throw new PackageError('package.layer_syntax', 'A USD string was expected.')
  const triple = text.startsWith(q.repeat(3), at)
  const close = triple ? q.repeat(3) : q
  let i = at + close.length
  let out = ''
  let bytes: number[] = []
  const flush = () => {
    if (bytes.length) out += utf8.decode(new Uint8Array(bytes))
    bytes = []
  }
  while (i < text.length) {
    if (text.startsWith(close, i)) {
      flush()
      return { value: out, end: i + close.length }
    }
    const c = text[i]!
    if (!triple && c === '\n') break
    if (c !== '\\') {
      flush()
      out += c
      i++
      continue
    }
    const e = text[i + 1]
    if (e === undefined) break
    if (e === 'x') {
      const hex = /^[0-9a-fA-F]{1,2}/.exec(text.slice(i + 2, i + 4))?.[0]
      if (!hex) throw new PackageError('package.layer_syntax', 'A USD string has a bad \\x escape.')
      bytes.push(parseInt(hex, 16))
      i += 2 + hex.length
      continue
    }
    if (/[0-7]/.test(e)) {
      const oct = /^[0-7]{1,3}/.exec(text.slice(i + 1, i + 4))![0]
      bytes.push(parseInt(oct, 8) & 0xff)
      i += 1 + oct.length
      continue
    }
    flush()
    out += SIMPLE_ESCAPES[e] ?? e
    i += 2
  }
  throw new PackageError('package.layer_syntax', 'A USD string isn’t closed.')
}

/** A `string <key> = "…"` value in a layer (the first one), or null. */
export function usdStringValue(text: string, key: string): string | null {
  const m = new RegExp(`\\bstring\\s+${key.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')}\\s*=\\s*`).exec(text)
  if (!m) return null
  return readUsdString(text, m.index + m[0].length).value
}

// ---------- telling a package from a stage ----------

/** Prims that draw something: a stage holding any is a model, whatever else it has. */
const GEOMETRY = /\bdef\s+(?:Mesh|Points|BasisCurves|NurbsCurves|HermiteCurves|NurbsPatch|TetMesh|PointInstancer|Cube|Sphere|Cylinder|Cylinder_1|Cone|Capsule|Capsule_1|Plane|Volume)\b/

/** Root layers bigger than this aren't a package's (its root layer is a few tens of KB). */
export const MAX_ROOT_LAYER = 4 * 1024 * 1024

/** Composition that brings in other layers (where geometry could be). */
const COMPOSES = /\b(?:subLayers|references|payload|payloads|inherits|specializes)\b|@[^@\n]*\.usd[acz]?(?:[?#][^@\n]*)?@/i

/** A USD layer by name (what a package must hold exactly one of). */
export const USD_LAYER = /\.usd[acz]?$/i

/**
 * Is this root layer a library material package's? Its manifest (`olsyn_manifestJson`), `defaultPrim = "Materials"`,
 * no geometry, and nothing composed in from another layer (sublayers, references, payloads, any `@….usd*@` path),
 * so what it draws is all here. Anything else opens as a model, as before.
 */
export function isMaterialPackageLayer(text: string): boolean {
  return /\bdefaultPrim\s*=\s*"Materials"/.test(text) && /\bstring\s+olsyn_manifestJson\s*=/.test(text) && !GEOMETRY.test(text) && !COMPOSES.test(text)
}

/** Other USD layers a package may carry beside its root (provenance), and how big each may be. */
export const MAX_SIDE_LAYERS = 4
export const MAX_SIDE_LAYER = 256 * 1024

/**
 * The package's USD layers other than its root, when they may be read to check them (stored, text, small, few); null
 * when they can't be (then it isn't treated as a package). The library's packages carry `provenance/provenance.usda`; the
 * root composes none of them, but each is still checked to draw nothing (sideLayerOk).
 */
export function sideLayers<E extends { name: string; method: number; compressedSize: number }>(entries: Iterable<E>, root: string): E[] | null {
  const out: E[] = []
  for (const e of entries) {
    if (!USD_LAYER.test(e.name) || e.name === root) continue
    if (out.length >= MAX_SIDE_LAYERS || e.method !== 0 || !/\.usda$/i.test(e.name) || e.compressedSize > MAX_SIDE_LAYER) return null
    out.push(e)
  }
  return out
}

/** A side layer that draws nothing and brings in nothing (no geometry, no composition). */
export function sideLayerOk(text: string): boolean {
  return /^#usda\b/.test(text) && !GEOMETRY.test(text) && !COMPOSES.test(text)
}
