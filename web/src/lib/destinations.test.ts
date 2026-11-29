import { afterEach, describe, expect, it, vi } from 'vitest'
import { DESTINATIONS_MAX, forgetDestination, readDestinations, rememberDestination } from './destinations'

describe('recent destinations', () => {
  afterEach(() => {
    vi.restoreAllMocks()
    localStorage.clear()
  })

  it('keeps the newest picks first, once each, at most five, per person', () => {
    for (const id of ['a', 'b', 'c', 'd', 'e', 'f']) rememberDestination('u1', id)
    rememberDestination('u1', 'd')
    expect(readDestinations('u1')).toEqual(['d', 'f', 'e', 'c', 'b'])
    expect(readDestinations('u1')).toHaveLength(DESTINATIONS_MAX)
    expect(readDestinations('u2')).toEqual([])
    expect(forgetDestination('u1', 'e')).toEqual(['d', 'f', 'c', 'b'])
  })

  it('survives storage that is broken, blocked or holds junk', () => {
    localStorage.setItem('drive.recentDestinations.u1', '{not json')
    expect(readDestinations('u1')).toEqual([])
    localStorage.setItem('drive.recentDestinations.u1', JSON.stringify(['a', 3, '', 'b']))
    expect(readDestinations('u1')).toEqual(['a', 'b'])
    vi.spyOn(Storage.prototype, 'setItem').mockImplementation(() => {
      throw new Error('QuotaExceededError')
    })
    expect(rememberDestination('u1', 'c')).toEqual(['c', 'a', 'b'])
    vi.spyOn(Storage.prototype, 'getItem').mockImplementation(() => {
      throw new Error('SecurityError')
    })
    expect(readDestinations('u1')).toEqual([])
  })
})
