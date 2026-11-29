import { describe, expect, it } from 'vitest'
import { appLabel, clientLabel, deviceHealth, formatCountdown, isCompleteCode, normalizeCode, stateLabel } from './devices'

describe('link codes', () => {
  it('ignores case, dashes and spaces', () => {
    expect(normalizeCode('bcdf-ghjk')).toBe('BCDF-GHJK')
    expect(normalizeCode('bcdfghjk')).toBe('BCDF-GHJK')
    expect(normalizeCode(' BC DF–GH JK ')).toBe('BCDF-GHJK')
    expect(normalizeCode('abc')).toBe('ABC')
    expect(isCompleteCode('bcdf ghjk')).toBe(true)
    expect(isCompleteCode('bcdf-ghj')).toBe(false)
  })

  it('counts down in m:ss and stops at zero', () => {
    expect(formatCountdown(545_000)).toBe('9:05')
    expect(formatCountdown(59_100)).toBe('1:00')
    expect(formatCountdown(-5)).toBe('0:00')
  })
})

describe('device health', () => {
  const now = new Date('2026-10-26T12:00:00Z')
  const at = (minAgo: number) => new Date(now.getTime() - minAgo * 60_000).toISOString()
  const d = (extra: Partial<Parameters<typeof deviceHealth>[0]>) => ({ state: 'mounted', error_code: '', last_heartbeat_at: at(1), revoked_at: null, ...extra })

  it('is online with a recent heartbeat', () => expect(deviceHealth(d({}), now)).toBe('ok'))
  it('is offline after 10 minutes of silence', () => {
    expect(deviceHealth(d({ last_heartbeat_at: at(9.9) }), now)).toBe('ok')
    expect(deviceHealth(d({ last_heartbeat_at: at(10) }), now)).toBe('offline')
    // Offline wins over a stale error report.
    expect(deviceHealth(d({ last_heartbeat_at: at(30), state: 'error', error_code: 'dokan_mount_failed' }), now)).toBe('offline')
  })
  it('reports errors from live devices', () => expect(deviceHealth(d({ state: 'error', error_code: 'dokan_mount_failed' }), now)).toBe('error'))
  it('waits for the first heartbeat', () => expect(deviceHealth(d({ last_heartbeat_at: null }), now)).toBe('waiting'))
  it('knows unlinked devices', () => {
    expect(deviceHealth(d({ revoked_at: at(5) }), now)).toBe('revoked')
    expect(deviceHealth(d({ state: 'revoked' }), now)).toBe('revoked')
  })
  it('labels states and clients', () => {
    expect(stateLabel('mount_failed')).toBe('Mount failed')
    expect(stateLabel('')).toBe('Unknown')
    expect(clientLabel('pock-drive-windows')).toBe('Pock Drive')
    expect(clientLabel('pock-drive')).toBe('Pock Drive')
    expect(clientLabel('test')).toBe('test')
    expect(appLabel({ client: 'pock-drive', platform: 'windows' })).toBe('Pock Drive on Windows')
    expect(appLabel({ client: 'pock-drive-mac' })).toBe('Pock Drive on macOS')
    expect(appLabel({ client: 'pock-drive', platform: 'freebsd' })).toBe('Pock Drive on freebsd')
    expect(appLabel({ client: 'pock-drive' })).toBe('Pock Drive')
  })
})
