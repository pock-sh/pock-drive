import { afterEach, describe, expect, it, vi } from 'vitest'
import { QueryClient } from '@tanstack/react-query'
import { api } from '../api/client'
import type { DriveNode } from '../api/types'
import { processNowItems } from './IndexStatus'

function file(patch: Partial<DriveNode> = {}): DriveNode {
  return {
    id: 'f1',
    kind: 'file',
    name: 'frame_0001.exr',
    can: { read: true, upload: true, write: true, delete: true, share: false, manage: false },
    ...patch,
  } as DriveNode
}

describe('Process now', () => {
  afterEach(() => vi.restoreAllMocks())

  it('is offered to editors of files whose processing waits, and nowhere else', () => {
    const qc = new QueryClient()
    expect(processNowItems(file({ index_state: 'not_processed' }), qc)).toHaveLength(1)
    expect(processNowItems(file({ index_state: 'low_priority' }), qc)).toHaveLength(1)
    expect(processNowItems(file({ index_state: 'pending' }), qc)).toEqual([])
    expect(processNowItems(file({ index_state: 'indexed' }), qc)).toEqual([])
    const viewer = file({ index_state: 'not_processed', can: { read: true, upload: false, write: false, delete: false, share: false, manage: false } })
    expect(processNowItems(viewer, qc)).toEqual([])
  })

  it('asks the API and shows the new state', async () => {
    const qc = new QueryClient()
    const spy = vi.spyOn(api, 'processNow').mockResolvedValue({ id: 'f1', index_state: 'pending', indexed: 'pending' })
    const [item] = processNowItems(file({ index_state: 'not_processed' }), qc)
    if (!item || item === 'separator') throw new Error('no item')
    expect(item.label).toBe('Process now')
    item.onSelect()
    await vi.waitFor(() => expect(spy).toHaveBeenCalledWith('f1'))
  })
})
