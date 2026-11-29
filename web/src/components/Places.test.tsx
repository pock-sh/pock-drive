import { afterEach, describe, expect, it, vi } from 'vitest'
import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { api } from '../api/client'
import { govApi } from '../api/governance'
import type { DriveNode } from '../api/types'
import { LocationRow } from './Places'

// MapLibre needs WebGL: a stand-in that shows what it was given.
vi.mock('./GeoMap', () => ({
  default: (p: { mode: string; value?: { lat: number; lon: number }; model?: { placement: { heading?: number } } | null }) => (
    <div data-testid={`map-${p.mode}`}>
      {p.value ? `${p.value.lat},${p.value.lon}` : 'no pin'}
      {p.model && ` model facing ${p.model.placement.heading}`}
    </div>
  ),
}))

function node(patch: Partial<DriveNode> = {}): DriveNode {
  return {
    id: 'n1',
    parent_id: 'root',
    kind: 'file',
    name: 'site.jpg',
    size: 100,
    mime: 'image/jpeg',
    restricted: false,
    created_at: '',
    updated_at: '',
    created_by: null,
    current_version: null,
    role: 'editor',
    can: { read: true, upload: false, write: true, delete: true, share: false, manage: false },
    uri: '',
    thumbnail: false,
    indexed: 'semantic',
    trashed_at: null,
    ...patch,
  }
}

function renderRow(n: DriveNode) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  qc.setQueryData(['config'], { auth_mode: 'dev', public_base_url: '', embedder: false, map: { style: '', style_dark: '', address_search: false } })
  return render(
    <QueryClientProvider client={qc}>
      <dl>
        <LocationRow node={n} />
      </dl>
    </QueryClientProvider>,
  )
}

afterEach(() => vi.restoreAllMocks())

describe('LocationRow', () => {
  it('offers to add one to editors, and says nothing to viewers', () => {
    renderRow(node())
    expect(screen.getByRole('button', { name: 'Add location' })).toBeTruthy()
    const { container } = renderRow(node({ id: 'n2', can: { read: true, upload: false, write: false, delete: false, share: false, manage: false } }))
    expect(container.textContent).toBe('')
  })

  it('shows where a file says it is, and lets an editor set it by hand', async () => {
    renderRow(node({ geo: { lat: -33.8688, lon: 151.1956, source: 'photo', updated_at: '' } }))
    expect(await screen.findByTestId('map-show')).toBeTruthy()
    expect(screen.getByText('33.86880° S, 151.19560° E')).toBeTruthy()
    expect(screen.getByText('From the photo’s GPS')).toBeTruthy()
    const setGeo = vi.spyOn(api, 'setGeo').mockResolvedValue(node({ geo: { lat: -33.87, lon: 151.2, source: 'manual', updated_at: '' } }))
    fireEvent.click(screen.getByRole('button', { name: 'Set by hand' }))
    // Paste coordinates: the pin moves there (no address search on this drive).
    fireEvent.change(screen.getByLabelText('Address, coordinates or map link'), { target: { value: '-33.87, 151.2' } })
    fireEvent.click(screen.getByRole('button', { name: 'Find' }))
    expect(await screen.findByText('33.87000° S, 151.20000° E')).toBeTruthy()
    fireEvent.change(screen.getByLabelText('Place name (optional)'), { target: { value: ' Pyrmont ' } })
    fireEvent.click(screen.getByRole('button', { name: 'Save' }))
    await waitFor(() => expect(setGeo).toHaveBeenCalledWith('n1', { lat: -33.87, lon: 151.2, label: 'Pyrmont', alt: null, heading: null, scale: null, anchor: '' }))
  })

  it('says what to do when address search is off', async () => {
    renderRow(node())
    fireEvent.click(screen.getByRole('button', { name: 'Add location' }))
    fireEvent.change(screen.getByLabelText('Address, coordinates or map link'), { target: { value: '100 Harris St' } })
    fireEvent.click(screen.getByRole('button', { name: 'Find' }))
    expect((await screen.findByRole('alert')).textContent).toMatch(/Paste coordinates or a map link/)
  })

  it('turns, sizes and raises a 3D model where it stands', async () => {
    vi.spyOn(govApi, 'derivatives').mockResolvedValue({ version_id: 'v1', items: [{ kind: 'model', mime: 'model/gltf-binary', size: 5_000_000 }] } as never)
    const setGeo = vi.spyOn(api, 'setGeo').mockResolvedValue(node())
    renderRow(
      node({
        name: 'facade.usdz',
        mime: 'model/vnd.usdz+zip',
        current_version: { id: 'v1' } as never,
        geo: { lat: -37.81, lon: 144.96, source: 'manual', updated_at: '', heading: 90, model_size: 5_000_000 },
      }),
    )
    expect(screen.getByText('Faces 90°')).toBeTruthy()
    fireEvent.click(screen.getByRole('button', { name: 'Change' }))
    expect(await screen.findByText('Place the model')).toBeTruthy()
    expect(screen.getByTestId('map-pick').textContent).toContain('model facing 90')
    fireEvent.click(screen.getByRole('button', { name: 'Turn 15° clockwise' }))
    fireEvent.click(screen.getByRole('button', { name: 'Turn 1° anticlockwise' }))
    expect(screen.getByTestId('map-pick').textContent).toContain('model facing 104')
    fireEvent.change(screen.getByLabelText('Its numbers are in'), { target: { value: 'mm' } })
    fireEvent.change(screen.getByLabelText('Height above ground (m)'), { target: { value: '3' } })
    fireEvent.click(screen.getByRole('button', { name: 'Save' }))
    await waitFor(() =>
      expect(setGeo).toHaveBeenCalledWith('n1', { lat: -37.81, lon: 144.96, label: '', alt: 3, heading: 104, scale: 0.001, anchor: 'center' }),
    )
  })

  it('places a .glb from the file itself, with no copy from the worker', async () => {
    vi.spyOn(govApi, 'derivatives').mockResolvedValue({ version_id: 'v1', items: [] } as never)
    renderRow(node({ name: 'tower.glb', mime: 'model/gltf-binary', size: 3000, current_version: { id: 'v1' } as never }))
    fireEvent.click(screen.getByRole('button', { name: 'Add location' }))
    expect(await screen.findByText('Place the model')).toBeTruthy()
  })
})

it.each(['las', 'laz', 'e57', 'ply', 'splat', 'spz', 'ksplat'])('does not query model derivatives for a .%s pin', async ext => {
  const derivatives = vi.spyOn(govApi, 'derivatives').mockResolvedValue({ items: [] } as never)
  renderRow(node({ name: `survey.${ext}`, mime: 'application/octet-stream', geo: { lat: 1, lon: 2, source: 'manual', updated_at: '' } }))
  expect(await screen.findByTestId('map-show')).toBeTruthy()
  expect(derivatives).not.toHaveBeenCalled()
  fireEvent.click(screen.getByRole('button', { name: 'Change' }))
  expect(await screen.findByTestId('map-pick')).toBeTruthy()
  expect(screen.queryByText('Place the model')).toBeNull()
  expect(derivatives).not.toHaveBeenCalled()
})
