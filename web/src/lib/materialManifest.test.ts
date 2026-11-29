import { describe, expect, it } from 'vitest'
import { MANIFEST_LIMITS, formatTile, mapRows, packageMaterials, parseManifest, qualityTiers, validTiling } from './materialManifest'
import { packageLayer, sampleManifest, textureInput } from '../test/usdz'

/** Parse a manifest object as a package layer would carry it, and use it the way the viewer does. */
function use(manifest: unknown) {
  const mats = packageMaterials(parseManifest(packageLayer(manifest)))
  for (const m of mats) {
    // Everything the viewer renders from a material: none of it may throw or be a non-string.
    expect(typeof m.name).toBe('string')
    expect(typeof m.id).toBe('string')
    expect(typeof m.model).toBe('string')
    mapRows(m)
    qualityTiers(m)
    formatTile(m.tiling)
    for (const t of m.textures) for (const tier of t.tiers) expect(tier.path).toMatch(/^textures\/[A-Za-z0-9_-]+\.[a-z0-9]+$/)
  }
  return mats
}

describe('a hostile manifest is coerced at the boundary, never trusted', () => {
  it('objects where strings belong: dropped or turned into plain text', () => {
    const m = sampleManifest() as any
    m.materials[0].name = { evil: 1 }
    m.materials[0].model = ['open_pbr']
    m.materials[0].id = 'X'.repeat(10_000)
    const [x] = use(m)
    expect(x!.name).toBe(x!.id)
    expect(x!.id).toHaveLength(MANIFEST_LIMITS.text)
    expect(x!.model).toBe('unknown')
    // A number id is text.
    m.materials[0].id = 42
    expect(use(m)[0]!.id).toBe('42')
  })

  it('materials without an id, or not objects at all, are left out', () => {
    const m = { schema_version: 1, materials: [null, 3, 'x', [], { name: 'no id' }, { id: { a: 1 } }, sampleManifest().materials[0]] }
    expect(use(m).map((x) => x.id)).toEqual(['TEST-FLAT-GREY'])
    expect(() => parseManifest(packageLayer({ materials: [null, {}] }))).toThrow(/lists no materials/)
    expect(() => parseManifest(packageLayer({ materials: { 0: {} } }))).toThrow(/no materials list/)
    expect(() => parseManifest(packageLayer([1, 2]))).toThrow(/no materials list/)
  })

  it('tile sizes: NaN, negative, zero, tiny, huge, strings of junk are no tile size', () => {
    for (const bad of [NaN, -600, 0, 1e-300, 1e308, Infinity, '1e400', 'abc', null, {}, [600]]) {
      expect(validTiling({ width_mm: bad, height_mm: 300 }), String(bad)).toBeNull()
    }
    expect(validTiling({ width_mm: '600', height_mm: 300, repeat: { x: 1 } })).toEqual({ width_mm: 600, height_mm: 300, repeat: null })
    expect(validTiling({ width_mm: MANIFEST_LIMITS.tileMaxMm, height_mm: 0.1 })).not.toBeNull()
    const m = sampleManifest() as any
    m.materials[0].tiling = { width_mm: 1e-300, height_mm: 1e308 }
    expect(use(m)[0]!.tiling).toBeNull()
  })

  it('__proto__, constructor and toString keys are unknown inputs, and nothing reaches Object.prototype', () => {
    const m = sampleManifest() as any
    m.materials[0].surface = JSON.parse(
      '{"__proto__": {"kind":"constant","value":[1,2,3]}, "constructor": {"kind":"constant","value":1}, "toString": {"kind":"texture","texture":{"tiers":{"preview":{"hash":"abc","extension":"png"}}}}, "hasOwnProperty": {"kind":"constant","value":2}}',
    )
    const [x] = use(m)
    expect(x!.textures.map((t) => t.input)).not.toContain('toString')
    expect(Object.keys(x!.constants)).toEqual([])
    expect(x!.unshown.sort()).toEqual(['__proto__', 'constructor', 'hasOwnProperty', 'toString'].sort())
    expect(({} as Record<string, unknown>).kind).toBeUndefined()
    expect(({} as Record<string, unknown>).value).toBeUndefined()
  })

  it('constants: only finite numbers or short number lists, in range', () => {
    const m = sampleManifest() as any
    m.materials[0].surface = {
      base_metalness: { kind: 'constant', value: NaN },
      specular_roughness: { kind: 'constant', value: '0.5' },
      base_color: { kind: 'constant', value: [1, 2, 'x'] },
      coat_weight: { kind: 'constant', value: new Array(10_000).fill(1) },
      specular_ior: { kind: 'constant', value: 1e300 },
      opacity: { kind: 'constant', value: 0.5 },
      emission_color: { kind: 'constant', value: [1, 0.5, 0.25] },
    }
    expect(use(m)[0]!.constants).toEqual({ opacity: 0.5, emission_color: [1, 0.5, 0.25] })
  })

  it('texture tiers: hashes and extensions that aren’t plain names can’t reach a path; sizes are bounded', () => {
    const m = sampleManifest() as any
    m.materials[0].surface = {
      base_color: {
        kind: 'texture',
        texture: {
          tiers: {
            preview: { hash: '../../etc/passwd', extension: 'png' },
            '1k': { hash: 'abc', extension: 'png/../x' },
            '2k': { hash: 'good', extension: 'PNG', width: 1e9, height: -5, media_type: 'text/html' },
          },
          color_space: { srgb: true },
          channel: 'rgbx',
          normal_convention: 42,
        },
      },
    }
    m.materials[0].geometry = null
    const [x] = use(m)
    expect(x!.textures).toHaveLength(1)
    const t = x!.textures[0]!
    expect(t.tiers).toEqual([{ key: '2k', width: null, height: null, path: 'textures/good.png', mediaType: null }])
    expect(t.colorSpace).toBe('linear')
    expect(t.channel).toBe('rgb')
  })

  it('10 000 materials, 10 000 inputs, 10 000 tiers: capped', () => {
    const one = sampleManifest().materials[0]!
    const many = { schema_version: 1, materials: Array.from({ length: 10_000 }, (_, i) => ({ ...one, id: `M${i}` })) }
    expect(use(many)).toHaveLength(MANIFEST_LIMITS.materials)
    const wide = sampleManifest() as any
    wide.materials[0].surface = Object.fromEntries(Array.from({ length: 10_000 }, (_, i) => [`input_${i}`, { kind: 'constant', value: 1 }]))
    expect(use(wide)[0]!.unshown).toHaveLength(MANIFEST_LIMITS.inputs)
    const tiers = sampleManifest() as any
    tiers.materials[0].surface = {
      base_color: { kind: 'texture', texture: { tiers: Object.fromEntries(Array.from({ length: 10_000 }, (_, i) => [`t${i}`, { hash: `h${i}`, extension: 'png' }])) } },
    }
    expect(use(tiers)[0]!.textures[0]!.tiers).toHaveLength(MANIFEST_LIMITS.tiers)
    // Three 10 000-entry manifests: past the default 5 s on a busy CI runner.
  }, 30_000)

  it('deep nesting is ignored, not walked', () => {
    // 100 000 levels (built as text: JSON.stringify itself can't go that deep).
    const n = 100_000
    const deep = '{"kind":"texture","texture":{"tiers":{"preview":'.repeat(n) + '{"kind":"constant","value":1}' + '}}}'.repeat(n)
    const m = sampleManifest() as any
    m.materials[0].surface = { base_color: 'DEEP', specular_roughness: textureInput('roughness', 'b') }
    m.materials[0].geometry = 'DEEP'
    const layer = packageLayer(m).replaceAll('\\"DEEP\\"', deep.replaceAll('"', '\\"'))
    expect(layer.length).toBeGreaterThan(n * 50)
    const [x] = packageMaterials(parseManifest(layer))
    expect(x!.textures.map((t) => t.input)).toEqual(['specular_roughness'])
  })

  it('a real-looking manifest comes through unchanged', () => {
    const [x] = use(sampleManifest())
    expect(x).toMatchObject({ id: 'TEST-FLAT-GREY', name: 'Flat "grey" \\ test', model: 'open_pbr', tiling: { width_mm: 600, height_mm: 300, repeat: 'straight' } })
    expect(x!.textures.map((t) => [t.input, t.colorSpace, t.channel, t.normalGreen])).toEqual([
      ['base_color', 'srgb', 'rgb', null],
      ['specular_roughness', 'linear', 'r', null],
      ['normal', 'linear', 'rgb', 'up'],
      ['ambient_occlusion', 'linear', 'r', null],
    ])
  })
})
