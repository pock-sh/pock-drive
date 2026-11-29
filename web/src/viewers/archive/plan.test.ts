import { describe, expect, it } from 'vitest'
import { viewers } from '../index'
import { PDF_IN_ARCHIVE, planEntry } from './plan'
import { buildZip, memoryReader, type FixtureEntry } from './testZip'
import { readZipIndex } from './zip'

async function plans(entries: FixtureEntry[]) {
  const z = await readZipIndex(memoryReader(buildZip(entries)))
  return z.entries.map((e) => {
    const p = planEntry(e, viewers)
    return p.kind === 'preview' ? `preview ${p.viewer.id} ${p.mime}${p.note ? ' (as text)' : ''}` : p.kind
  })
}

describe('planEntry: what opening an entry does', () => {
  it('previews images, text, Markdown, CSV, JSON and media with the drive’s own viewers, with a fixed type', async () => {
    expect(await plans([{ name: 'a/photo.JPG' }, { name: 'notes.md' }, { name: 'levels.csv' }, { name: 'data.json' }, { name: 'log.txt' }, { name: 'clip.mp4' }, { name: 'voice.mp3' }])).toEqual([
      'preview drive.image image/jpeg',
      'preview drive.markdown text/plain;charset=utf-8',
      'preview drive.csv text/plain;charset=utf-8',
      'preview drive.text text/plain;charset=utf-8',
      'preview drive.text text/plain;charset=utf-8',
      'preview drive.video video/mp4',
      'preview drive.audio audio/mpeg',
    ])
  })

  it('a PDF is offered as a download, never framed from a blob: URL (the drive’s origin)', async () => {
    const z = await readZipIndex(memoryReader(buildZip([{ name: 'docs/plan.PDF' }])))
    expect(planEntry(z.entries[0]!, viewers)).toEqual({ kind: 'download', reason: PDF_IN_ARCHIVE })
  })

  it('pages, SVG and scripts are only ever shown as text', async () => {
    expect(await plans([{ name: 'index.html' }, { name: 'logo.svg' }, { name: 'x.xhtml' }, { name: 'app.js' }])).toEqual(Array(4).fill('preview drive.text text/plain;charset=utf-8 (as text)'))
  })

  it('offers a download for what needs the drive (documents, HEIC, models, databases) or has no viewer', async () => {
    expect(await plans([{ name: 'Brief.docx' }, { name: 'photo.heic' }, { name: 'scene.usda' }, { name: 'desk.glb' }, { name: 'todo.sqlite' }, { name: 'blob.bin' }])).toEqual(Array(6).fill('download'))
  })

  it('never opens an archive inside the archive', async () => {
    expect(await plans([{ name: 'inner.zip' }, { name: 'x.tar.gz' }, { name: 'y.7z' }])).toEqual(['download', 'download', 'download'])
  })

  it('refuses encrypted, unsupported and inconsistent entries', async () => {
    expect(await plans([{ name: 'a.txt', data: 'x', encrypted: true }, { name: 'b.txt', method: 12, raw: new Uint8Array(3), size: 9 }, { name: 'c.txt', data: 'x', size: 99 }])).toEqual(['refused', 'refused', 'refused'])
  })

  it('entries over 200 MB are offered as downloads, not previews', async () => {
    expect(await plans([{ name: 'huge.txt', method: 8, raw: new Uint8Array(300_000), size: 201 * 1024 * 1024 }])).toEqual(['download'])
  })
})
