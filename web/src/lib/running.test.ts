import { describe, expect, it } from 'vitest'
import type { LiveActivity, LiveJob, LiveUpload } from '../api/types'
import { failedCount, remoteUploads, runningCount, unsettled } from './running'
import type { UploadTask } from './upload'

function task(name: string, size: number, parentId: string, status: UploadTask['status'] = 'uploading'): UploadTask {
  return { id: `${name}-${status}`, name, size, mime: '', parentId, status, loaded: 0, attempts: 1 }
}

function up(name: string, size: number, parentId: string): LiveUpload {
  return { upload_id: `u-${name}`, name, size, uploaded_bytes: null, parent_id: parentId, parent_name: 'Site', user: null, via_link: false, created_at: '' }
}

function job(status: LiveJob['status']): LiveJob {
  return { node_id: 'n', version_id: 'v', name: 'Plans.pdf', stage: 'extract', status, attempts: 1, since: '' }
}

describe('remoteUploads', () => {
  it('drops server uploads this tab is already showing (name + size + folder)', () => {
    const local = [task('a.e57', 100, 'p1'), task('b.pdf', 5, 'p1', 'done')]
    const server = [up('a.e57', 100, 'p1'), up('a.e57', 100, 'p2'), up('a.e57', 99, 'p1'), up('b.pdf', 5, 'p1')]
    // a.e57 in p1 is ours; the others differ by folder or size; b.pdf finished here, so the server one is someone else's leftover
    expect(remoteUploads(local, server).map((u) => `${u.name}/${u.size}/${u.parent_id}`)).toEqual(['a.e57/100/p2', 'a.e57/99/p1', 'b.pdf/5/p1'])
  })

  it('matches one-for-one when the same file is uploading twice', () => {
    const local = [task('x', 1, 'p')]
    expect(remoteUploads(local, [up('x', 1, 'p'), up('x', 1, 'p')])).toHaveLength(1)
  })
})

describe('counts', () => {
  const live: LiveActivity = { uploads: [up('z', 1, 'p')], processing: [job('queued'), job('running'), job('retrying'), job('failed')], queue: null }

  it('counts moving uploads and unfinished jobs, not failures or server uploads', () => {
    const local = [task('a', 1, 'p'), task('b', 1, 'p', 'queued'), task('c', 1, 'p', 'error'), task('d', 1, 'p', 'done')]
    expect(runningCount(local, live)).toBe(2 + 3)
    expect(runningCount([], null)).toBe(0)
    expect(failedCount(live)).toBe(1)
  })

  it('keeps failed and conflicted local uploads in view until they settle', () => {
    expect(unsettled([task('a', 1, 'p', 'error'), task('b', 1, 'p', 'conflict'), task('c', 1, 'p', 'canceled')]).map((t) => t.name)).toEqual(['a', 'b'])
  })
})
