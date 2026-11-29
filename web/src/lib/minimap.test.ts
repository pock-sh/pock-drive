import { describe, expect, it, vi } from 'vitest'
import { cameraPose, readCameraPath, videoRangeReader } from './minimap'

const signal = new AbortController().signal
const track = { columns: ['heading_deg', 'z', 'y', 'x'], rows: [[0, 0, 2, 4], [90, 3, 1, 2]] }
const map = { name: 'Ground', mime: 'image/png', sha256: '0'.repeat(64), width: 100, height: 50,
  height_min: null, height_max: 3, offset: 0, length: 1, m: [1,0,0,0,-1,50] }

function box(manifest: unknown) {
  const enc = new TextEncoder()
  const json = enc.encode(JSON.stringify(manifest)), size = 44 + json.length + 1 + 16
  const bytes = new Uint8Array(size + 100), head = bytes.subarray(100), v = new DataView(head.buffer, 100)
  v.setUint32(0, 1)
  head.set(enc.encode('uuid'), 4)
  v.setBigUint64(8, BigInt(size))
  head.set(enc.encode('pockd-minimap-v1POCKMM01'), 16)
  v.setUint32(40, json.length)
  head.set(json, 44)
  head.set(enc.encode('POCKMM01'), size - 16)
  v.setBigUint64(size - 8, BigInt(size))
  const read = vi.fn(async (from: number, length: number) => bytes.slice(from, from + length))
  return { bytes, read }
}

describe('embedded camera path', () => {
  it('reads only the footer of ordinary videos', async () => {
    const read = vi.fn(async () => new Uint8Array(16))
    expect(await readCameraPath(3000, read, signal)).toBeNull()
    expect(read.mock.calls).toEqual([[2984,16,signal]])
  })
  it('uses encoded frame indices, named columns and open-ended height bands', async () => {
    const upper = { ...map, name: 'Upper', height_min: 3, height_max: null }
    const { bytes, read } = box({ version:1, fps:24, frame_start:101, step:3, track, maps:[map, upper, {...map, offset:99999}] })
    const path = await readCameraPath(bytes.length,read,signal)
    expect(read).toHaveBeenCalledTimes(3)
    expect(path?.plans).toHaveLength(2)
    expect(cameraPose(path!, 0)).toMatchObject({x:4,y:2,heading:0,plan:{name:'Ground'}})
    expect(cameraPose(path!, 1/24)).toMatchObject({x:2,y:1,heading:90,plan:{name:'Upper'}})
  })
  it('rejects a mismatched box size before reading the JSON', async () => {
    const {bytes,read} = box({version:1, fps:24, track})
    bytes[115] ^= 1
    expect(await readCameraPath(bytes.length,read,signal)).toBeNull()
    expect(read).toHaveBeenCalledTimes(2)
  })
  it('cancels a whole-file response when the storage server ignores Range', async () => {
    const cancel = vi.fn()
    const fetcher = vi.fn(async () => new Response(new ReadableStream({cancel}), {status:200}))
    await expect(videoRangeReader('movie',fetcher)(100,16,signal)).rejects.toThrow()
    expect(cancel).toHaveBeenCalledOnce()
  })
})
