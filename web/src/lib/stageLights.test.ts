import { describe, expect, it } from 'vitest'
import type { PrimRecord } from '../../vendor/rosetta/js/src/index.js'
import { DOME_CALIBRATION, kitExposure, readDome, rootLightsGate } from './stageLights'
import { DESKTOP, SMALL } from './viewer'

const deg = 17.756376266479492
const c = Math.cos((deg * Math.PI) / 180)
const s = Math.sin((deg * Math.PI) / 180)

/** The Astronaut sample's dome as rosetta's prims gives it (legacy unprefixed inputs, a Z-up stage). */
const astronaut: PrimRecord = {
  path: '/Root/DomeLight',
  typeName: 'DomeLight',
  attributes: {
    exposure: { type: 'float', value: 3.3 },
    intensity: { type: 'float', value: 500 },
    normalize: { type: 'bool', value: false },
    'texture:file': { type: 'asset', value: 'Materials/WarmStage.hdr', resolved: 'Materials/WarmStage.hdr' },
    visibleInPrimaryRay: { type: 'bool', value: false },
  },
  worldTransform: [
    [c, -s, 0, 0],
    [s, c, 0, 0],
    [0, 0, 1, 0],
    [0, 0, 0, 1],
  ],
}

describe('readDome', () => {
  it('reads the dome: texture, intensity × 2^exposure × calibration, and its rotation in the Y-up world', () => {
    const out = readDome([astronaut], 'Z')
    expect(out.dome).not.toBeNull()
    const dome = out.dome!
    expect(dome.path).toBe('/Root/DomeLight')
    expect(dome.texture).toBe('Materials/WarmStage.hdr')
    expect(dome.intensity).toBeCloseTo(500 * 2 ** 3.3 * DOME_CALIBRATION, 6)
    expect(dome.ignored).toEqual([])
    expect(dome.visible).toBe(false)
    // A turn about the stage's Z (up) is a turn about the viewer's Y, and Kit's lat-long frame adds a half turn
    // about it (the Astronaut's warm key in front of it, as Kit shows it).
    const half = (deg * Math.PI) / 360 + Math.PI / 2
    dome.quaternion.forEach((v, i) => expect(v).toBeCloseTo([0, Math.sin(half), 0, Math.cos(half)][i]!, 6))
  })

  it('keeps a Y-up stage’s rotation, in Kit’s lat-long frame (a half turn about (0, 1, 1))', () => {
    const q = readDome([astronaut], 'Y').dome!.quaternion
    const half = (deg * Math.PI) / 360
    // (0, 0, sin h, cos h) × (0, r, r, 0), r = 1/√2
    const r = Math.SQRT1_2
    const [sh, ch] = [Math.sin(half), Math.cos(half)]
    q.forEach((v, i) => expect(v).toBeCloseTo([-sh * r, ch * r, ch * r, -sh * r][i]!, 6))
  })

  it('prefers UsdLux inputs: names over legacy ones and applies schema fallbacks', () => {
    const p: PrimRecord = {
      path: '/World/Sky',
      typeName: 'DomeLight_1',
      attributes: { 'inputs:intensity': { type: 'float', value: 2 }, intensity: { type: 'float', value: 900 } },
    }
    const dome = readDome([p], 'Y').dome!
    expect(dome.intensity).toBeCloseTo(2 * DOME_CALIBRATION, 9)
    expect(dome.texture).toBeNull()
    dome.quaternion.forEach((v, i) => expect(v).toBeCloseTo([0, Math.SQRT1_2, Math.SQRT1_2, 0][i]!, 9))
    expect(dome.visible).toBe(true)
  })

  it('says what it can’t show', () => {
    const p: PrimRecord = {
      ...astronaut,
      attributes: { ...astronaut.attributes, 'inputs:color': { type: 'color3f', value: [1, 0.5, 0.5] }, 'inputs:enableColorTemperature': { type: 'bool', value: true } },
    }
    expect(readDome([p], 'Z').dome!.ignored).toEqual(['color', 'colorTemperature'])
  })

  it('keeps the room without a usable dome', () => {
    expect(readDome([], 'Y')).toEqual({ dome: null, reason: 'none' })
    expect(readDome([{ path: '/Sun', typeName: 'DistantLight' }], 'Y')).toEqual({ dome: null, reason: 'none' })
    expect(readDome([{ ...astronaut, attributes: { ...astronaut.attributes, visibility: { type: 'token', value: 'invisible' } } }], 'Z')).toEqual({ dome: null, reason: 'none' })
    expect(readDome([{ ...astronaut, attributes: { ...astronaut.attributes, 'texture:format': { type: 'token', value: 'angular' } } }], 'Z')).toEqual({
      dome: null,
      reason: 'texture_format:angular',
    })
  })
})

describe('kitExposure', () => {
  it('is Kit’s camera exposure at its defaults', () => {
    expect(kitExposure()).toBeCloseTo(0.0512, 9)
    expect(kitExposure({ fNumber: 8, shutter: 1 })).toBeCloseTo(1, 9)
  })
})

describe('rootLightsGate', () => {
  it('queries root layers up to the device’s limit and leaves bigger ones to streamed lights', () => {
    const tooLarge = { query: false, reason: 'root too large for prims query; awaiting streamed lights' }
    // The Astronaut's root (27.2 MiB, meshes and dome inline): on desktops, not on small devices.
    expect(rootLightsGate(28_562_005, DESKTOP.maxLightQueryBytes)).toEqual({ query: true })
    expect(rootLightsGate(28_562_005, SMALL.maxLightQueryBytes)).toEqual(tooLarge)
    expect(rootLightsGate(SMALL.maxLightQueryBytes, SMALL.maxLightQueryBytes)).toEqual({ query: true })
    expect(rootLightsGate(SMALL.maxLightQueryBytes + 1, SMALL.maxLightQueryBytes)).toEqual(tooLarge)
    // Multi-hundred-MB USDC roots never get it.
    expect(rootLightsGate(300 << 20, DESKTOP.maxLightQueryBytes)).toEqual(tooLarge)
  })
})
