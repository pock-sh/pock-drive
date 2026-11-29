import { describe, expect, it } from 'vitest'
import { fireEvent, render, screen } from '@testing-library/react'
import { MemoryRouter, Route, Routes, useLocation } from 'react-router'
import type { DriveNode, Me, SearchHit } from '../api/types'
import { SessionProvider, type Session } from '../lib/session'
import { Result } from './SearchPage'

const video: DriveNode = {
  id: 'v1',
  parent_id: 'p1',
  kind: 'file',
  name: 'VID_0412.mp4',
  size: 10,
  mime: 'video/mp4',
  restricted: false,
  created_at: '2026-10-01T00:00:00Z',
  updated_at: '2026-10-20T00:00:00Z',
  created_by: null,
  current_version: null,
  role: 'viewer',
  can: { read: true, upload: false, write: false, delete: false, share: false, manage: false },
  uri: '',
  thumbnail: false,
  indexed: 'semantic',
  trashed_at: null,
}

const session = { me: { root_id: 'root', user: { id: 'u1', name: 'Ada', base_role: 'member' } } as unknown as Me, config: {}, signOut: async () => {} } as unknown as Session

function Where() {
  const l = useLocation()
  return <output data-testid="where">{l.pathname + l.search}</output>
}

function renderHit(hit: SearchHit) {
  render(
    <SessionProvider value={session}>
      <MemoryRouter initialEntries={['/search?q=coral']}>
        <ol>
          <Result hit={hit} q="coral" />
        </ol>
        <Routes>
          <Route path="*" element={<Where />} />
        </Routes>
      </MemoryRouter>
    </SessionProvider>,
  )
}

describe('search result media snippets', () => {
  const hit: SearchHit = {
    node: video,
    score: 1,
    relevance: 0.8,
    match: 'semantic',
    location: { id: 'p1', name: 'Site visits' },
    snippets: [
      { text: '', modality: 'video', locator: { start: 42, end: 48, frames: 3, frame: 42 } },
      { text: '', modality: 'audio', locator: { start: 60, end: 90 } },
    ],
  }

  it('shows the shot’s still and when, and the sound window, not the file name', () => {
    renderHit(hit)
    const scene = screen.getByRole('button', { name: 'Scene 0:42–0:48' })
    const still = scene.querySelector('img')!
    expect(still.getAttribute('src')).toContain('/api/v1/nodes/v1/derivatives/frame-42')
    expect(still.getAttribute('loading')).toBe('lazy')
    expect(screen.getByRole('button', { name: 'Sound 1:00–1:30' })).toBeTruthy()
    // The name shows once: in the result row, not as snippet text.
    expect(screen.getAllByText('VID_0412.mp4', { exact: false })).toHaveLength(1)
  })

  it('opens the player at the start of the match', () => {
    renderHit(hit)
    fireEvent.click(screen.getByRole('button', { name: 'Scene 0:42–0:48' }))
    const where = screen.getByTestId('where').textContent!
    const params = new URLSearchParams(where.slice(where.indexOf('?')))
    expect(params.get('sel')).toBe('v1')
    expect(params.get('at')).toBe('t=42')
    fireEvent.click(screen.getByRole('button', { name: 'Sound 1:00–1:30' }))
    const again = screen.getByTestId('where').textContent!
    expect(new URLSearchParams(again.slice(again.indexOf('?'))).get('at')).toBe('t=60')
  })

  it('falls back to an icon when the still won’t load', () => {
    renderHit(hit)
    const scene = screen.getByRole('button', { name: 'Scene 0:42–0:48' })
    fireEvent.error(scene.querySelector('img')!)
    expect(scene.querySelector('img')).toBeNull()
    expect(scene.querySelector('.media-match-icon')).not.toBeNull()
  })
})
