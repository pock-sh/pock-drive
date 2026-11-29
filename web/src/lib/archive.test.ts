import { describe, expect, it } from 'vitest'
import type { ArchiveInfo, ArchiveState, ArchiveTier } from '../api/types'
import { describeEvent, EVENT_TYPES } from './format'
import { archiveLine, needsRestore, restoreWait, tierLabel } from './archive'

function info(tier: ArchiveTier, state: ArchiveState, patch: Partial<ArchiveInfo> = {}): ArchiveInfo {
  return { tier, state, since: '2026-11-03T10:00:00Z', restore_expires_at: null, ...patch }
}

describe('archive helpers', () => {
  it('names the tiers in plain words', () => {
    expect(tierLabel('archive')).toBe('Archived')
    expect(tierLabel('deep')).toBe('Deep archive')
  })

  it('needs a restore only for deep files that are not restored', () => {
    const states: ArchiveState[] = ['archiving', 'archived', 'restoring', 'restored']
    for (const tier of ['archive', 'deep'] as const) {
      for (const state of states) {
        expect(needsRestore(info(tier, state))).toBe(tier === 'deep' && state !== 'restored')
      }
    }
    expect(needsRestore(undefined)).toBe(false)
    expect(needsRestore(null)).toBe(false)
  })

  it('says it in one sentence', () => {
    expect(archiveLine(info('archive', 'archived'))).toBe('Archived since 3 Nov 2026. Opens as usual.')
    expect(archiveLine(info('deep', 'archived'))).toBe('In deep archive since 3 Nov 2026. Restore it to open the original.')
    expect(archiveLine(info('deep', 'restoring'))).toBe('Restore requested. This usually takes about 12 hours.')
    expect(archiveLine(info('deep', 'restored', { restore_expires_at: '2026-11-19T10:00:00Z' }))).toBe('Restored. The original can be opened until 19 Nov 2026.')
  })

  it('gives the wait for each speed', () => {
    expect(restoreWait('standard')).toBe('about 12 hours')
    expect(restoreWait('bulk')).toBe('up to 2 days')
  })

  it('describes archive events in the activity feed', () => {
    for (const t of ['archive.set', 'archive.restore_requested', 'archive.restored', 'archive.cleared', 'folder.archive_policy_set']) expect(EVENT_TYPES).toContain(t)
    const d = (type: string, data: Record<string, unknown> = {}) => describeEvent({ type, data, node_name: 'Tower.rvt' })
    expect(d('archive.set', { tier: 'archive' })).toBe('archived “Tower.rvt”')
    expect(d('archive.set', { tier: 'deep' })).toBe('moved “Tower.rvt” to deep archive')
    expect(d('archive.restore_requested')).toBe('asked to restore “Tower.rvt”')
    expect(d('archive.restored')).toBe('“Tower.rvt” was restored')
    expect(d('archive.cleared')).toBe('moved “Tower.rvt” back to Standard')
    expect(d('folder.archive_policy_set')).toBe('changed archive settings on “Tower.rvt”')
  })
})
