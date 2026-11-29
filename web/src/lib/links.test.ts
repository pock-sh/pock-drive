import { describe, expect, it } from 'vitest'
import { clientLabel, flag, linkAddress, linkState, placeLabel, sharingHref, slugError, slugify } from './links'

describe('slugs', () => {
  it('turns what people type into an address', () => {
    expect(slugify('SOC 2 Audit')).toBe('soc-2-audit')
    expect(slugify('Café  Plans!!')).toBe('cafe-plans-')
    expect(slugify('a'.repeat(60))).toHaveLength(48)
  })
  it('explains what the server would refuse', () => {
    expect(slugError('')).toBeNull()
    expect(slugError('soc2-audit')).toBeNull()
    expect(slugError('ab')).toMatch(/at least 3/)
    expect(slugError('-no')).toMatch(/dash/)
    expect(slugError('x'.repeat(32))).toMatch(/32/)
  })
})

describe('link labels', () => {
  it('names a link by its slug, or the start of its token', () => {
    expect(linkAddress({ slug: 'soc2', url: 'https://d/s/soc2', token_url: 'https://d/s/AUdeD7989lLy4khb' })).toBe('/s/soc2')
    expect(linkAddress({ slug: null, url: 'https://d/s/AUdeD7989lLy4khb' })).toBe('/s/AUdeD798…')
  })
  it('knows when a link has stopped working', () => {
    const base = { revoked_at: null, expires_at: null, max_uses: null, uses: 0 }
    expect(linkState(base)).toBe('live')
    expect(linkState({ ...base, revoked_at: '2026-01-01T00:00:00Z' })).toBe('revoked')
    expect(linkState({ ...base, expires_at: '2001-01-01T00:00:00Z' })).toBe('expired')
    expect(linkState({ ...base, max_uses: 2, uses: 2 })).toBe('used')
  })
  it('labels places, browsers and flags', () => {
    expect(flag('us')).toBe('🇺🇸')
    expect(flag('')).toBe('')
    const p = { country: 'US', country_name: 'United States', region: 'Texas', city: 'Austin', lat: 30, lon: -97 }
    expect(placeLabel(p)).toBe('Austin, US')
    expect(placeLabel(p, { long: true })).toBe('Austin, Texas, United States')
    expect(clientLabel({ browser: 'Chrome', version: '131', os: 'macOS', device: 'desktop' })).toBe('Chrome 131 · macOS')
    expect(clientLabel({ browser: 'curl', version: '8', os: 'Other', device: 'bot' })).toBe('curl')
  })
  it('links to a node’s sharing view', () => {
    expect(sharingHref('n1')).toBe('/sharing/n1')
    expect(sharingHref('n1', 'l1', { edit: true })).toBe('/sharing/n1?link=l1&edit=1')
  })
})
