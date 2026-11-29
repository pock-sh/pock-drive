import { afterEach, describe, expect, it, vi } from 'vitest'
import { createElement, type ReactNode } from 'react'
import { renderHook, waitFor } from '@testing-library/react'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { api } from '../api/client'
import type { DriveNode } from '../api/types'
import { useNodeActions } from './actions'

const node = { id: 'n1', parent_id: 'p', kind: 'file', name: 'a.pdf' } as DriveNode

function setup() {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  const inv = vi.spyOn(qc, 'invalidateQueries')
  const wrapper = ({ children }: { children: ReactNode }) => createElement(QueryClientProvider, { client: qc }, children)
  const { result } = renderHook(() => useNodeActions(), { wrapper })
  const invalidated = () => inv.mock.calls.map((c) => JSON.stringify(c[0]?.queryKey))
  return { actions: result.current, invalidated }
}

// A filtered folder (?tag=) and a folder sorted past 1,000 children list
// through search's browse (['search', 'pages', …]): file actions refresh it too.
describe('file actions refresh flat listings', () => {
  afterEach(() => vi.restoreAllMocks())

  it('after trash', async () => {
    vi.spyOn(api, 'trashNode').mockResolvedValue(undefined as never)
    const { actions, invalidated } = setup()
    await actions.trash([node])
    expect(invalidated()).toContain(JSON.stringify(['search', 'pages']))
  })

  it('after rename', async () => {
    vi.spyOn(api, 'updateNode').mockResolvedValue({ ...node, name: 'b.pdf' })
    const { actions, invalidated } = setup()
    await actions.rename(node, 'b.pdf')
    await waitFor(() => expect(invalidated()).toContain(JSON.stringify(['search', 'pages'])))
  })

  it('after move', async () => {
    vi.spyOn(api, 'updateNode').mockResolvedValue({ ...node, parent_id: 't' })
    const { actions, invalidated } = setup()
    await actions.move([node], { id: 't', name: 'T' })
    expect(invalidated()).toContain(JSON.stringify(['search', 'pages']))
  })
})
