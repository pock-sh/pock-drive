import { describe, expect, it } from 'vitest'
import { MAX_CENTRAL_DIRECTORY, MAX_ZIP_ENTRIES, checkCentralDirectory, isMaterialPackageLayer, readCentralDirectory, readEndRecord, readLocalHeader, readUsdString, usdStringValue } from './materialPackage'
import { chooseTier, formatTile, layerTiling, mapRows, packageMaterials, parseManifest, qualityTiers, tierLabel } from './materialManifest'
import { packageLayer, sampleManifest, samplePackage, textureInput, usdQuote, usdz } from '../test/usdz'

describe('the USD string literal', () => {
  it('reads double- and single-quoted strings and says where they end', () => {
    expect(readUsdString('x = "abc" y', 4)).toEqual({ value: 'abc', end: 9 })
    expect(readUsdString("'it''s'", 0).value).toBe('it')
  })

  it('unescapes quotes, backslashes and control escapes', () => {
    expect(readUsdString(String.raw`"a \"b\" c"`, 0).value).toBe('a "b" c')
    expect(readUsdString(String.raw`"back\\slash"`, 0).value).toBe('back\\slash')
    expect(readUsdString(String.raw`"tab\tnew\nline"`, 0).value).toBe('tab\tnew\nline')
    expect(readUsdString(String.raw`"it\'s"`, 0).value).toBe("it's")
  })

  it('decodes \\x and octal escapes as UTF-8 bytes', () => {
    expect(readUsdString(String.raw`"\x41\102"`, 0).value).toBe('AB')
    // é is C3 A9 in UTF-8.
    expect(readUsdString(String.raw`"caf\xc3\xa9"`, 0).value).toBe('café')
    expect(readUsdString(String.raw`"caf\303\251"`, 0).value).toBe('café')
  })

  it('keeps an escaped backslash before a quote apart from an escaped quote', () => {
    // JSON holding a string that ends in a backslash: "a\\" in JSON, "a\\\\" once more in USD.
    const json = JSON.stringify({ s: 'a\\', q: 'say "hi"' })
    expect(readUsdString(usdQuote(json), 0).value).toBe(json)
    expect(JSON.parse(readUsdString(usdQuote(json), 0).value)).toEqual({ s: 'a\\', q: 'say "hi"' })
  })

  it('reads triple-quoted strings with quotes and newlines inside', () => {
    expect(readUsdString('"""one "two"\nthree"""', 0).value).toBe('one "two"\nthree')
    expect(readUsdString("'''a ' b'''", 0).value).toBe("a ' b")
  })

  it('refuses an unclosed string', () => {
    expect(() => readUsdString('"abc', 0)).toThrow(/isn’t closed/)
    expect(() => readUsdString('"abc\ndef"', 0)).toThrow(/isn’t closed/)
  })

  it('finds a string value by key', () => {
    const layer = packageLayer()
    expect(JSON.parse(usdStringValue(layer, 'olsyn_manifestJson')!)).toEqual(sampleManifest())
    expect(usdStringValue(layer, 'olsyn_builder')).toBe('usd-toolbox')
    expect(usdStringValue(layer, 'nope')).toBeNull()
  })
})

describe('telling a material package from a stage', () => {
  it('is a package: manifest, defaultPrim Materials, no geometry', () => {
    expect(isMaterialPackageLayer(packageLayer())).toBe(true)
  })

  it('is a model with any geometry, another defaultPrim or no manifest', () => {
    expect(isMaterialPackageLayer(packageLayer(undefined, { geometry: true }))).toBe(false)
    expect(isMaterialPackageLayer(packageLayer(undefined, { defaultPrim: 'World' }))).toBe(false)
    expect(isMaterialPackageLayer('#usda 1.0\n(\n    defaultPrim = "Materials"\n)\ndef Scope "Materials" {}\n')).toBe(false)
  })
})

describe('the manifest', () => {
  it('parses the layer’s manifest', () => {
    const m = parseManifest(packageLayer())
    expect(m.schema_version).toBe(1)
    expect(m.materials.map((x) => x.id)).toEqual(['TEST-FLAT-GREY'])
    expect(m.materials[0]!.name).toBe('Flat "grey" \\ test')
  })

  it('says plainly what’s wrong with a bad manifest', () => {
    expect(() => parseManifest('#usda 1.0\n')).toThrow(/no material manifest/)
    expect(() => parseManifest(`string olsyn_manifestJson = ${usdQuote('{not json')}`)).toThrow(/isn’t valid JSON/)
    expect(() => parseManifest(`string olsyn_manifestJson = ${usdQuote('{"materials":[]}')}`)).toThrow(/lists no materials/)
    expect(() => parseManifest(`string olsyn_manifestJson = ${usdQuote('{"x":1}')}`)).toThrow(/no materials list/)
  })

  it('maps OpenPBR inputs to the preview’s slots, with colour space, channel and normal convention', () => {
    const [m] = packageMaterials(parseManifest(packageLayer()))
    expect(m!.model).toBe('open_pbr')
    const byInput = Object.fromEntries(m!.textures.map((t) => [t.input, t]))
    expect(byInput.base_color).toMatchObject({ slot: 'baseColor', colorSpace: 'srgb', channel: 'rgb', normalGreen: null })
    expect(byInput.specular_roughness).toMatchObject({ slot: 'roughness', colorSpace: 'linear', channel: 'r' })
    expect(byInput.normal).toMatchObject({ slot: 'normal', normalGreen: 'up' })
    expect(byInput.ambient_occlusion).toMatchObject({ slot: 'ao', channel: 'r' })
    expect(byInput.base_color!.tiers.map((t) => [t.key, t.path])).toEqual([
      ['preview', `textures/${'a'.repeat(63)}1.png`],
      ['1k', `textures/${'a'.repeat(63)}2.png`],
    ])
    expect(m!.constants).toEqual({ base_metalness: 0 })
    expect(m!.unshown).toEqual(['subsurface_weight'])
    expect(m!.tiling).toEqual({ width_mm: 600, height_mm: 300, repeat: 'straight' })
  })

  it('reads a DirectX normal map as green down', () => {
    const manifest = sampleManifest()
    ;(manifest.materials[0]!.geometry as Record<string, unknown>).normal = textureInput('normal', 'c', { normal_convention: 'direct_x', channel: 'rgb' })
    const [m] = packageMaterials(parseManifest(packageLayer(manifest)))
    expect(m!.textures.find((t) => t.input === 'normal')!.normalGreen).toBe('down')
  })

  it('takes the tile size from the layer when the manifest has none', () => {
    const manifest = sampleManifest()
    delete (manifest.materials[0] as { tiling?: unknown }).tiling
    const layer = packageLayer(manifest)
    expect(layerTiling(layer)).toEqual({ width_mm: 600, height_mm: 300, repeat: 'straight' })
    expect(packageMaterials(parseManifest(layer), layerTiling(layer))[0]!.tiling).toMatchObject({ width_mm: 600 })
    expect(packageMaterials(parseManifest(layer))[0]!.tiling).toBeNull()
  })
})

describe('texture tiers', () => {
  const tiers = [
    { key: '2k', width: 2500 },
    { key: 'preview', width: 512 },
    { key: '1k', width: 1024 },
  ]
  const order = ['preview', '1k', '2k']

  it('opens on the smallest tier', () => {
    expect(chooseTier(tiers, null).key).toBe('preview')
  })

  it('takes the tier asked for, else the largest below it, else the smallest', () => {
    expect(chooseTier(tiers, '1k', order).key).toBe('1k')
    expect(chooseTier([tiers[1]!, tiers[2]!], '2k', order).key).toBe('1k')
    expect(chooseTier([tiers[0]!], '1k', order).key).toBe('2k')
  })

  it('lists a material’s qualities smallest first, labelled by size', () => {
    const [m] = packageMaterials(parseManifest(packageLayer()))
    expect(qualityTiers(m!)).toEqual(['preview', '1k'])
    expect(['preview', '1k', '2k'].map((k) => tierLabel(k))).toEqual(['512', '1k', '2k'])
  })
})

describe('the info panel’s maps', () => {
  it('lists every main map, present or not, with pixel sizes once decoded', () => {
    const [m] = packageMaterials(parseManifest(packageLayer()))
    const rows = mapRows(m!, new Map([['base_color', { width: 512, height: 512 }]]))
    const by = Object.fromEntries(rows.map((r) => [r.label, r]))
    expect(by['Base colour']).toMatchObject({ present: true, value: '512 × 512' })
    expect(by['Roughness']).toMatchObject({ present: true, value: 'texture (r)' })
    expect(by['Metallic']).toMatchObject({ present: true, value: 'base metalness 0' })
    expect(by['Normal']!.present).toBe(true)
    expect(by['Ambient occlusion']!.present).toBe(true)
    expect(by['Opacity']).toMatchObject({ present: false, value: '—' })
    expect(by['Height / bump']!.present).toBe(false)
    expect(by['Emission']).toBeUndefined()
    expect(formatTile(m!.tiling)).toBe('600 × 300 mm')
    expect(formatTile(null)).toBeNull()
  })
})

describe('zip records', () => {
  it('reads the end record, directory and local headers of a stored, aligned package', () => {
    const z = usdz([
      ['material.usda', '#usda 1.0\n'],
      ['textures/x.png', new Uint8Array([1, 2, 3])],
    ])
    const end = readEndRecord(z.subarray(Math.max(0, z.length - 200)))
    expect(end.entries).toBe(2)
    const cd = readCentralDirectory(z.subarray(end.cdOffset, end.cdOffset + end.cdSize))
    expect(cd.map((e) => [e.name, e.method, e.size])).toEqual([
      ['material.usda', 0, 10],
      ['textures/x.png', 0, 3],
    ])
    const tex = cd[1]!
    const h = readLocalHeader(z.subarray(tex.offset))!
    expect((tex.offset + h.dataStart) % 64).toBe(0)
    expect([...z.subarray(tex.offset + h.dataStart, tex.offset + h.dataEnd)]).toEqual([1, 2, 3])
  })

  it('refuses something that isn’t a zip', () => {
    expect(() => readEndRecord(new Uint8Array(100))).toThrow(/isn’t a readable USDZ/)
    expect(readLocalHeader(new Uint8Array(40))).toBeNull()
  })

  it('builds the sample package with its textures', () => {
    const z = samplePackage()
    const end = readEndRecord(z.subarray(z.length - 22))
    expect(end.entries).toBe(9)
  })
})

describe('bounding the zip directory', () => {
  it('a package’s own directory passes', () => {
    const z = samplePackage()
    expect(() => checkCentralDirectory(readEndRecord(z.subarray(z.length - 22)), z.length)).not.toThrow()
  })

  it('refuses absurd entry counts or sizes before anything is read for them', () => {
    const size = 10 * 1024 * 1024
    expect(() => checkCentralDirectory({ entries: MAX_ZIP_ENTRIES + 1, cdSize: 1024, cdOffset: 0 }, size)).toThrow(expect.objectContaining({ code: 'package.directory_too_big' }))
    expect(() => checkCentralDirectory({ entries: 2, cdSize: MAX_CENTRAL_DIRECTORY + 1, cdOffset: 0 }, size)).toThrow(expect.objectContaining({ code: 'package.directory_too_big' }))
    expect(() => checkCentralDirectory({ entries: 0xfffe, cdSize: 0xfffffffe, cdOffset: 0 }, 0xffffffff)).toThrow(expect.objectContaining({ code: 'package.directory_too_big' }))
  })

  it('refuses a directory too small for its entries or running past the file', () => {
    expect(() => checkCentralDirectory({ entries: 100, cdSize: 46 * 99, cdOffset: 0 }, 1 << 20)).toThrow(expect.objectContaining({ code: 'package.not_zip' }))
    expect(() => checkCentralDirectory({ entries: 1, cdSize: 100, cdOffset: 950 }, 1000)).toThrow(expect.objectContaining({ code: 'package.not_zip' }))
  })

  it('reads at most the entries asked for', () => {
    const z = samplePackage()
    const end = readEndRecord(z.subarray(z.length - 22))
    const cd = z.subarray(end.cdOffset, end.cdOffset + end.cdSize)
    expect(readCentralDirectory(cd)).toHaveLength(9)
    expect(readCentralDirectory(cd, 3)).toHaveLength(3)
  })
})
