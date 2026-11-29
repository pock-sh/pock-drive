import { describe, expect, it } from 'vitest'
import type { AccessGrant, AccessList, User } from '../api/types'
import { accessLabel, canChangeRole, canRemove, isExpired, mergePeople } from './people'

const caps = { public_links: false, upload_links: false, api_access: false, webhooks: false, mount: false, manage_transforms: false }
const user = (id: string, email: string, extra: Partial<User> = {}): User => ({
  id,
  email,
  name: id.toUpperCase(),
  is_staff: true,
  base_role: 'member',
  capabilities: caps,
  last_seen_at: null,
  ...extra,
})
const grant = (email: string, extra: Partial<AccessGrant> = {}): AccessGrant => ({
  email,
  name: email.split('@')[0]!,
  role: 'guest',
  permissions: ['drive.access'],
  enabled: true,
  expires_at: null,
  updated_at: null,
  ...extra,
})
const access = (items: AccessGrant[], central = true): AccessList => ({ central, manage_url: 'https://app.pock.example/admin/service-access', items })

describe('mergePeople', () => {
  it('joins users and grants by lowercase email and carries the end date', () => {
    const out = mergePeople([user('a', 'Ada@pock.example')], access([grant('ada@pock.example', { expires_at: '2027-01-01T00:00:00Z' })]))
    expect(out).toHaveLength(1)
    expect(out[0]).toMatchObject({ key: 'ada@pock.example', status: 'active', role: 'member', expiresAt: '2027-01-01T00:00:00Z' })
    expect(out[0]!.user?.id).toBe('a')
    expect(out[0]!.grant?.email).toBe('ada@pock.example')
  })

  it('adds central grants with no drive user as invited, after the drive people', () => {
    const out = mergePeople([user('a', 'ada@pock.example')], access([grant('new@client.com', { name: 'New Client' })]))
    expect(out.map((p) => [p.email, p.status])).toEqual([
      ['ada@pock.example', 'active'],
      ['new@client.com', 'invited'],
    ])
    expect(out[1]).toMatchObject({ user: null, name: 'New Client', role: 'guest' })
  })

  it('marks people removed when disabled here or when the central grant is off, and sorts them last', () => {
    const out = mergePeople(
      [user('gone', 'gone@pock.example', { disabled_at: '2026-10-01T00:00:00Z' }), user('off', 'off@pock.example'), user('ok', 'ok@pock.example')],
      access([grant('off@pock.example', { enabled: false }), grant('lapsed@x.com', { enabled: false })]),
    )
    expect(out.map((p) => [p.key, p.status])).toEqual([
      ['ok@pock.example', 'active'],
      ['gone@pock.example', 'removed'],
      ['off@pock.example', 'removed'],
      ['lapsed@x.com', 'removed'],
    ])
  })

  it('ignores grants outside central mode (dev keeps working)', () => {
    const out = mergePeople([user('a', 'a@pock.example')], access([grant('b@x.com')], false))
    expect(out).toHaveLength(1)
    expect(out[0]!.grant).toBeNull()
    expect(mergePeople([user('a', 'a@pock.example')], undefined)).toHaveLength(1)
  })

  it('filters access-only rows by the search text, like the server filters users', () => {
    const list = access([grant('bob@client.com', { name: 'Bob Builder' }), grant('cy@client.com', { name: 'Cy' })])
    expect(mergePeople([], list, 'build').map((p) => p.email)).toEqual(['bob@client.com'])
    expect(mergePeople([], list, 'CLIENT')).toHaveLength(2)
  })

  it('keeps unknown central roles safe', () => {
    const out = mergePeople([], access([grant('x@y.com', { role: 'owner' as never })]))
    expect(out[0]!.role).toBe('guest')
  })
})

describe('permissions and labels', () => {
  const now = new Date('2026-10-26T00:00:00Z')
  it('allows Guest↔Member changes only for active non-admins other than yourself; removal for anyone active but you', () => {
    const people = mergePeople(
      [user('m', 'm@o.com'), user('ad', 'ad@o.com', { base_role: 'admin' }), user('me', 'me@o.com'), user('r', 'r@o.com', { disabled_at: '2026-01-01T00:00:00Z' })],
      access([grant('i@o.com')]),
    )
    const by = (k: string) => people.find((p) => p.key === k)!
    expect(canChangeRole(by('m@o.com'), 'me')).toBe(true)
    expect(canChangeRole(by('ad@o.com'), 'me')).toBe(false)
    expect(canChangeRole(by('me@o.com'), 'me')).toBe(false)
    expect(canChangeRole(by('r@o.com'), 'me')).toBe(false)
    expect(canChangeRole(by('i@o.com'), 'me')).toBe(false)
    expect(canRemove(by('ad@o.com'), 'me')).toBe(true)
    expect(canRemove(by('me@o.com'), 'me')).toBe(false)
    expect(canRemove(by('r@o.com'), 'me')).toBe(false)
    expect(canRemove(by('i@o.com'), 'me')).toBe(false)
  })

  it('labels access end dates', () => {
    expect(accessLabel(null, now)).toBe('No end date')
    expect(accessLabel('2027-02-01T12:00:00Z', now)).toMatch(/^Until /)
    expect(accessLabel('2026-10-01T12:00:00Z', now)).toMatch(/^Expired /)
    expect(isExpired('2026-10-25T00:00:00Z', now)).toBe(true)
    expect(isExpired('nonsense', now)).toBe(false)
  })
})
