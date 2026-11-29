import { describe, expect, it } from 'vitest'
import { MDL_OMNI_CORE_BASE, MDL_PUBLIC_ROOT, mdlLocation, mdlRecordForDrive, mdlSearchPaths, mdlUndecodable, stageLocation } from './mdl'

const origin = 'https://drive.pock.test'

describe('MDL locations', () => {
  it('puts the stage and its folder in the drive namespace', () => {
    expect(stageLocation('Projects/Sample Tower/stage.usd')).toBe('drive://ns/Projects/Sample%20Tower/stage.usd')
    expect(mdlSearchPaths(origin, 'Projects/Sample Tower/stage.usd')).toEqual([
      `${origin}${MDL_OMNI_CORE_BASE}Base/`,
      `${origin}${MDL_OMNI_CORE_BASE}mdl/`,
      'drive://ns/Projects/Sample%20Tower/',
      'drive://ns/',
    ])
    expect(mdlSearchPaths(origin, null)).toHaveLength(2)
    // NVIDIA's public host is never a search root (the compiler would send the project's paths there).
    expect(mdlSearchPaths(origin, 'Projects/A/stage.usd')).not.toContain(MDL_PUBLIC_ROOT)
  })

  it('reads textures and collected modules from the drive, by path', () => {
    const tex = new URL('./textures/brick wall.png', stageLocation('Projects/A/stage.usd')).href
    expect(mdlLocation(tex, origin)).toEqual({ kind: 'drive', path: 'Projects/A/textures/brick wall.png' })
  })

  it('fetches the core modules and NVIDIA’s public content, and nothing else', () => {
    expect(mdlLocation(`${origin}${MDL_OMNI_CORE_BASE}Base/OmniPBR.mdl`, origin)).toMatchObject({ kind: 'fetch', source: 'origin' })
    expect(mdlLocation('https://omniverse-content-production.s3-us-west-2.amazonaws.com/Materials/vMaterials_2/Metal/Steel_Stainless.mdl', origin)).toMatchObject({ kind: 'fetch', source: 'public' })
    expect(mdlLocation(`${origin}/api/v1/me`, origin).kind).toBe('decline')
    expect(mdlLocation('https://example.com/x.mdl', origin).kind).toBe('decline')
    expect(mdlLocation('omniverse://omni.example.com/Library/x.mdl', origin)).toEqual({ kind: 'decline' })
    expect(mdlLocation('drive://ns/a/%2E%2E/b.png', origin).kind).toBe('decline')
    expect(mdlLocation('nvidia/core_definitions.mdl', origin).kind).toBe('decline')
  })
})

describe('record texture paths', () => {
  const record = (inputs: Record<string, { type: string; value?: unknown; resolvedPath?: string; colorSpace?: string }>) => ({ shaderPath: '/W/Looks/M/Shader', sourceAsset: 'OmniPBR.mdl', subIdentifier: 'OmniPBR', inputs })

  it('gives mdl-web namespace-rooted paths as drive:// locations, so the stage’s folder isn’t named twice', () => {
    // Root-layer texture: value as authored, resolvedPath rooted at the namespace.
    const root = mdlRecordForDrive(record({ diffuse_texture: { type: 'asset', value: 'Materials/Body.png', resolvedPath: 'Samples/Astro/Materials/Body.png', colorSpace: 'auto' } }), 'Samples/Astro/Astro.usd')
    expect(root.inputs.diffuse_texture).toEqual({ type: 'asset', value: 'Materials/Body.png', resolvedPath: 'drive://ns/Samples/Astro/Materials/Body.png', colorSpace: 'auto' })
    // Sublayer texture: value itself rooted at the namespace, no resolvedPath.
    const sub = mdlRecordForDrive(record({ normalmap_texture: { type: 'asset', value: 'Corpus/My Flight/SubUSDs/textures/n.dds', colorSpace: 'raw' } }), 'Corpus/My Flight/Flight.usd')
    expect(sub.inputs.normalmap_texture!.resolvedPath).toBe('drive://ns/Corpus/My%20Flight/SubUSDs/textures/n.dds')
    // Stage-relative (rosetta before rc2), URLs, constants and stages opened on their own stay as they are.
    const keep = record({
      a: { type: 'asset', value: 'textures/a.png' },
      b: { type: 'asset', value: 'https://example.com/b.png' },
      c: { type: 'asset', value: 'x.png', resolvedPath: 'https://example.com/x.png' },
      d: { type: 'float', value: 0.5 },
    })
    expect(mdlRecordForDrive(keep, 'Corpus/My Flight/Flight.usd')).toBe(keep)
    const r = record({ e: { type: 'asset', value: 'P/x.png', resolvedPath: 'P/x.png' } })
    expect(mdlRecordForDrive(r, null)).toBe(r)
    // A stage at the namespace root: rooted and stage-relative are the same place.
    expect(mdlRecordForDrive(record({ f: { type: 'asset', value: 'tex/f.png' } }), 'Flight.usd').inputs.f!.resolvedPath).toBeUndefined()
    expect(mdlLocation('drive://ns/Corpus/My%20Flight/SubUSDs/textures/n.dds', 'https://drive.test')).toEqual({ kind: 'drive', path: 'Corpus/My Flight/SubUSDs/textures/n.dds' })
  })

  it('says when a texture input is connected elsewhere and the record has no value for it', () => {
    // Marbles' OmniPBR materials: every input wired through the material interface; rosetta's own material has the textures.
    expect(mdlUndecodable(record({ diffuse_texture: { type: 'asset', connected: true } as never, metallic_constant: { type: 'float', value: 0, connected: true } as never }))).toEqual(['unresolved'])
    expect(mdlUndecodable(record({ diffuse_texture: { type: 'asset', connected: true, value: 'tex/a.png' } as never }))).toEqual([])
  })

  it('says which texture formats live MDL can’t decode', () => {
    expect(mdlUndecodable(record({ a: { type: 'asset', value: 'a.PNG' }, b: { type: 'asset', value: 'b.exr' }, c: { type: 'asset', value: '' }, d: { type: 'float', value: 1 } }))).toEqual([])
    expect(mdlUndecodable(record({ a: { type: 'asset', value: 'a.dds' }, b: { type: 'asset', value: 'b.tif', resolvedPath: 'drive://ns/P/b.tif' }, c: { type: 'asset', value: 'c.TIFF' } }))).toEqual(['tif', 'tiff'])
  })
})
