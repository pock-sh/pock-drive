// Locations: reading what people paste (coordinates, map links), and saying
// where something is in words. The map itself is in components/GeoMap.

import type { Geo } from '../api/types'

export interface LatLon {
  lat: number
  lon: number
}

function valid(lat: number, lon: number): LatLon | null {
  if (!Number.isFinite(lat) || !Number.isFinite(lon) || Math.abs(lat) > 90 || Math.abs(lon) > 180) return null
  return { lat, lon }
}

const NUM = String.raw`[-+]?\d{1,3}(?:\.\d+)?`
const PAIR = new RegExp(String.raw`^\s*\(?\s*(${NUM})\s*[,;\s]\s*(${NUM})\s*\)?\s*$`)
// 33°52'7.7"S 151°11'44.2"E (also with ′ ″, and spaces).
const DMS = String.raw`(\d{1,3})\s*°\s*(?:(\d{1,2}(?:\.\d+)?)\s*['′]\s*)?(?:(\d{1,2}(?:\.\d+)?)\s*(?:"|″|''|′′)\s*)?([NSEW])`
const DMS_PAIR = new RegExp(String.raw`^\s*${DMS}\s*,?\s*${DMS}\s*$`, 'i')

function dms(d: string, m: string | undefined, s: string | undefined, hemi: string) {
  const v = Number(d) + Number(m ?? 0) / 60 + Number(s ?? 0) / 3600
  return /[SW]/i.test(hemi) ? -v : v
}

/**
 * Where a pasted text points: "-33.8688, 151.1956", degrees-minutes-seconds,
 * or a Google Maps / Apple Maps / OpenStreetMap link. Null when it's none of
 * those (then it's an address to search for).
 */
export function parseLocation(text: string): LatLon | null {
  const t = text.trim()
  if (!t) return null
  let m = PAIR.exec(t)
  if (m) return valid(Number(m[1]), Number(m[2]))
  m = DMS_PAIR.exec(t)
  if (m) {
    const a = dms(m[1], m[2], m[3], m[4])
    const b = dms(m[5], m[6], m[7], m[8])
    const aIsLat = /[NS]/i.test(m[4])
    if (aIsLat === /[NS]/i.test(m[8])) return null
    return aIsLat ? valid(a, b) : valid(b, a)
  }
  return fromMapLink(t)
}

function fromMapLink(t: string): LatLon | null {
  let u: URL
  try {
    u = new URL(t)
  } catch {
    return null
  }
  const pair = (s: string | null) => {
    const m = s ? new RegExp(String.raw`^(${NUM}),\s*(${NUM})`).exec(s) : null
    return m ? valid(Number(m[1]), Number(m[2])) : null
  }
  const q = u.searchParams
  // Google: the place itself (!3d<lat>!4d<lon>) beats the view (@lat,lon,zoom).
  const place = /!3d(-?\d+(?:\.\d+)?)!4d(-?\d+(?:\.\d+)?)/.exec(u.pathname + u.search)
  if (place) return valid(Number(place[1]), Number(place[2]))
  for (const k of ['q', 'query', 'll', 'sll', 'destination', 'center', 'mlat']) {
    if (k === 'mlat') {
      const lat = q.get('mlat')
      const lon = q.get('mlon')
      if (lat && lon) return valid(Number(lat), Number(lon))
      continue
    }
    const p = pair(q.get(k))
    if (p) return p
  }
  const at = /@(-?\d+(?:\.\d+)?),(-?\d+(?:\.\d+)?)/.exec(u.pathname)
  if (at) return valid(Number(at[1]), Number(at[2]))
  // OpenStreetMap: #map=zoom/lat/lon
  const osm = /map=\d+(?:\.\d+)?\/(-?\d+(?:\.\d+)?)\/(-?\d+(?:\.\d+)?)/.exec(u.hash)
  if (osm) return valid(Number(osm[1]), Number(osm[2]))
  return null
}

/** "33.86880° S, 151.19560° E" */
export function formatLatLon({ lat, lon }: LatLon, digits = 5) {
  return `${Math.abs(lat).toFixed(digits)}° ${lat < 0 ? 'S' : 'N'}, ${Math.abs(lon).toFixed(digits)}° ${lon < 0 ? 'W' : 'E'}`
}

/** For copying into other tools: "-33.86880, 151.19560". */
export function plainLatLon({ lat, lon }: LatLon, digits = 6) {
  return `${lat.toFixed(digits)}, ${lon.toFixed(digits)}`
}

export const SOURCE_LABEL: Record<Geo['source'], string> = {
  manual: 'Set by hand',
  photo: 'From the photo’s GPS',
  video: 'From the video’s location tag',
  ifc: 'From the model’s site',
  usd: 'From the model’s georeference',
  file: 'From the file',
}

/** Opens the spot in the person's own maps (Google Maps; it hands off to apps on phones). */
export function externalMapUrl({ lat, lon }: LatLon) {
  return `https://www.google.com/maps/search/?api=1&query=${lat.toFixed(6)},${lon.toFixed(6)}`
}

/** A south, west, north, east box around points (null when there are none). */
export function bounds(points: LatLon[]): [number, number, number, number] | null {
  if (points.length === 0) return null
  let s = 90
  let w = 180
  let n = -90
  let e = -180
  for (const p of points) {
    s = Math.min(s, p.lat)
    n = Math.max(n, p.lat)
    w = Math.min(w, p.lon)
    e = Math.max(e, p.lon)
  }
  return [s, w, n, e]
}

/** An address search answer, shortened for a place name: "100, Harris Street, Pyrmont, Sydney, Council of the City of Sydney, NSW, 2009, Australia" →
 *  "100 Harris Street, Pyrmont". */
export function shortLabel(full: string) {
  const parts = full.split(',').map((s) => s.trim()).filter(Boolean)
  // A house number on its own joins its street ("100", "Harris Street").
  const n = parts.findIndex((p, i) => i < 3 && /^\d+[a-z]?(?:[-/]\d+[a-z]?)?$/i.test(p))
  if (n !== -1 && n + 1 < parts.length) parts.splice(n, 2, `${parts[n]} ${parts[n + 1]}`)
  return parts.slice(0, 2).join(', ').slice(0, 200)
}


// --- placing 3D models ----------------------------------------------------------

/** What a model's numbers are in, as the scale that turns them into metres. */
export const MODEL_UNITS = [
  { id: 'm', label: 'Metres', scale: 1 },
  { id: 'cm', label: 'Centimetres', scale: 0.01 },
  { id: 'mm', label: 'Millimetres', scale: 0.001 },
  { id: 'in', label: 'Inches', scale: 0.0254 },
  { id: 'ft', label: 'Feet', scale: 0.3048 },
] as const

/** The unit a scale stands for, or 'custom'. */
export function unitOf(scale: number | null | undefined): string {
  const s = scale ?? 1
  return MODEL_UNITS.find((u) => Math.abs(u.scale - s) < 1e-9)?.id ?? 'custom'
}

/** A heading in 0–359.x, whatever was typed or turned. */
export function normHeading(deg: number): number {
  if (!Number.isFinite(deg)) return 0
  const h = ((deg % 360) + 360) % 360
  return Math.round(h * 10) / 10 === 360 ? 0 : Math.round(h * 10) / 10
}

/** "Faces 270° · in millimetres · 2.5 m up", for a placed model; '' when it's as it came. */
export function placementSummary(g: { heading?: number | null; scale?: number | null; alt?: number | null; anchor?: string | null; source?: string }): string {
  if (g.source && g.source !== 'manual') return ''
  const parts: string[] = []
  if (g.heading) parts.push(`Faces ${normHeading(g.heading)}°`)
  const u = unitOf(g.scale)
  if (u === 'custom') parts.push(`Scaled ×${g.scale}`)
  else if (u !== 'm') parts.push(`In ${MODEL_UNITS.find((x) => x.id === u)!.label.toLowerCase()}`)
  if (g.alt) parts.push(`${g.alt} m up`)
  if (g.anchor === 'origin') parts.push('By its origin')
  return parts.join(' · ')
}

/** "68 × 66 m, 216 m tall" from a model's size in metres. */
export function formatModelSize([x, y, z]: [number, number, number]): string {
  const m = (v: number) => (v >= 100 ? Math.round(v).toString() : v >= 10 ? v.toFixed(1).replace(/\.0$/, '') : v.toFixed(2).replace(/\.?0+$/, ''))
  return `${m(x)} × ${m(z)} m, ${m(y)} m tall`
}
