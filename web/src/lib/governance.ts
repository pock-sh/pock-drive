// Pure logic behind the governance screens (holds, policies, the guard,
// access reviews, storage) and the friendly text for their refusals.
// No React and no API calls here, so it's all testable.

import { formatBytes, plural } from './format'

// ---- Refusals: 423 legal_hold / retention_period / writes_paused, 413 quota_exceeded ----

export const GOVERNED_CODES = ['legal_hold', 'retention_period', 'writes_paused', 'quota_exceeded'] as const
export type GovernedCode = (typeof GOVERNED_CODES)[number]

const FALLBACK: Record<GovernedCode, string> = {
  legal_hold: 'This folder is on legal hold, so this can’t be done until an admin releases the hold.',
  retention_period: 'This is still inside its folder’s retention period, so it can’t be deleted forever yet. It can stay in the trash until then.',
  writes_paused: 'An admin has paused your changes. You can still open and download files, but not change them. Ask an admin to resume them.',
  quota_exceeded: 'This folder is full: it has reached its storage quota. Empty its trash, or ask an admin to raise the quota.',
}

export function isGovernedCode(code: string | null | undefined): code is GovernedCode {
  return !!code && (GOVERNED_CODES as readonly string[]).includes(code)
}

/** Plain-English sentence: capital first letter, typographic apostrophes, a full stop. */
export function tidySentence(s: string): string {
  let t = s.trim().replace(/(\w)'(\w)/g, '$1’$2')
  if (!t) return t
  // A leading “quote” stays as it is (it names a folder).
  t = t[0]!.toUpperCase() + t.slice(1)
  if (!/[.!?…]$/.test(t)) t += '.'
  return t
}

/**
 * The message for a governance refusal, or null when the code isn't one.
 * The server's own message names the folder (never a hold's reason), so it's
 * kept, tidied into a sentence; the fallback covers an empty one.
 */
export function governedMessage(code: string | null | undefined, message?: string | null): string | null {
  if (!isGovernedCode(code)) return null
  const m = (message ?? '').trim()
  if (!m || m === code) return FALLBACK[code]
  return tidySentence(m)
}

// ---- Quotas and usage ----

export type UsageTone = 'ok' | 'warn' | 'full'

/** How full a quota is: 0..1 (capped), and a tone at 80% / 100%. */
export function quotaUsage(used: number, quota: number | null | undefined): { ratio: number; tone: UsageTone; label: string } | null {
  if (!quota || quota <= 0) return null
  const r = Math.max(0, used) / quota
  const tone: UsageTone = r >= 1 ? 'full' : r >= 0.8 ? 'warn' : 'ok'
  const pct = r > 0 && r < 0.01 ? '<1%' : `${Math.round(Math.min(r, 9.99) * 100)}%`
  return { ratio: Math.min(1, r), tone, label: `${formatBytes(used)} of ${formatBytes(quota)} (${pct})` }
}

const UNIT_BYTES = { GB: 1024 ** 3, TB: 1024 ** 4 } as const
export type QuotaUnit = keyof typeof UNIT_BYTES

/** A quota typed as "50" GB → bytes; null when blank or not a positive number. */
export function quotaToBytes(value: string, unit: QuotaUnit): number | null {
  const n = Number(value.trim().replace(',', '.'))
  if (!value.trim() || !Number.isFinite(n) || n <= 0) return null
  return Math.round(n * UNIT_BYTES[unit])
}

/** Bytes → the friendliest whole-ish value in GB or TB for the quota field. */
export function bytesToQuota(bytes: number | null | undefined): { value: string; unit: QuotaUnit } {
  if (!bytes || bytes <= 0) return { value: '', unit: 'GB' }
  // TB when it's a round number of them (to a tenth), else GB.
  const tb = (bytes / UNIT_BYTES.TB) * 10
  const unit: QuotaUnit = bytes >= UNIT_BYTES.TB && Math.abs(tb - Math.round(tb)) < 1e-6 ? 'TB' : 'GB'
  const v = bytes / UNIT_BYTES[unit]
  // Two decimals for normal sizes; tiny quotas keep three significant digits so they never read as 0.
  return { value: String(v >= 0.01 ? Number(v.toFixed(2)) : Number(v.toPrecision(3))), unit }
}

/** "30 days", "1 year", "7 years", "400 days". */
export function formatDays(days: number | null | undefined): string {
  if (days === null || days === undefined) return '—'
  if (days >= 365 && days % 365 === 0) return plural(days / 365, 'year')
  return plural(days, 'day')
}

/** "Keeps 30 days" / "Keeps 7 years (from Projects)" for a folder's retention. */
export function retentionLabel(own: number | null | undefined, effective: number | null | undefined): string {
  if (!effective) return 'None'
  if (own && own >= effective) return formatDays(own)
  return `${formatDays(effective)}, from a folder above`
}

// ---- Money ----

export function formatMoney(amount: number | null | undefined, currency = 'USD'): string {
  if (amount === null || amount === undefined || !Number.isFinite(amount)) return '—'
  const small = Math.abs(amount) < 1 && amount !== 0
  try {
    return new Intl.NumberFormat('en-AU', { style: 'currency', currency, currencyDisplay: 'narrowSymbol', minimumFractionDigits: 2, maximumFractionDigits: small ? 3 : 2 }).format(amount)
  } catch {
    return `${currency} ${amount.toFixed(2)}`
  }
}

/** "US$0.025 per GB-month": the rate as configured, with as many digits as it has. */
export function formatRate(rate: number, currency = 'USD'): string {
  const digits = Math.min(4, Math.max(2, (String(rate).split('.')[1] ?? '').length))
  try {
    return new Intl.NumberFormat('en-AU', { style: 'currency', currency, currencyDisplay: 'narrowSymbol', minimumFractionDigits: digits, maximumFractionDigits: digits }).format(rate)
  } catch {
    return `${currency} ${rate}`
  }
}

// ---- Storage ----

export interface StorageRowLike {
  current_bytes: number
  versions_bytes: number
  trash_bytes: number
}

/** Split everything stored into current files, older versions and the trash (they add up to versions_bytes). */
export function storageSegments(p: StorageRowLike): { current: number; older: number; trash: number; total: number } {
  const total = Math.max(0, p.versions_bytes, p.current_bytes + p.trash_bytes)
  const current = Math.max(0, p.current_bytes)
  const trash = Math.max(0, Math.min(p.trash_bytes, total - current))
  const older = Math.max(0, total - current - trash)
  return { current, older, trash, total }
}

/** 30-day growth as a share of what's stored now: "+12%" (or "new" when it all arrived this month). */
export function growthLabel(added: number, stored: number): string {
  if (added <= 0) return 'No growth'
  if (stored <= 0 || added >= stored) return `+${formatBytes(added)}, all new`
  const pct = (added / stored) * 100
  return `+${formatBytes(added)} (${pct < 1 ? '<1' : Math.round(pct)}%)`
}

// ---- Guard settings ----

export interface GuardSettingsLike {
  enabled: boolean
  window_minutes: number
  delete_threshold: number
  overwrite_threshold: number
  suspicious_threshold: number
  auto_pause: 'suspicious' | 'all' | 'off'
}
export interface SettingsLike {
  trash_purge_days: number
  guard: GuardSettingsLike
}
export interface SettingsPatchLike {
  trash_purge_days?: number
  guard?: Partial<GuardSettingsLike>
  archive?: { archive_after_days: number; deep_archive_after_days: number }
}

/** Only what changed, the way PATCH /settings wants it; null when nothing did. */
export function settingsPatch(before: SettingsLike, after: SettingsLike): SettingsPatchLike | null {
  const out: SettingsPatchLike = {}
  if (before.trash_purge_days !== after.trash_purge_days) out.trash_purge_days = after.trash_purge_days
  const g: Partial<GuardSettingsLike> = {}
  for (const k of Object.keys(after.guard) as (keyof GuardSettingsLike)[]) {
    if (before.guard[k] !== after.guard[k]) (g as Record<string, unknown>)[k] = after.guard[k]
  }
  if (Object.keys(g).length) out.guard = g
  return Object.keys(out).length ? out : null
}

/** The first problem with the settings form, in words; null when it's fine. Mirrors the server's limits. */
export function settingsProblem(s: SettingsLike): string | null {
  const whole = (n: number) => Number.isInteger(n)
  if (!whole(s.trash_purge_days) || s.trash_purge_days < 0 || s.trash_purge_days > 3650) return 'Trash auto-purge must be between 0 (off) and 3,650 days.'
  if (!whole(s.guard.window_minutes) || s.guard.window_minutes < 1 || s.guard.window_minutes > 1440) return 'The window must be between 1 and 1,440 minutes.'
  for (const [k, label] of [
    ['delete_threshold', 'The delete threshold'],
    ['overwrite_threshold', 'The overwrite threshold'],
    ['suspicious_threshold', 'The suspicious-change threshold'],
  ] as const) {
    const v = s.guard[k]
    if (!whole(v) || v < 1 || v > 1_000_000) return `${label} must be a whole number from 1 to 1,000,000.`
  }
  return null
}

// ---- Incidents ----

export const RULE_LABEL: Record<string, string> = {
  mass_delete: 'Mass delete',
  mass_overwrite: 'Mass overwrite',
  ransomware: 'Looks like ransomware',
}

export function ruleLabel(rule: string): string {
  return RULE_LABEL[rule] ?? rule.replace(/_/g, ' ')
}

export interface CountsLike {
  trashed: number
  purged: number
  overwritten: number
  renamed: number
  suspicious: number
}

/** "12 trashed, 6 overwritten, 7 suspicious": the non-zero counts. */
export function countsSummary(c: CountsLike): string {
  const parts: string[] = []
  if (c.trashed) parts.push(`${c.trashed} trashed`)
  if (c.purged) parts.push(`${c.purged} deleted forever`)
  if (c.overwritten) parts.push(`${c.overwritten} overwritten`)
  if (c.renamed) parts.push(`${c.renamed} renamed`)
  if (c.suspicious) parts.push(`${c.suspicious} suspicious`)
  return parts.join(', ') || 'No changes counted'
}

export interface BulkReportLike {
  dry_run: boolean
  trash: { count: number }
  versions: { count: number }
  renames: { count: number }
  purged: number
  created: number
  failed: unknown[] | null
  remaining: number
}

/** One sentence for a bulk-restore report, a preview or a run. */
export function bulkSummary(r: BulkReportLike): string {
  const parts: string[] = []
  if (r.trash.count) parts.push(`${plural(r.trash.count, 'item')} back from the trash`)
  if (r.versions.count) parts.push(`${plural(r.versions.count, 'file')} back to the version before`)
  if (r.renames.count) parts.push(`${plural(r.renames.count, 'name')} changed back`)
  if (!parts.length) return r.dry_run ? 'Nothing to restore: everything is already back.' : 'Nothing left to restore.'
  const list = parts.length > 1 ? `${parts.slice(0, -1).join(', ')} and ${parts[parts.length - 1]}` : parts[0]!
  return r.dry_run ? `This will bring ${list}.` : `Restored ${list}.`
}

export function bulkTotal(r: Pick<BulkReportLike, 'trash' | 'versions' | 'renames'>): number {
  return r.trash.count + r.versions.count + r.renames.count
}

// ---- Access review ----

export type ReviewAction = 'confirm' | 'revoke'
export interface ReviewKey {
  type: 'grant' | 'link'
  id: string
}

export const reviewKey = (k: ReviewKey) => `${k.type}:${k.id}`

export function parseReviewKey(s: string): ReviewKey | null {
  const i = s.indexOf(':')
  const type = s.slice(0, i)
  if (i < 1 || (type !== 'grant' && type !== 'link')) return null
  return { type, id: s.slice(i + 1) }
}

/** The body items for POST /access-review. A new expiry only goes with confirms (links keep theirs). */
export function reviewItems(keys: Iterable<string>, action: ReviewAction, expiresAt?: string): { type: 'grant' | 'link'; id: string; action: ReviewAction; expires_at?: string }[] {
  const out: { type: 'grant' | 'link'; id: string; action: ReviewAction; expires_at?: string }[] = []
  const seen = new Set<string>()
  for (const s of keys) {
    const k = parseReviewKey(s)
    if (!k || seen.has(s)) continue
    seen.add(s)
    out.push(action === 'confirm' && expiresAt && k.type === 'grant' ? { ...k, action, expires_at: expiresAt } : { ...k, action })
  }
  return out
}

/** "Confirmed 2 and revoked 1. 1 was already gone." */
export function reviewResultText(r: { confirmed: number; revoked: number; missing?: unknown[] | null }): string {
  const parts: string[] = []
  if (r.confirmed) parts.push(`confirmed ${r.confirmed}`)
  if (r.revoked) parts.push(`revoked ${r.revoked}`)
  let s = parts.length ? parts.join(' and ') : 'nothing changed'
  s = s[0]!.toUpperCase() + s.slice(1) + '.'
  const gone = r.missing?.length ?? 0
  if (gone) s += ` ${gone === 1 ? '1 was' : `${gone} were`} already gone.`
  return s
}

/** "Never", "3 days ago"-style staleness for a last access, in whole days. */
export function daysSince(iso: string | null | undefined, now: Date = new Date()): number | null {
  if (!iso) return null
  const t = new Date(iso).getTime()
  if (Number.isNaN(t)) return null
  return Math.max(0, Math.floor((now.getTime() - t) / 86_400_000))
}

export const VIA_LABEL: Record<string, string> = { direct: 'Direct', group: 'Through a group', all_staff: 'All staff' }

/**
 * Active holds on a folder or above it. The policy list leaves `holds` empty, so
 * fall back to matching the hold list by path.
 */
export function holdsOver(
  folder: { path: string },
  own: readonly unknown[] | null | undefined,
  holds: readonly { node: { path: string }; released_at: string | null }[],
): number {
  if (own?.length) return own.length
  return holds.filter((h) => !h.released_at && (folder.path === h.node.path || folder.path.startsWith(h.node.path.replace(/\/$/, '') + '/'))).length
}

// ---- Archive settings ----

/** Deep archive has to trail Archive by this many days when both apply. */
export const DEEP_GAP_DAYS = 90

/** The rule the server enforces, in words; null when the pair is fine (0 = never skips the rule). */
export function archiveRuleError(archive: number, deep: number): string | null {
  if (archive > 0 && deep > 0 && deep < archive + DEEP_GAP_DAYS) {
    return `Deep archive must come at least ${DEEP_GAP_DAYS} days after Archive (${archive + DEEP_GAP_DAYS} days or more here).`
  }
  return null
}

/**
 * Where a folder's archive value comes from: "30 days, the drive's default",
 * "7 days, from “Renders”", "Never, from “Scratch”". A source the caller can't
 * read (empty name) reads "from a folder above"; null is the site default.
 */
export function inheritedLine(days: number, from: { id?: string | null; name?: string } | null, _what: 'archive' | 'deep'): string {
  const value = days > 0 ? formatDays(days) : 'Never'
  if (!from) return `${value}, the drive's default`
  return from.name ? `${value}, from “${from.name}”` : `${value}, from a folder above`
}
