import { expect, it, vi } from 'vitest'
import { fireEvent, render, screen } from '@testing-library/react'
import { MediaPreview, type MediaSource } from './Preview'

vi.mock('./PointCloudViewer', () => ({ default: ({ url, name, onFailure, onMesh }: { onMesh: () => void; url: string; name: string; onFailure: (reason: string) => void }) => <div data-testid="cloud">{name} {url}<button onClick={() => onFailure('This server can’t stream it yet; it’s 500 MB, over this device’s 384 MB preview budget.')}>Fail</button><button onClick={onMesh}>Mesh</button></div> }))
vi.mock('./ModelViewer', () => ({ default: () => <div data-testid="mesh">Worker GLB</div> }))
vi.mock('./AecPreview', () => ({ DerivedPreview: ({ children }: { children: (src: string, onFail: () => void) => unknown }) => children('/worker-preview.jpg', vi.fn()), FileMetadataPanel: () => null, PdfPageStrip: () => null, useDerivatives: vi.fn(() => ({ data: { version_id: 'v1', items: [{ kind: 'model', size: 500 }] } })), usePdfPage: vi.fn() }))

const source: MediaSource = { id: 'cloud', name: 'cloud.e57', mime: 'application/octet-stream', size: 1_000_000_000, kind: 'file', src: '/api/v1/nodes/cloud/content?version=v1', textKey: ['cloud'], derivatives: { nodeId: 'cloud', versionId: 'v1' } }
it.each(['e57', 'las', 'copc.laz', 'ply', 'splat', 'spz', 'ksplat'])('opens %s natively without requesting a worker preview', async ext => {
  render(<MediaPreview source={{ ...source, name: `cloud.${ext}` }} large />)
  expect((await screen.findByTestId('cloud')).textContent).toContain(`cloud.${ext} ${source.src}`)
  expect(screen.queryByRole('img')).toBeNull()
})

it('keeps the worker image in the details pane without opening a reader', async () => {
  render(<MediaPreview source={source} />)
  expect((await screen.findByRole('img')).getAttribute('src')).toBe('/worker-preview.jpg')
  expect(screen.queryByTestId('cloud')).toBeNull()
})

it('unmounts a failed native reader and shows the worker image with the reason', async () => {
  render(<MediaPreview source={source} large />)
  fireEvent.click(await screen.findByText('Fail'))
  expect((await screen.findByRole('img')).getAttribute('src')).toBe('/worker-preview.jpg')
  expect(screen.getByRole('status').textContent).toContain('500 MB, over this device’s 384 MB')
  expect(screen.queryByTestId('cloud')).toBeNull()
})

it('can open without a worker or derivative endpoint', async () => {
  render(<MediaPreview source={{ ...source, derivatives: undefined }} large />)
  expect(await screen.findByTestId('cloud')).toBeTruthy()
  fireEvent.click(screen.getByText('Fail'))
  expect(screen.getByRole('status').textContent).toContain('can’t stream')
})

it('hands a sniffed PLY mesh to the worker GLB model viewer', async () => {
  render(<MediaPreview source={{ ...source, name: 'mesh.ply' }} large />)
  fireEvent.click(await screen.findByText('Mesh'))
  expect(await screen.findByTestId('mesh')).toBeTruthy()
  expect(screen.queryByTestId('cloud')).toBeNull()
})
