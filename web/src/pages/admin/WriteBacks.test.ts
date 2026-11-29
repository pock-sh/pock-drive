import { describe, expect, it } from 'vitest'
import { acceptText, bytesToMib, mibToBytes, parseAccept, writeBackDefaults, writeBackProblems, writeBackSummary, writeBackWhat } from './WriteBacks'

describe('write-back policy form', () => {
  it('starts from the server’s defaults: refused, everything accepted', () => {
    expect(writeBackDefaults()).toEqual({ mode: 'refuse', accept: ['**'], max_bytes: 16 << 20, keep_days: 30, quota_bytes: 1 << 30, service_id: null })
  })

  it('says nothing for refuse and a few words otherwise', () => {
    expect(writeBackSummary(undefined)).toBeNull()
    expect(writeBackSummary({ mode: 'refuse' })).toBeNull()
    expect(writeBackSummary({ mode: 'signal' })).toBe('Records tries to change it')
    expect(writeBackSummary({ mode: 'capture' })).toBe('Keeps changes sent to it')
  })

  it('reads accept patterns one per line or comma-separated; empty takes everything', () => {
    expect(parseAccept('')).toEqual(['**'])
    expect(parseAccept('  \n ,')).toEqual(['**'])
    expect(parseAccept('*.json\nmaps/**')).toEqual(['*.json', 'maps/**'])
    expect(parseAccept('*.json, *.usd')).toEqual(['*.json', '*.usd'])
    expect(acceptText(['**'])).toBe('')
    expect(acceptText(undefined)).toBe('')
    expect(acceptText(['*.json', 'maps/**'])).toBe('*.json\nmaps/**')
  })

  it('turns MiB as typed into bytes, keeping the fallback for nonsense', () => {
    expect(mibToBytes('16', 1)).toBe(16 << 20)
    expect(mibToBytes('0.5', 1)).toBe(512 << 10)
    expect(mibToBytes('', 7)).toBe(7)
    expect(mibToBytes('-3', 7)).toBe(7)
    expect(mibToBytes('abc', 7)).toBe(7)
    expect(bytesToMib(16 << 20)).toBe('16')
    expect(bytesToMib(1.5 * (1 << 20))).toBe('1.50')
  })

  it('places the server’s problems by field', () => {
    const got = writeBackProblems([
      { path: 'write_back.mode', message: 'must be refuse, signal or capture' },
      { path: 'write_back.accept[0]', message: 'a glob' },
      { path: 'write_back.accept[2]', message: 'too long' },
      { path: 'pattern', message: 'not mine' },
    ])
    expect(got).toEqual({ mode: 'must be refuse, signal or capture', accept: 'a glob too long' })
  })

  it('describes what each write did', () => {
    expect(writeBackWhat({ op: 'put', path: 'revit-material.json', destination: null })).toBe('revit-material.json')
    expect(writeBackWhat({ op: 'mkdir', path: 'maps', destination: null })).toBe('maps/ (new folder)')
    expect(writeBackWhat({ op: 'delete', path: 'a.png', destination: null })).toBe('a.png (deleted)')
    expect(writeBackWhat({ op: 'move', path: 'a.png', destination: 'b.png' })).toBe('a.png → b.png')
  })
})
