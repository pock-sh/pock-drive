import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import type { BuiltMaterial, MaterialProvider } from '../lib/materialProvider'
import { packageMaterials, parseManifest } from '../lib/materialManifest'
import { memorySource } from '../lib/materialSource'
import { packageLayer, sampleManifest } from '../test/usdz'
import MaterialViewer, { type MaterialPackageFile } from './MaterialViewer'

// No GPU here: a renderer that draws nothing, environments that are made of nothing, and a provider the test drives.
// Everything else (the scene, lights, controls, the React side) is the real viewer.
vi.mock('three/webgpu', async (importOriginal) => {
  const three = await importOriginal<typeof import('three/webgpu')>()
  class FakeRenderer {
    domElement = document.createElement('canvas')
    shadowMap = { enabled: false, type: 0 }
    backend = { isWebGPUBackend: true }
    outputColorSpace = ''
    toneMapping = 0
    toneMappingExposure = 1
    setPixelRatio() {}
    setSize() {}
    async init() {}
    getMaxAnisotropy() {
      return 8
    }
    render() {}
    dispose() {}
  }
  class FakePMREM {
    dispose() {}
  }
  return { ...three, WebGPURenderer: FakeRenderer, PMREMGenerator: FakePMREM }
})
vi.mock('../lib/materialEnvironments', () => ({
  buildEnvironment: async () => ({ environment: null, background: null, dispose() {} }),
}))
const providers: { make: () => Promise<MaterialProvider> } = { make: async () => Promise.reject(new Error('unset')) }
vi.mock('../lib/materialProvider', () => ({ manifestProvider: vi.fn(() => providers.make()) }))

/** Two materials (the sample and a second with no textures), as the manifest parser makes them. */
function twoMaterials() {
  const m = sampleManifest() as ReturnType<typeof sampleManifest> & { materials: unknown[] }
  m.materials.push({ id: 'TEST-SECOND', name: 'Second stone', model: 'open_pbr', surface: { base_metalness: { kind: 'constant', value: 0.5 } }, tiling: null })
  return packageMaterials(parseManifest(packageLayer(m)))
}

type Build = { id: string; tier: string | null; signal?: AbortSignal; resolve: (r: BuiltMaterial) => void; reject: (e: unknown) => void }

/** A provider whose builds the test settles, one by one. */
function controlledProvider() {
  const builds: Build[] = []
  const made: BuiltMaterial[] = []
  const provider: MaterialProvider = {
    kind: 'manifest',
    materials: twoMaterials(),
    shading: () => 'OpenPBR, approximated',
    build: (id, tier, opts) => new Promise<BuiltMaterial>((resolve, reject) => builds.push({ id, tier, signal: opts.signal, resolve, reject })),
  }
  const result = (tier: string) => {
    const r: BuiltMaterial = {
      material: { dispose() {} } as never,
      sizes: new Map([['base_color', { width: tier === '1k' ? 1024 : 512, height: tier === '1k' ? 1024 : 512, tier }]]),
      missing: [],
      undrawn: [],
      setTileMetres: vi.fn(),
      dispose: vi.fn(),
    }
    made.push(r)
    return r
  }
  return { provider, builds, made, result }
}

function file(): MaterialPackageFile {
  const bytes = new Uint8Array(1000)
  return { name: 'Claystone.usdz', size: bytes.length, source: memorySource(bytes), probe: { root: 'material.usda', layer: '', entries: new Map() }, downloadHref: '/dl' }
}

/** Settles the newest pending build. */
async function settle(builds: Build[], how: (b: Build) => void) {
  await waitFor(() => expect(builds.length).toBeGreaterThan(0))
  await act(async () => how(builds[builds.length - 1]!))
}

beforeEach(() => {
  vi.spyOn(console, 'warn').mockImplementation(() => {})
})
afterEach(() => vi.restoreAllMocks())

describe('the material previewer', () => {
  it('opens on the smallest tier, steps up to 1k by itself, and shows what it drew', async () => {
    const c = controlledProvider()
    providers.make = async () => c.provider
    render(<MaterialViewer file={file()} />)
    await settle(c.builds, (b) => b.resolve(c.result('preview')))
    expect(c.builds.map((b) => b.tier)).toEqual([null, '1k'])
    await settle(c.builds, (b) => b.resolve(c.result('1k')))
    expect(screen.getByRole('radio', { name: '1k' }).getAttribute('aria-checked')).toBe('true')
    expect(screen.getByText(/1k textures/)).toBeTruthy()
    // The first is freed once the second is on screen.
    await waitFor(() => expect(c.made[0]!.dispose).toHaveBeenCalled(), { timeout: 2000 })
    expect(screen.getByText(/0 B downloaded · file 1000 B/)).toBeTruthy()
  })

  it('picks between a package’s materials', async () => {
    const c = controlledProvider()
    providers.make = async () => c.provider
    render(<MaterialViewer file={file()} />)
    await settle(c.builds, (b) => b.resolve(c.result('preview')))
    await settle(c.builds, (b) => b.resolve(c.result('1k')))
    const picker = screen.getByRole('combobox', { name: 'Material' })
    expect(within(picker).getAllByRole('option').map((o) => o.textContent)).toEqual(['Flat "grey" \\ test', 'Second stone'])
    fireEvent.change(picker, { target: { value: 'TEST-SECOND' } })
    await waitFor(() => expect(c.builds.at(-1)!.id).toBe('TEST-SECOND'))
    await settle(c.builds, (b) => b.resolve(c.result('preview')))
    expect(screen.getByRole('region', { name: 'Material details' }).textContent).toContain('Second stone')
  })

  it('switching before a load finishes aborts it, frees what it made, and frees all on close', async () => {
    const c = controlledProvider()
    providers.make = async () => c.provider
    const view = render(<MaterialViewer file={file()} />)
    await settle(c.builds, (b) => b.resolve(c.result('preview')))
    // The step up to 1k is still loading when another material is picked.
    await waitFor(() => expect(c.builds).toHaveLength(2))
    const stale = c.builds[1]!
    fireEvent.change(screen.getByRole('combobox', { name: 'Material' }), { target: { value: 'TEST-SECOND' } })
    await waitFor(() => expect(c.builds.at(-1)!.id).toBe('TEST-SECOND'))
    expect(stale.signal?.aborted).toBe(true)
    // It finishes anyway: freed at once, never shown.
    await act(async () => stale.resolve(c.result('1k')))
    expect(c.made[1]!.dispose).toHaveBeenCalledTimes(1)
    await settle(c.builds, (b) => b.resolve(c.result('preview')))
    expect(screen.getByRole('region', { name: 'Material details' }).textContent).toContain('Second stone')
    view.unmount()
    // Closing frees the one on screen and the one it replaced, now.
    expect(c.made[0]!.dispose).toHaveBeenCalledTimes(1)
    expect(c.made[2]!.dispose).toHaveBeenCalledTimes(1)
    expect(c.builds.at(-1)!.signal?.aborted).toBe(true)
  })

  it('a quality past the device’s budget says what it shows instead', async () => {
    const c = controlledProvider()
    providers.make = async () => c.provider
    render(<MaterialViewer file={file()} />)
    await settle(c.builds, (b) => b.resolve(c.result('preview')))
    await settle(c.builds, (b) => b.resolve({ ...c.result('preview'), tier: null, capped: true }))
    expect(screen.getByText(/1k is more texture than this device is given: showing the smallest/)).toBeTruthy()
    expect(screen.getByRole('radio', { name: '512' }).getAttribute('aria-checked')).toBe('true')
  })

  it('a material that fails keeps the last one on screen, says why inline, and retries', async () => {
    const c = controlledProvider()
    providers.make = async () => c.provider
    render(<MaterialViewer file={file()} />)
    await settle(c.builds, (b) => b.resolve(c.result('preview')))
    await settle(c.builds, (b) => b.resolve(c.result('1k')))
    fireEvent.change(screen.getByRole('combobox', { name: 'Material' }), { target: { value: 'TEST-SECOND' } })
    await waitFor(() => expect(c.builds.at(-1)!.id).toBe('TEST-SECOND'))
    await settle(c.builds, (b) => b.reject(Object.assign(new Error('Its textures are gone.'), { code: 'package.textures_missing' })))
    const alert = screen.getByRole('alert')
    expect(alert.textContent).toContain('Couldn’t load Second stone.')
    expect(alert.textContent).toContain('package.textures_missing')
    // The last good one is still the one drawn (not freed), and the controls still work.
    expect(c.made[1]!.dispose).not.toHaveBeenCalled()
    expect((screen.getByRole('combobox', { name: 'Material' }) as HTMLSelectElement).disabled).toBe(false)
    fireEvent.click(within(alert).getByRole('button', { name: 'Retry' }))
    await waitFor(() => expect(c.builds.filter((b) => b.id === 'TEST-SECOND')).toHaveLength(2))
    await settle(c.builds, (b) => b.resolve(c.result('preview')))
    expect(screen.queryByRole('alert')).toBeNull()
  })

  it('a failed step up to 1k stays on 512, with a note and no error', async () => {
    const c = controlledProvider()
    providers.make = async () => c.provider
    render(<MaterialViewer file={file()} />)
    await settle(c.builds, (b) => b.resolve(c.result('preview')))
    await settle(c.builds, (b) => b.reject(new Error('network')))
    expect(screen.queryByRole('alert')).toBeNull()
    expect(screen.getByText(/The 1k textures couldn’t be read: showing the smaller ones/)).toBeTruthy()
    expect(screen.getByRole('radio', { name: '512' }).getAttribute('aria-checked')).toBe('true')
    // Asking for 1k by hand tries again (and a failure then is an error, with Retry).
    fireEvent.click(screen.getByRole('radio', { name: '1k' }))
    await waitFor(() => expect(c.builds).toHaveLength(3))
    await settle(c.builds, (b) => b.reject(new Error('network')))
    expect(screen.getByRole('alert').textContent).toContain('network')
  })

  it('a package that can’t be read: the reason, Retry, the 3D viewer and the download', async () => {
    let n = 0
    const c = controlledProvider()
    providers.make = async () => {
      if (++n === 1) throw Object.assign(new Error('This package’s manifest lists no materials.'), { code: 'package.no_materials' })
      return c.provider
    }
    const asModel = vi.fn()
    render(<MaterialViewer file={file()} onOpenAsModel={asModel} />)
    const card = await screen.findByRole('alert')
    expect(card.textContent).toContain('package.no_materials')
    expect(within(card).getByRole('link', { name: 'Download' }).getAttribute('href')).toBe('/dl')
    fireEvent.click(within(card).getByRole('button', { name: 'Open in the 3D viewer' }))
    expect(asModel).toHaveBeenCalled()
    fireEvent.click(within(card).getByRole('button', { name: 'Retry' }))
    await settle(c.builds, (b) => b.resolve(c.result('preview')))
    expect(screen.queryByRole('alert')).toBeNull()
    expect(screen.getByRole('region', { name: 'Preview controls' })).toBeTruthy()
  })

  it('re-rendered with the same file, reads nothing again', async () => {
    const { manifestProvider } = await import('../lib/materialProvider')
    const c = controlledProvider()
    providers.make = async () => c.provider
    const f = file()
    const r = render(<MaterialViewer file={f} />)
    await settle(c.builds, (b) => b.resolve(c.result('preview')))
    const calls = vi.mocked(manifestProvider).mock.calls.length
    for (let i = 0; i < 5; i++) r.rerender(<MaterialViewer file={{ ...f }} />)
    await act(async () => {})
    expect(vi.mocked(manifestProvider).mock.calls.length).toBe(calls)
  })

  it('every control has a name and works from the keyboard', async () => {
    const c = controlledProvider()
    providers.make = async () => c.provider
    render(<MaterialViewer file={file()} />)
    await settle(c.builds, (b) => b.resolve(c.result('preview')))
    const panel = screen.getByRole('region', { name: 'Preview controls' })
    for (const name of ['Shape', 'Size', 'Tiling', 'Texture quality', 'Lighting environment']) expect(within(panel).getByRole('radiogroup', { name })).toBeTruthy()
    for (const name of ['Turn light', 'Exposure', 'Background blur']) expect(within(panel).getByRole('slider', { name })).toBeTruthy()
    for (const name of ['Ground shadow', 'Show background']) expect(within(panel).getByRole('switch', { name })).toBeTruthy()
    // Exposure: a stop up, said in words, and Reset back to 0.
    const ev = within(panel).getByRole('slider', { name: 'Exposure' })
    fireEvent.change(ev, { target: { value: '1' } })
    expect(ev.getAttribute('aria-valuetext')).toBe('+1 EV')
    fireEvent.click(within(panel).getByRole('button', { name: 'Reset' }))
    expect(ev.getAttribute('aria-valuetext')).toBe('0 EV')
    expect(within(panel).queryByRole('button', { name: 'Reset' })).toBeNull()
    // The view itself takes focus and the arrow keys.
    const view = screen.getByRole('application')
    expect(view.tabIndex).toBe(0)
    expect(view.getAttribute('aria-label')).toMatch(/Arrow keys turn it/)
    view.focus()
    expect(fireEvent.keyDown(view, { key: 'ArrowLeft' })).toBe(false)
    expect(fireEvent.keyDown(view, { key: 'q' })).toBe(true)
    // The bar's buttons.
    for (const name of ['Material details', 'Preview controls', 'Reset view']) expect(screen.getByRole('button', { name })).toBeTruthy()
  })
})
