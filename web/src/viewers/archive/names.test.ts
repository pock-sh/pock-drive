import { describe, expect, it } from 'vitest'
import { decodeCp437, decodeZipText, safeDownloadName, splitEntryName, visibleName } from './names'

const ch = (...codes: number[]) => String.fromCharCode(...codes)

describe('entry names: decoding', () => {
  it('UTF-8 when flagged, ASCII as is, unflagged UTF-8 as UTF-8, anything else as code page 437', () => {
    const enc = new TextEncoder()
    expect(decodeZipText(enc.encode('plain.txt'), false)).toBe('plain.txt')
    expect(decodeZipText(enc.encode('café.txt'), true)).toBe('café.txt')
    expect(decodeZipText(enc.encode('café.txt'), false)).toBe('café.txt')
    expect(decodeZipText(new Uint8Array([0x8e, 0x99, 0x9a]), false)).toBe('ÄÖÜ')
    expect(decodeCp437(new Uint8Array([0xe1, 0xb0, 0xff]))).toBe(`ß░${ch(0xa0)}`)
  })

  it('never throws on bad bytes', () => {
    for (let i = 0; i < 256; i++) {
      const b = new Uint8Array([i, 0xc3, i, 0xff, 0x00])
      expect(typeof decodeZipText(b, true)).toBe('string')
      expect(typeof decodeZipText(b, false)).toBe('string')
    }
  })
})

describe('entry names: showing them', () => {
  it('shows control characters as visible symbols and drops nothing silently', () => {
    expect(visibleName(`a${ch(7)}b${ch(0x1b)}c${ch(0x7f)}`)).toBe(`a${ch(0x2407)}b${ch(0x241b)}c${ch(0x2421)}`)
  })

  it('neutralises characters that reorder or hide text', () => {
    const spoof = `invoice${ch(0x202e)}fdp.exe`
    expect(visibleName(spoof)).toBe(`invoice${ch(0xfffd)}fdp.exe`)
    expect(visibleName(`a${ch(0x200b)}b${ch(0xfeff)}`)).toBe(`a${ch(0xfffd)}b${ch(0xfffd)}`)
  })

  it('shortens very long names in the middle', () => {
    const long = `${'a'.repeat(5000)}.txt`
    const shown = visibleName(long)
    expect(shown.length).toBeLessThan(200)
    expect(shown.endsWith('.txt')).toBe(true)
  })

  it('splits on / and \\, drops empty and "." segments, and says what is unsafe', () => {
    expect(splitEntryName('a/./b//c.txt')).toEqual({ segments: ['a', 'b', 'c.txt'], isDir: false, unsafe: null })
    expect(splitEntryName('dir/')).toEqual({ segments: ['dir'], isDir: true, unsafe: null })
    expect(splitEntryName('../x').unsafe).toContain('..')
    expect(splitEntryName('/etc/passwd').unsafe).toContain('absolute')
    expect(splitEntryName('C:\\x.txt').unsafe).toContain('drive letter')
    expect(splitEntryName('a\\b.txt').segments).toEqual(['a', 'b.txt'])
  })
})

describe('entry names: saving them', () => {
  it('uses only the last segment, without separators, controls or reserved names', () => {
    expect(safeDownloadName(['..', '..', 'etc', 'passwd'])).toBe('passwd')
    expect(safeDownloadName(['a', 'b:c*?.txt'])).toBe('b_c__.txt')
    expect(safeDownloadName([`x${ch(0)}${ch(0x202e)}y.txt`])).toBe('xy.txt')
    expect(safeDownloadName(['CON.txt'])).toBe('_CON.txt')
    expect(safeDownloadName(['..'])).toBe('download')
    expect(safeDownloadName([])).toBe('download')
    expect(safeDownloadName(['  .hidden. '])).toBe('hidden')
    const long = safeDownloadName([`${'n'.repeat(500)}.jpeg`])
    expect(long.length).toBeLessThanOrEqual(180)
    expect(long.endsWith('.jpeg')).toBe(true)
  })
})
