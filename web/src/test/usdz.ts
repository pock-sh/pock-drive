// Synthetic USDZ fixtures for tests: a stored zip with 64-byte aligned entries (as USDZ requires), and a library
// material package's root layer with its manifest, made up here (no real package is used in tests).

const CRC = (() => {
  const t = new Uint32Array(256)
  for (let n = 0; n < 256; n++) {
    let c = n
    for (let k = 0; k < 8; k++) c = c & 1 ? 0xedb88320 ^ (c >>> 1) : c >>> 1
    t[n] = c >>> 0
  }
  return t
})()

function crc32(b: Uint8Array): number {
  let c = 0xffffffff
  for (const x of b) c = CRC[(c ^ x) & 0xff]! ^ (c >>> 8)
  return (c ^ 0xffffffff) >>> 0
}

/** A stored zip of these entries, in order, each one's data 64-byte aligned. */
export function usdz(entries: [name: string, data: Uint8Array | string][]): Uint8Array {
  const enc = new TextEncoder()
  const parts: Uint8Array[] = []
  const central: Uint8Array[] = []
  let at = 0
  for (const [name, raw] of entries) {
    const data = typeof raw === 'string' ? enc.encode(raw) : raw
    const n = enc.encode(name)
    const pad = (64 - ((at + 30 + n.length + 4) % 64)) % 64
    const extra = new Uint8Array(4 + pad)
    new DataView(extra.buffer).setUint16(2, pad, true)
    const crc = crc32(data)
    const h = new Uint8Array(30)
    const v = new DataView(h.buffer)
    v.setUint32(0, 0x04034b50, true)
    v.setUint16(4, 20, true)
    v.setUint32(14, crc, true)
    v.setUint32(18, data.length, true)
    v.setUint32(22, data.length, true)
    v.setUint16(26, n.length, true)
    v.setUint16(28, extra.length, true)
    const c = new Uint8Array(46)
    const cv = new DataView(c.buffer)
    cv.setUint32(0, 0x02014b50, true)
    cv.setUint16(4, 20, true)
    cv.setUint16(6, 20, true)
    cv.setUint32(16, crc, true)
    cv.setUint32(20, data.length, true)
    cv.setUint32(24, data.length, true)
    cv.setUint16(28, n.length, true)
    cv.setUint32(42, at, true)
    central.push(c, n)
    parts.push(h, n, extra, data)
    at += 30 + n.length + extra.length + data.length
  }
  const cdSize = central.reduce((s, p) => s + p.length, 0)
  const end = new Uint8Array(22)
  const ev = new DataView(end.buffer)
  ev.setUint32(0, 0x06054b50, true)
  ev.setUint16(8, entries.length, true)
  ev.setUint16(10, entries.length, true)
  ev.setUint32(12, cdSize, true)
  ev.setUint32(16, at, true)
  const all = [...parts, ...central, end]
  const out = new Uint8Array(all.reduce((s, p) => s + p.length, 0))
  let o = 0
  for (const p of all) {
    out.set(p, o)
    o += p.length
  }
  return out
}

/** A string as a USD double-quoted literal. */
export function usdQuote(s: string): string {
  return `"${s.replace(/\\/g, '\\\\').replace(/"/g, '\\"').replace(/\n/g, '\\n')}"`
}

const hash = (c: string, n: number) => `${c.repeat(64).slice(0, 63)}${n}`

/** A two-tier texture input of the manifest (`preview` 512 and `1k`), with made-up hashes. */
export function textureInput(role: string, c: string, extra: Record<string, unknown> = {}) {
  return {
    kind: 'texture',
    texture: {
      role,
      tiers: {
        preview: { hash: hash(c, 1), extension: 'png', media_type: 'image/png', width: 512, height: 512 },
        '1k': { hash: hash(c, 2), extension: 'png', media_type: 'image/png', width: 1024, height: 1024 },
      },
      color_space: 'linear',
      channel: 'r',
      normal_convention: null,
      ...extra,
    },
  }
}

export function sampleManifest() {
  return {
    schema_version: 1,
    materials: [
      {
        id: 'TEST-FLAT-GREY',
        name: "Flat \"grey\" \\ test",
        model: 'open_pbr',
        surface: {
          base_color: textureInput('base_color', 'a', { color_space: 'srgb', channel: 'rgb' }),
          base_metalness: { kind: 'constant', value: 0 },
          specular_roughness: textureInput('roughness', 'b'),
          specular_ior: null,
          subsurface_weight: { kind: 'constant', value: 0.2 },
        },
        geometry: {
          normal: textureInput('normal', 'c', { channel: 'rgb', normal_convention: 'open_gl' }),
          ambient_occlusion: textureInput('ao', 'd'),
          opacity: null,
        },
        tiling: { width_mm: 600, height_mm: 300, repeat: 'straight' },
      },
    ],
  }
}

/** A package root layer as usd-toolbox writes it: manifest in customLayerData, a Materials scope, no geometry. */
export function packageLayer(manifest: unknown = sampleManifest(), opts: { geometry?: boolean; defaultPrim?: string } = {}): string {
  return `#usda 1.0
(
    defaultPrim = "${opts.defaultPrim ?? 'Materials'}"
    metersPerUnit = 1.0
    upAxis = "Y"
    customLayerData = {
    string olsyn_builder = "usd-toolbox"
    string olsyn_manifestJson = ${usdQuote(JSON.stringify(manifest))}
}
)

def Scope "Materials"
{
    def Material "TEST_FLAT_GREY" (
        customData = {
    string olsyn_tiling = "{\\"width_mm\\":600.0,\\"height_mm\\":300.0,\\"repeat\\":\\"straight\\"}"
}
    )
    {
        token outputs:surface.connect = </Materials/TEST_FLAT_GREY/OpenPBR.outputs:out>
        def Shader "OpenPBR"
        {
            token info:id = "ND_open_pbr_surface_surfaceshader"
            token outputs:out
        }
    }
}
${opts.geometry ? 'def Mesh "Ball"\n{\n}\n' : ''}`
}

/** A material package with tiny made-up texture bytes at the manifest's paths. */
export function samplePackage(opts: { geometry?: boolean; skip?: string[] } = {}): Uint8Array {
  const m = sampleManifest()
  const files: [string, Uint8Array | string][] = [['material.usda', packageLayer(m, opts)]]
  for (const input of [...Object.values(m.materials[0]!.surface), ...Object.values(m.materials[0]!.geometry)]) {
    if (!input || input.kind !== 'texture') continue
    for (const tier of Object.values((input as ReturnType<typeof textureInput>).texture.tiers)) {
      const path = `textures/${tier.hash}.${tier.extension}`
      if (!opts.skip?.includes(path)) files.push([path, new Uint8Array([tier.width % 251, 1, 2, 3])])
    }
  }
  return usdz(files)
}
