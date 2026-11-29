// Merges the drive's own people (/admin/users) with the central grant list
// (/admin/access) into one roster for the admin People tab.

import type { AccessGrant, AccessList, BaseRole, User } from '../api/types'

export const DEFAULT_MANAGE_URL = 'https://app.pock.example/admin/service-access'

/** active: can use the drive. invited: granted centrally, never signed in. removed: access taken away. */
export type PersonStatus = 'active' | 'invited' | 'removed'

export interface Person {
  /** Lowercase email: the join key between the two lists. */
  key: string
  email: string
  name: string
  role: BaseRole
  status: PersonStatus
  /** The drive's record; null for people invited centrally who haven't signed in. */
  user: User | null
  grant: AccessGrant | null
  /** When central access ends, if it does. */
  expiresAt: string | null
}

const ROLES: BaseRole[] = ['admin', 'member', 'guest']
const STATUS_ORDER: Record<PersonStatus, number> = { active: 0, invited: 1, removed: 2 }

function asRole(r: string | undefined): BaseRole {
  return ROLES.includes(r as BaseRole) ? (r as BaseRole) : 'guest'
}

function matches(q: string, ...fields: string[]) {
  return !q || fields.some((f) => f.toLowerCase().includes(q))
}

/**
 * One row per person, keyed by lowercase email. Drive users keep the server's
 * order (admins first, then by name); invited people follow, removed people last.
 * `q` filters the access-only rows the same way the server filters users.
 */
export function mergePeople(users: User[], access: AccessList | null | undefined, q = ''): Person[] {
  const grants = new Map<string, AccessGrant>()
  if (access?.central) for (const g of access.items) grants.set(g.email.toLowerCase(), g)
  const needle = q.trim().toLowerCase()
  const out: Person[] = []
  const seen = new Set<string>()
  for (const u of users) {
    const key = u.email.toLowerCase()
    if (seen.has(key)) continue
    seen.add(key)
    const g = grants.get(key) ?? null
    out.push({
      key,
      email: u.email,
      name: u.name || g?.name || u.email,
      role: u.base_role,
      status: u.disabled_at || (g && !g.enabled) ? 'removed' : 'active',
      user: u,
      grant: g,
      expiresAt: g?.expires_at ?? null,
    })
  }
  for (const [key, g] of grants) {
    if (seen.has(key) || !matches(needle, g.name, g.email)) continue
    seen.add(key)
    out.push({
      key,
      email: g.email,
      name: g.name || g.email,
      role: asRole(g.role),
      status: g.enabled ? 'invited' : 'removed',
      user: null,
      grant: g,
      expiresAt: g.expires_at,
    })
  }
  // Stable sort: only moves rows between status groups.
  return out
    .map((p, i) => ({ p, i }))
    .sort((a, b) => STATUS_ORDER[a.p.status] - STATUS_ORDER[b.p.status] || a.i - b.i)
    .map((x) => x.p)
}

export function isExpired(iso: string | null, now: Date = new Date()): boolean {
  if (!iso) return false
  const t = new Date(iso).getTime()
  return !Number.isNaN(t) && t <= now.getTime()
}

/** "Until 12 Nov 2026", "Expired 3 Nov 2026", or "No end date". */
export function accessLabel(iso: string | null, now: Date = new Date()): string {
  if (!iso) return 'No end date'
  const d = new Date(iso)
  if (Number.isNaN(d.getTime())) return 'No end date'
  const day = d.toLocaleDateString(undefined, { day: 'numeric', month: 'short', year: 'numeric' })
  return isExpired(iso, now) ? `Expired ${day}` : `Until ${day}`
}

/** Role changes are Guest↔Member only: admins are made centrally, and nobody changes their own role. */
export function canChangeRole(p: Person, selfId: string): boolean {
  return !!p.user && p.status === 'active' && p.role !== 'admin' && p.user.id !== selfId
}

export function canRemove(p: Person, selfId: string): boolean {
  return !!p.user && p.status === 'active' && p.user.id !== selfId
}
