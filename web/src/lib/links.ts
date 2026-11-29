import type { GeoPlace, Link, LinkMode, ShareClient } from '../api/types'

// Share link helpers: readable addresses (slugs), how a link is named on
// screen, and the small labels the sharing activity view uses.

export const MODE_LABEL: Record<LinkMode, string> = { view: 'View only', download: 'View and download', upload: 'Upload only' }
export const MODE_SHORT: Record<LinkMode, string> = { view: 'View', download: 'Download', upload: 'Upload' }

const SLUG_RE = /^[a-z0-9](?:[a-z0-9-]*[a-z0-9])?$/

/** What someone types, as an address: lower case, spaces and odd characters to dashes. */
export function slugify(input: string): string {
  return input
    .toLowerCase()
    .normalize('NFKD')
    .replace(/[̀-ͯ]/g, '')
    .replace(/[^a-z0-9-]+/g, '-')
    .replace(/-{2,}/g, '-')
    .slice(0, 48)
}

/** Why a slug isn't allowed, or null. Mirrors the server's rule. */
export function slugError(slug: string): string | null {
  if (slug === '') return null
  if (slug.length < 3) return 'Use at least 3 characters.'
  if (slug.length > 48) return 'Use at most 48 characters.'
  if (!SLUG_RE.test(slug)) return 'Letters, numbers and dashes only, not starting or ending with a dash.'
  if (slug.length === 32) return 'Pick a length other than 32 characters (that’s a random link’s length).'
  return null
}

/** The address shown for a link: /s/<slug>, or the start of its token. */
export function linkAddress(l: Pick<Link, 'slug' | 'url' | 'token_url'>): string {
  if (l.slug) return `/s/${l.slug}`
  const url = l.token_url ?? l.url ?? ''
  const i = url.lastIndexOf('/s/')
  const token = i >= 0 ? url.slice(i + 3) : url
  return token ? `/s/${token.slice(0, 8)}…` : 'Link'
}

export function linkState(l: Pick<Link, 'revoked_at' | 'expires_at' | 'max_uses' | 'uses'>, now = Date.now()): 'live' | 'revoked' | 'expired' | 'used' {
  if (l.revoked_at) return 'revoked'
  if (l.expires_at && new Date(l.expires_at).getTime() < now) return 'expired'
  if (l.max_uses !== null && l.uses >= l.max_uses) return 'used'
  return 'live'
}

export const STATE_LABEL = { live: 'Live', revoked: 'Revoked', expired: 'Expired', used: 'Used up' } as const

/** 🇺🇸 from "US". */
export function flag(country: string | undefined | null): string {
  if (!country || !/^[A-Za-z]{2}$/.test(country)) return ''
  const base = 0x1f1e6 - 65
  return String.fromCodePoint(...[...country.toUpperCase()].map((c) => base + c.charCodeAt(0)))
}

/** Identifies a place on the map and in the list. */
export const placeKey = (p: GeoPlace) => `${p.country}|${p.region ?? ''}|${p.city ?? ''}|${p.lat.toFixed(2)}|${p.lon.toFixed(2)}`

export function placeLabel(p: GeoPlace | null | undefined, opts: { long?: boolean } = {}): string {
  if (!p) return 'Unknown place'
  const parts = opts.long ? [p.city, p.region, p.country_name] : [p.city || p.region, p.country]
  return parts.filter(Boolean).join(', ') || p.country_name || p.country
}

export function clientLabel(c: ShareClient | null | undefined): string {
  if (!c) return 'Unknown'
  const browser = c.version && c.device !== 'bot' ? `${c.browser} ${c.version}` : c.browser
  return c.os && c.os !== 'Other' && c.os !== 'Unknown' ? `${browser} · ${c.os}` : browser
}

/** A local date input's value (YYYY-MM-DD) for an ISO time, or ''. */
export function dateInputValue(iso: string | null | undefined): string {
  if (!iso) return ''
  const d = new Date(iso)
  if (Number.isNaN(d.getTime())) return ''
  const p = (n: number) => String(n).padStart(2, '0')
  return `${d.getFullYear()}-${p(d.getMonth() + 1)}-${p(d.getDate())}`
}

/** Where the sharing activity for a node (and optionally one of its links) lives. */
export function sharingHref(nodeId: string, linkId?: string | null, opts: { edit?: boolean } = {}): string {
  const q = new URLSearchParams()
  if (linkId) q.set('link', linkId)
  if (opts.edit) q.set('edit', '1')
  const s = q.toString()
  return `/sharing/${nodeId}${s ? `?${s}` : ''}`
}
