import { describe, expect, it } from 'vitest'
import { AS_AUTHORED, compositionKey, compositionOptions, hiddenSet, layerEntries, primTree, withLayerMuted, withPayloadUnloaded, withVariant } from './sceneTree'

// A synthetic stage's nodes as rosetta streams them (any order).
const nodes = [
  { id: 'n3', path: '/World/Site/Tower', name: 'Tower', parent: 'n2', visible: true },
  { id: 'n1', path: '/World', name: 'World', parent: null, visible: true },
  { id: 'n2', path: '/World/Site', name: 'Site', parent: 'n1', visible: true },
  { id: 'n4', path: '/World/Site/Annex', name: 'Annex', parent: 'n2', visible: false, authoredVisible: false },
  { id: 'n6', path: '/World/Site/Annex/Proxy', name: 'Proxy', parent: 'n4', visible: false, purpose: 'proxy' },
  { id: 'n5', path: '/World/Props', name: 'Props', parent: 'n1', visible: true },
]

describe('primTree', () => {
  it('builds the hierarchy, sorted by path, with what the file hides', () => {
    const t = primTree(nodes)
    expect(t.roots).toEqual(['n1'])
    expect(t.byId.get('n1')!.children).toEqual(['n5', 'n2'])
    expect(t.byId.get('n2')!.children).toEqual(['n4', 'n3'])
    expect(t.byId.get('n4')).toMatchObject({ visible: false, hiddenHere: true, purpose: 'default' })
    expect(t.byId.get('n6')).toMatchObject({ visible: false, hiddenHere: false, purpose: 'proxy' })
    // A parent outside the records makes a root.
    expect(primTree([{ id: 'x', path: '/Lone', parent: 'gone' }]).roots).toEqual(['x'])
  })

  it('hides whole subtrees', () => {
    const t = primTree(nodes)
    expect([...hiddenSet(t, ['n2'])].sort()).toEqual(['n2', 'n3', 'n4', 'n6'])
    expect(hiddenSet(t, []).size).toBe(0)
  })
})

describe('layerEntries', () => {
  it('lists the layers read and the ones rosetta went without, rosetta’s reason winning', () => {
    const entries = layerEntries(
      [
        { path: 'Site/root.usda', outcome: 'file', bytes: 877 },
        { path: 'Site/parts/p0.usda', outcome: 'file', bytes: 9000 },
        { path: 'Site/parts/bad.usd', outcome: 'file', bytes: 120 },
        { path: 'Site/parts/gone.usda', outcome: 'missing' },
        { path: 'omniverse://far.example.com/x.usd', outcome: 'url' },
        { path: 'Site/textures/wood.png', outcome: 'file', bytes: 5 },
      ],
      [
        { path: 'Site/parts/bad.usd', reason: 'unreadable: failed to read TOKENS section' },
        { path: 'Site/parts/gone.usda', reason: 'missing' },
      ],
    )
    expect(entries).toEqual([
      { path: 'Site/parts/p0.usda', status: 'loaded', bytes: 9000 },
      { path: 'Site/root.usda', status: 'loaded', bytes: 877 },
      { path: 'Site/parts/bad.usd', status: 'unreadable', reason: 'unreadable: failed to read TOKENS section', bytes: 120 },
      { path: 'Site/parts/gone.usda', status: 'missing', reason: 'missing' },
      { path: 'omniverse://far.example.com/x.usd', status: 'declined', reason: 'url' },
    ])
  })
})

describe('layerEntries with the opened root', () => {
  it('lists the root first, also when it is the only layer', () => {
    expect(layerEntries([], [], { path: 'Samples/Astronaut/Astronaut.usd', bytes: 28_562_005 })).toEqual([{ path: 'Samples/Astronaut/Astronaut.usd', root: true, status: 'loaded', bytes: 28_562_005 }])
    const e = layerEntries([{ path: 'Site/parts/p0.usda', outcome: 'file', bytes: 10 }], [{ path: 'Site/gone.usda', reason: 'missing' }], { path: 'Site/root.usda', bytes: 900 })
    expect(e.map((x) => [x.path, x.root ?? false, x.status])).toEqual([
      ['Site/root.usda', true, 'loaded'],
      ['Site/parts/p0.usda', false, 'loaded'],
      ['Site/gone.usda', false, 'missing'],
    ])
  })
})

describe('composition', () => {
  it('turns the person’s choices into rosetta’s open options, leaving out what’s as authored', () => {
    expect(compositionOptions(AS_AUTHORED)).toEqual({})
    let c = withVariant(AS_AUTHORED, '/World/Building', 'level', 'L3')
    c = withLayerMuted(c, 'fitout/level2.usda', true)
    c = withPayloadUnloaded(c, '/World/Site/Trees', true)
    expect(compositionOptions(c)).toEqual({
      variantSelections: { '/World/Building': { level: 'L3' } },
      mutedLayers: ['fitout/level2.usda'],
      unloadedPayloads: ['/World/Site/Trees'],
    })
    // Turned back on: as authored again, and the same key as before.
    const back = withPayloadUnloaded(withLayerMuted(c, 'fitout/level2.usda', false), '/World/Site/Trees', false)
    expect(back.mutedLayers).toEqual([])
    expect(back.unloadedPayloads).toEqual([])
    expect(compositionKey(withLayerMuted(withLayerMuted(AS_AUTHORED, 'b', true), 'a', true))).toBe(compositionKey(withLayerMuted(withLayerMuted(AS_AUTHORED, 'a', true), 'b', true)))
    expect(compositionKey(c)).not.toBe(compositionKey(AS_AUTHORED))
  })

  it('lists the stage’s sublayers from rosetta’s controls, muted ones as off, also those the page never fetched', () => {
    const e = layerEntries([{ path: 'P/lvl1.usda', outcome: 'file', bytes: 5 }], [], { path: 'P/root.usda', bytes: 9 }, {
      layers: [
        { identifier: { authored: 'root.usda', resolved: 'P/root.usda' }, kind: 'root', introducedBy: null, muted: false, loaded: true, missing: false },
        { identifier: { authored: './lvl1.usda', resolved: 'P/lvl1.usda' }, kind: 'sublayer', introducedBy: 'P/root.usda', muted: false, loaded: true, missing: false },
        { identifier: { authored: './lvl2.usda', resolved: 'P/lvl2.usda' }, kind: 'sublayer', introducedBy: 'P/root.usda', muted: true, loaded: false, missing: false },
        // Read by rosetta itself (ranged): not in the page's log.
        { identifier: { authored: './lvl3.usda', resolved: 'P/lvl3.usda' }, kind: 'sublayer', introducedBy: 'P/root.usda', muted: false, loaded: true, missing: false },
      ],
    })
    expect(e.map((x) => [x.path, x.status, x.sublayer ?? null, x.root ?? false])).toEqual([
      ['P/root.usda', 'loaded', null, true],
      ['P/lvl1.usda', 'loaded', './lvl1.usda', false],
      ['P/lvl3.usda', 'loaded', './lvl3.usda', false],
      ['P/lvl2.usda', 'muted', './lvl2.usda', false],
    ])
  })
})
