import { afterEach, describe, expect, it, vi } from 'vitest'
import { QueryClient } from '@tanstack/react-query'
import { api, ApiError } from '../api/client'
import { keys } from '../api/queries'
import type { Me } from '../api/types'
import { handleUnauthenticated } from './session'

const me = (id: string) => ({ user: { id, name: id }, root_id: 'root' }) as unknown as Me

function client(who: Me) {
  const qc = new QueryClient()
  qc.setQueryData(keys.me, who)
  qc.setQueryData(['pins'], ['old'])
  return qc
}

describe('a 401 from the private API', () => {
  afterEach(() => vi.restoreAllMocks())

  it('signs out when nobody is signed in any more (the session expired)', async () => {
    vi.spyOn(api, 'me').mockRejectedValue(new ApiError(401, 'unauthenticated', 'sign in'))
    const qc = client(me('harrison'))
    await handleUnauthenticated(qc)
    expect(qc.getQueryData(keys.me)).toBeNull()
  })

  it('keeps the person signed in when the 401 was a stray answer to a request from before', async () => {
    vi.spyOn(api, 'me').mockResolvedValue(me('carl'))
    const qc = client(me('carl'))
    await handleUnauthenticated(qc)
    expect(qc.getQueryData<Me>(keys.me)?.user.id).toBe('carl')
    expect(qc.getQueryData(['pins'])).toEqual(['old'])
  })

  it('switches cleanly to whoever signed in since (another tab), never to sign-in', async () => {
    vi.spyOn(api, 'me').mockResolvedValue(me('carl'))
    const qc = client(me('harrison'))
    await handleUnauthenticated(qc)
    expect(qc.getQueryData<Me>(keys.me)?.user.id).toBe('carl')
    // What was cached for the person before goes.
    expect(qc.getQueryData(['pins'])).toBeUndefined()
  })

  it('asks once for several 401s at the same time', async () => {
    const ask = vi.spyOn(api, 'me').mockResolvedValue(me('harrison'))
    const qc = client(me('harrison'))
    await Promise.all([handleUnauthenticated(qc), handleUnauthenticated(qc), handleUnauthenticated(qc)])
    expect(ask).toHaveBeenCalledTimes(1)
  })
})
