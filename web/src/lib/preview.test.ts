import { describe, expect, it } from 'vitest'
import type { TextChunk } from '../api/types'
import { csvDelimiter, groupChunks, parseCsv, rendererFor, stepState } from './preview'

describe('rendererFor', () => {
  const priv = { textAvailable: true }
  it('renders media the browser can show directly', () => {
    expect(rendererFor('file', 'image/png', 'a.png')).toBe('image')
    expect(rendererFor('file', 'video/mp4', 'a.mp4')).toBe('video')
    expect(rendererFor('file', 'audio/mpeg', 'a.mp3')).toBe('audio')
    expect(rendererFor('file', 'application/pdf', 'Plans.PDF')).toBe('pdf')
    expect(rendererFor('file', '', 'notes.txt')).toBe('text')
    expect(rendererFor('file', 'application/json', 'data')).toBe('text')
  })
  it('opens glTF models in the 3D viewer', () => {
    expect(rendererFor('file', 'application/octet-stream', 'Desk.GLB')).toBe('model')
    expect(rendererFor('file', 'application/json', 'scene.gltf')).toBe('model')
    expect(rendererFor('file', 'model/gltf-binary', 'download')).toBe('model')
  })
  it('opens Revit and USD natively, with or without the worker’s derivatives', () => {
    expect(rendererFor('file', '', 'tower.usdz')).toBe('model')
    expect(rendererFor('file', '', 'stage.usda')).toBe('model')
    expect(rendererFor('file', 'application/octet-stream', 'Chair.rfa')).toBe('model')
    expect(rendererFor('file', 'application/octet-stream', 'Site.RVT')).toBe('model')
    expect(rendererFor('file', '', 'model.ifc')).toBe('none')
  })
  it('gives USD and Revit the model view even with text (its Text tab), and only them', () => {
    expect(rendererFor('file', '', 'layer.usda', { textAvailable: true, indexed: 'text' })).toBe('model')
    expect(rendererFor('file', '', 'site.rvt')).toBe('model')
    expect(rendererFor('file', '', 'model.ifc', { textAvailable: true, indexed: 'text' })).toBe('extracted')
  })
  it('picks markdown and CSV before plain text', () => {
    expect(rendererFor('file', 'text/plain', 'README.md')).toBe('markdown')
    expect(rendererFor('file', 'text/markdown', 'notes')).toBe('markdown')
    expect(rendererFor('file', '', 'export.csv')).toBe('csv')
    expect(rendererFor('file', '', 'export.tsv')).toBe('csv')
    expect(rendererFor('file', 'text/csv', 'export')).toBe('csv')
  })
  it('shows extracted text for office documents when there is a text endpoint', () => {
    expect(rendererFor('file', '', 'Brief.docx', priv)).toBe('extracted')
    expect(rendererFor('file', '', 'Budget.xlsx', priv)).toBe('extracted')
    expect(rendererFor('file', '', 'Pitch.pptx', priv)).toBe('extracted')
    // Share links have no text endpoint: fallback.
    expect(rendererFor('file', '', 'Brief.docx')).toBe('none')
  })
  it('uses extracted text for anything else only once it is indexed', () => {
    expect(rendererFor('file', 'application/octet-stream', 'model.ifc', { ...priv, indexed: 'text' })).toBe('extracted')
    expect(rendererFor('file', 'application/octet-stream', 'model.ifc', { ...priv, indexed: 'semantic' })).toBe('extracted')
    expect(rendererFor('file', 'application/octet-stream', 'model.ifc', { ...priv, indexed: 'none' })).toBe('none')
    expect(rendererFor('file', 'application/octet-stream', 'model.ifc', { ...priv, indexed: 'pending' })).toBe('none')
  })
  it('falls back for folders and formats browsers can’t draw', () => {
    expect(rendererFor('folder', '', 'Projects')).toBe('none')
    expect(rendererFor('file', 'image/vnd.adobe.photoshop', 'cover.psd')).toBe('none')
    expect(rendererFor('file', 'application/zip', 'a.zip', priv)).toBe('none')
  })
})

describe('stepState', () => {
  const ids = ['a', 'b', 'c']
  it('gives neighbours without wrapping', () => {
    expect(stepState(ids, 'a')).toEqual({ index: 0, count: 3, prev: null, next: 'b' })
    expect(stepState(ids, 'b')).toEqual({ index: 1, count: 3, prev: 'a', next: 'c' })
    expect(stepState(ids, 'c')).toEqual({ index: 2, count: 3, prev: 'b', next: null })
  })
  it('handles a file that is not in the listing', () => {
    expect(stepState(ids, 'zz')).toEqual({ index: -1, count: 3, prev: null, next: null })
    expect(stepState([], 'a')).toEqual({ index: -1, count: 0, prev: null, next: null })
  })
  it('follows the listing order it is given (the current sort)', () => {
    expect(stepState(['c', 'b', 'a'], 'b').next).toBe('a')
  })
})

describe('parseCsv', () => {
  it('parses simple rows and ignores a trailing newline', () => {
    expect(parseCsv('a,b\n1,2\n')).toEqual({ rows: [['a', 'b'], ['1', '2']], truncated: false })
  })
  it('handles quotes, escaped quotes, delimiters and newlines inside quotes', () => {
    const r = parseCsv('name,note\n"Smith, J","said ""hi""\nthen left"\n')
    expect(r.rows).toEqual([
      ['name', 'note'],
      ['Smith, J', 'said "hi"\nthen left'],
    ])
  })
  it('handles CRLF, a BOM and empty fields', () => {
    expect(parseCsv('﻿a,b,c\r\n1,,3\r\n').rows).toEqual([
      ['a', 'b', 'c'],
      ['1', '', '3'],
    ])
    expect(parseCsv('a,b\n1,').rows).toEqual([
      ['a', 'b'],
      ['1', ''],
    ])
  })
  it('stops at maxRows and says so', () => {
    const text = Array.from({ length: 10 }, (_, i) => `r${i}`).join('\n')
    expect(parseCsv(text, { maxRows: 3 })).toEqual({ rows: [['r0'], ['r1'], ['r2']], truncated: true })
    expect(parseCsv('a\nb\n', { maxRows: 2 }).truncated).toBe(false)
  })
  it('takes other delimiters', () => {
    expect(parseCsv('a\tb\n1\t2', { delimiter: '\t' }).rows).toEqual([
      ['a', 'b'],
      ['1', '2'],
    ])
  })
})

describe('csvDelimiter', () => {
  it('uses tab for .tsv and sniffs the first line otherwise', () => {
    expect(csvDelimiter('x.tsv', 'a,b')).toBe('\t')
    expect(csvDelimiter('x.csv', 'a;b;c\n1,2;3')).toBe(';')
    expect(csvDelimiter('x.csv', 'a,b\n1;2')).toBe(',')
    expect(csvDelimiter('x.csv', 'single')).toBe(',')
  })
})

describe('groupChunks', () => {
  const c = (ordinal: number, locator: TextChunk['locator'], content: string): TextChunk => ({ ordinal, modality: 'text', locator, content })
  it('sorts by ordinal and merges consecutive chunks with the same locator', () => {
    const out = groupChunks([c(2, { page: 2 }, 'second page'), c(0, { page: 1 }, 'one'), c(1, { page: 1 }, 'two')])
    expect(out.map((s) => [s.label, s.text])).toEqual([
      ['Page 1', 'one\ntwo'],
      ['Page 2', 'second page'],
    ])
  })
  it('labels slides and sheets, and keeps locator-less text unlabelled', () => {
    expect(groupChunks([c(0, { slide: 3 }, 'x')])[0]!.label).toBe('Slide 3')
    expect(groupChunks([c(0, { sheet: 'Budget' }, 'x')])[0]!.label).toBe('Sheet Budget')
    expect(groupChunks([c(0, null, 'x'), c(1, null, 'y')])).toEqual([{ key: '0', label: null, text: 'x\ny' }])
  })
})
