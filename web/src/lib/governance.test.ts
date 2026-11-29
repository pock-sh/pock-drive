import { describe, expect, it } from 'vitest'
import { ApiError, errorMessage } from '../api/client'
import {
  archiveRuleError,
  bulkSummary,
  bytesToQuota,
  countsSummary,
  daysSince,
  formatDays,
  formatMoney,
  formatRate,
  governedMessage,
  growthLabel,
  holdsOver,
  inheritedLine,
  isGovernedCode,
  parseReviewKey,
  quotaToBytes,
  quotaUsage,
  retentionLabel,
  reviewItems,
  reviewKey,
  reviewResultText,
  ruleLabel,
  settingsPatch,
  settingsProblem,
  storageSegments,
  tidySentence,
  type SettingsLike,
} from './governance'

const GiB = 1024 ** 3

describe('governance refusals', () => {
  it('knows the four codes', () => {
    expect(isGovernedCode('legal_hold')).toBe(true)
    expect(isGovernedCode('retention_period')).toBe(true)
    expect(isGovernedCode('writes_paused')).toBe(true)
    expect(isGovernedCode('quota_exceeded')).toBe(true)
    expect(isGovernedCode('forbidden')).toBe(false)
    expect(isGovernedCode(undefined)).toBe(false)
    expect(governedMessage('forbidden', 'x')).toBeNull()
  })

  it('tidies the server message into a sentence, keeping the folder name', () => {
    expect(governedMessage('legal_hold', "“Contracts” is on legal hold, so this can't be moved to the trash until an admin releases the hold")).toBe(
      '“Contracts” is on legal hold, so this can’t be moved to the trash until an admin releases the hold.',
    )
    expect(governedMessage('writes_paused', 'an admin has paused your changes after unusual activity; you can still open files. Ask an admin to resume them.')).toBe(
      'An admin has paused your changes after unusual activity; you can still open files. Ask an admin to resume them.',
    )
    expect(governedMessage('quota_exceeded', '“Alpha” has a quota of 1.0 GiB and holds 980 MiB, so 50 MiB more doesn\'t fit. Empty its trash, or ask an admin to raise the quota.')).toBe(
      '“Alpha” has a quota of 1.0 GiB and holds 980 MiB, so 50 MiB more doesn’t fit. Empty its trash, or ask an admin to raise the quota.',
    )
  })

  it('falls back to plain words when the message is missing', () => {
    expect(governedMessage('retention_period', '')).toMatch(/retention period/)
    expect(governedMessage('quota_exceeded', 'quota_exceeded')).toMatch(/quota/)
    expect(governedMessage('writes_paused', null)).toMatch(/can still open and download/)
    expect(governedMessage('legal_hold')).toMatch(/legal hold/)
  })

  it('errorMessage uses it for 423 and 413 refusals, in the toast pattern', () => {
    const held = new ApiError(423, 'legal_hold', "“Matter” is on legal hold, so this can't be deleted forever until an admin releases the hold")
    expect(errorMessage(held)).toBe('“Matter” is on legal hold, so this can’t be deleted forever until an admin releases the hold.')
    expect(`Couldn’t delete “a.pdf”. ${errorMessage(new ApiError(423, 'retention_period', ''))}`).toMatch(/^Couldn’t delete “a.pdf”\. This is still inside/)
    expect(errorMessage(new ApiError(413, 'quota_exceeded', ''))).toMatch(/reached its storage quota/)
    // Others are unchanged.
    expect(errorMessage(new ApiError(404, 'not_found', 'x'))).toMatch(/doesn’t exist/)
    expect(errorMessage(new ApiError(422, 'invalid', 'bad name'))).toBe('bad name')
  })

  it('tidySentence leaves finished sentences alone', () => {
    expect(tidySentence('Done.')).toBe('Done.')
    expect(tidySentence('  is it?  ')).toBe('Is it?')
    expect(tidySentence('')).toBe('')
  })
})

describe('quotas', () => {
  it('reports usage with a tone at 80% and 100%', () => {
    expect(quotaUsage(10, null)).toBeNull()
    expect(quotaUsage(10, 0)).toBeNull()
    expect(quotaUsage(5 * GiB, 10 * GiB)).toMatchObject({ ratio: 0.5, tone: 'ok', label: '5 GB of 10 GB (50%)' })
    expect(quotaUsage(8.5 * GiB, 10 * GiB)?.tone).toBe('warn')
    const over = quotaUsage(12 * GiB, 10 * GiB)!
    expect(over.tone).toBe('full')
    expect(over.ratio).toBe(1)
    expect(over.label).toContain('120%')
    expect(quotaUsage(1, 10 * GiB)?.label).toContain('<1%')
  })

  it('converts the quota field both ways', () => {
    expect(quotaToBytes('50', 'GB')).toBe(50 * GiB)
    expect(quotaToBytes('1,5', 'TB')).toBe(1.5 * 1024 ** 4)
    expect(quotaToBytes('', 'GB')).toBeNull()
    expect(quotaToBytes('0', 'GB')).toBeNull()
    expect(quotaToBytes('-3', 'GB')).toBeNull()
    expect(quotaToBytes('abc', 'GB')).toBeNull()
    expect(bytesToQuota(null)).toEqual({ value: '', unit: 'GB' })
    expect(bytesToQuota(50 * GiB)).toEqual({ value: '50', unit: 'GB' })
    expect(bytesToQuota(2 * 1024 ** 4)).toEqual({ value: '2', unit: 'TB' })
    expect(bytesToQuota(1234567890)).toEqual({ value: '1.15', unit: 'GB' })
    // A tiny quota never reads back as 0.
    expect(bytesToQuota(quotaToBytes('0.00004', 'GB'))).toEqual({ value: '0.00004', unit: 'GB' })
  })

  it('names retention periods', () => {
    expect(formatDays(30)).toBe('30 days')
    expect(formatDays(1)).toBe('1 day')
    expect(formatDays(365 * 7)).toBe('7 years')
    expect(formatDays(400)).toBe('400 days')
    expect(retentionLabel(null, null)).toBe('None')
    expect(retentionLabel(30, 30)).toBe('30 days')
    expect(retentionLabel(30, 365)).toBe('1 year, from a folder above')
    expect(retentionLabel(null, 90)).toBe('90 days, from a folder above')
  })
})

describe('storage and cost', () => {
  it('splits stored bytes into current, older versions and trash', () => {
    expect(storageSegments({ current_bytes: 100, versions_bytes: 180, trash_bytes: 30 })).toEqual({ current: 100, older: 50, trash: 30, total: 180 })
    // Never negative, even when the numbers are odd.
    expect(storageSegments({ current_bytes: 100, versions_bytes: 90, trash_bytes: 0 })).toEqual({ current: 100, older: 0, trash: 0, total: 100 })
  })

  it('formats money and rates', () => {
    expect(formatMoney(12.5, 'USD')).toBe('$12.50')
    expect(formatMoney(0.0251, 'USD')).toBe('$0.025')
    expect(formatMoney(null)).toBe('—')
    expect(formatRate(0.025, 'USD')).toBe('$0.025')
    expect(formatRate(0.114, 'USD')).toBe('$0.114')
    expect(formatRate(1, 'USD')).toBe('$1.00')
  })

  it('describes 30-day growth', () => {
    expect(growthLabel(0, 100)).toBe('No growth')
    expect(growthLabel(10 * GiB, 100 * GiB)).toBe('+10 GB (10%)')
    expect(growthLabel(5 * GiB, 5 * GiB)).toBe('+5 GB, all new')
  })
})

describe('settings', () => {
  const base: SettingsLike = {
    trash_purge_days: 0,
    guard: { enabled: true, window_minutes: 10, delete_threshold: 200, overwrite_threshold: 200, suspicious_threshold: 20, auto_pause: 'suspicious' },
  }

  it('sends only what changed', () => {
    expect(settingsPatch(base, base)).toBeNull()
    expect(settingsPatch(base, { ...base, trash_purge_days: 30 })).toEqual({ trash_purge_days: 30 })
    expect(settingsPatch(base, { ...base, guard: { ...base.guard, delete_threshold: 100, auto_pause: 'all' } })).toEqual({ guard: { delete_threshold: 100, auto_pause: 'all' } })
  })

  it('checks the limits the server enforces', () => {
    expect(settingsProblem(base)).toBeNull()
    expect(settingsProblem({ ...base, trash_purge_days: -1 })).toMatch(/auto-purge/)
    expect(settingsProblem({ ...base, trash_purge_days: 4000 })).toMatch(/auto-purge/)
    expect(settingsProblem({ ...base, guard: { ...base.guard, window_minutes: 0 } })).toMatch(/window/)
    expect(settingsProblem({ ...base, guard: { ...base.guard, suspicious_threshold: 2.5 } })).toMatch(/suspicious/)
    expect(settingsProblem({ ...base, guard: { ...base.guard, delete_threshold: NaN } })).toMatch(/delete/)
  })
})

describe('incidents and bulk restore', () => {
  it('labels rules and counts', () => {
    expect(ruleLabel('ransomware')).toBe('Looks like ransomware')
    expect(ruleLabel('mass_delete')).toBe('Mass delete')
    expect(ruleLabel('new_rule')).toBe('new rule')
    expect(countsSummary({ trashed: 12, purged: 0, overwritten: 6, renamed: 0, suspicious: 7 })).toBe('12 trashed, 6 overwritten, 7 suspicious')
    expect(countsSummary({ trashed: 0, purged: 0, overwritten: 0, renamed: 0, suspicious: 0 })).toBe('No changes counted')
  })

  it('summarises a dry run and a run', () => {
    const r = { dry_run: true, trash: { count: 12 }, versions: { count: 6 }, renames: { count: 1 }, purged: 0, created: 0, failed: null, remaining: 0 }
    expect(bulkSummary(r)).toBe('This will bring 12 items back from the trash, 6 files back to the version before and 1 name changed back.')
    expect(bulkSummary({ ...r, dry_run: false, versions: { count: 0 }, renames: { count: 0 } })).toBe('Restored 12 items back from the trash.')
    expect(bulkSummary({ ...r, trash: { count: 0 }, versions: { count: 0 }, renames: { count: 0 } })).toMatch(/already back/)
  })
})

describe('access review', () => {
  it('round-trips selection keys', () => {
    expect(reviewKey({ type: 'grant', id: 'g1' })).toBe('grant:g1')
    expect(parseReviewKey('link:abc')).toEqual({ type: 'link', id: 'abc' })
    expect(parseReviewKey('token:abc')).toBeNull()
    expect(parseReviewKey('nonsense')).toBeNull()
  })

  it('builds the bulk body: a new end date only on confirmed grants', () => {
    const keys = ['grant:a', 'link:b', 'grant:a', 'bad']
    expect(reviewItems(keys, 'revoke', '2026-12-31T12:59:59.000Z')).toEqual([
      { type: 'grant', id: 'a', action: 'revoke' },
      { type: 'link', id: 'b', action: 'revoke' },
    ])
    expect(reviewItems(keys, 'confirm', '2026-12-31T12:59:59.000Z')).toEqual([
      { type: 'grant', id: 'a', action: 'confirm', expires_at: '2026-12-31T12:59:59.000Z' },
      { type: 'link', id: 'b', action: 'confirm' },
    ])
    expect(reviewItems(['grant:a'], 'confirm')).toEqual([{ type: 'grant', id: 'a', action: 'confirm' }])
  })

  it('reports the result', () => {
    expect(reviewResultText({ confirmed: 2, revoked: 1, missing: [] })).toBe('Confirmed 2 and revoked 1.')
    expect(reviewResultText({ confirmed: 0, revoked: 3, missing: ['x'] })).toBe('Revoked 3. 1 was already gone.')
    expect(reviewResultText({ confirmed: 0, revoked: 0, missing: null })).toBe('Nothing changed.')
  })

  it('counts days since a last access', () => {
    const now = new Date('2026-10-26T12:00:00Z')
    expect(daysSince(null, now)).toBeNull()
    expect(daysSince('2026-10-16T12:00:00Z', now)).toBe(10)
    expect(daysSince('2026-10-27T12:00:00Z', now)).toBe(0)
  })
})

describe('holds over a folder', () => {
  const h = (path: string, released_at: string | null = null) => ({ node: { path }, released_at })
  it('counts active holds at or above, by path, when the policy has none', () => {
    const holds = [h('/Matter'), h('/Matter/Contracts'), h('/Other'), h('/Matter', '2026-10-01T00:00:00Z')]
    expect(holdsOver({ path: '/Matter/Contracts' }, [], holds)).toBe(2)
    expect(holdsOver({ path: '/Matterhorn' }, null, holds)).toBe(0)
    expect(holdsOver({ path: '/Anything' }, [], [h('/')])).toBe(1)
    expect(holdsOver({ path: '/Matter' }, [{}, {}, {}], [])).toBe(3)
  })
})

describe('archive settings', () => {
  it('requires Deep archive to trail Archive by 90 days', () => {
    expect(archiveRuleError(30, 100)).toBe('Deep archive must come at least 90 days after Archive (120 days or more here).')
    expect(archiveRuleError(30, 120)).toBeNull()
    expect(archiveRuleError(0, 5)).toBeNull()
    expect(archiveRuleError(30, 0)).toBeNull()
  })

  it('says where an inherited value comes from', () => {
    expect(inheritedLine(30, null, 'archive')).toBe("30 days, the drive's default")
    expect(inheritedLine(7, { id: 'a', name: 'Renders' }, 'archive')).toBe('7 days, from “Renders”')
    expect(inheritedLine(0, { id: 'b', name: 'Scratch' }, 'deep')).toBe('Never, from “Scratch”')
    expect(inheritedLine(0, null, 'deep')).toBe("Never, the drive's default")
    expect(inheritedLine(30, { id: undefined, name: '' }, 'archive')).toBe('30 days, from a folder above')
  })
})
