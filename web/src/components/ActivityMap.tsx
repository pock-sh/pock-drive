// Where share links were opened from: one circle per place, sized by how
// much happened there, ringed where something was downloaded. MapLibre over
// the drive's OpenFreeMap style, flat so every place shows at once (a globe
// hides half the world). Split off (lazy) like GeoMap.

import { useEffect, useRef } from 'react'
import { LngLatBounds, Map as MlMap, NavigationControl, Popup, setWorkerUrl, type GeoJSONSource, type MapLayerMouseEvent } from 'maplibre-gl'
import type { FeatureCollection, Point } from 'geojson'
import 'maplibre-gl/dist/maplibre-gl.css'
import workerUrl from 'maplibre-gl/dist/maplibre-gl-worker.mjs?url'
import { useQueryClient } from '@tanstack/react-query'
import { keys } from '../api/queries'
import type { ActivityPlace, Config } from '../api/types'
import { flag, placeKey, placeLabel } from '../lib/links'

setWorkerUrl(workerUrl)

const LIGHT = 'https://tiles.openfreemap.org/styles/liberty'
const DARK = 'https://tiles.openfreemap.org/styles/dark'
const CREDIT = 'IP geolocation by <a href="https://db-ip.com" target="_blank" rel="noopener">DB-IP</a>'

function isDark() {
  const t = document.documentElement.dataset.theme
  if (t === 'dark') return true
  if (t === 'light') return false
  return window.matchMedia?.('(prefers-color-scheme: dark)').matches ?? false
}

function token(name: string, fallback: string) {
  return getComputedStyle(document.documentElement).getPropertyValue(name).trim() || fallback
}

function toData(places: ActivityPlace[], selected: string | null): FeatureCollection<Point> {
  return {
    type: 'FeatureCollection',
    features: places.map((p) => {
      const key = placeKey(p)
      return {
        type: 'Feature',
        id: key,
        geometry: { type: 'Point', coordinates: [p.lon, p.lat] },
        properties: {
          key,
          weight: p.opens + p.previews + p.downloads,
          downloads: p.downloads,
          selected: key === selected,
        },
      }
    }),
  }
}

function esc(s: string) {
  return s.replace(/[&<>"']/g, (c) => `&#${c.charCodeAt(0)};`)
}

function popupHtml(p: ActivityPlace) {
  const row = (label: string, n: number) => (n > 0 ? `<span><b>${n}</b> ${label}</span>` : '')
  return `<div class="amap-pop"><strong>${flag(p.country)} ${esc(placeLabel(p, { long: true }))}</strong><div>${[
    row(p.visitors === 1 ? 'visitor' : 'visitors', p.visitors),
    row(p.opens === 1 ? 'open' : 'opens', p.opens),
    row(p.previews === 1 ? 'preview' : 'previews', p.previews),
    row(p.downloads === 1 ? 'download' : 'downloads', p.downloads),
  ].join('')}</div></div>`
}

export default function ActivityMap({ places, label, selected, onSelect }: { places: ActivityPlace[]; label: string; selected?: string | null; onSelect?: (key: string | null) => void }) {
  const el = useRef<HTMLDivElement>(null)
  const map = useRef<MlMap | null>(null)
  const ready = useRef(false)
  const popup = useRef<Popup | null>(null)
  const latest = useRef({ places, selected: selected ?? null, onSelect })
  latest.current = { places, selected: selected ?? null, onSelect }
  const qc = useQueryClient()
  const cfg = qc.getQueryData<Config>(keys.config)?.map

  useEffect(() => {
    const dark = isDark()
    const m = new MlMap({
      container: el.current!,
      style: dark ? (cfg?.style_dark ?? DARK) : (cfg?.style ?? LIGHT),
      center: [20, 25],
      zoom: 0.6,
      minZoom: -1,
      attributionControl: { compact: true, customAttribution: CREDIT },
      cooperativeGestures: true,
    })
    map.current = m
    m.addControl(new NavigationControl({ showCompass: false }), 'top-right')
    popup.current = new Popup({ closeButton: false, closeOnClick: false, offset: 12, className: 'amap-popup' })
    const series = token('--series-1', '#2a78d6')
    const ring = token('--accent', '#496497')
    const sheet = token('--sheet', '#ffffff')

    m.on('load', () => {
      ready.current = true
      const cur = latest.current
      m.addSource('activity', { type: 'geojson', data: toData(cur.places, cur.selected) })
      const max = Math.max(1, ...cur.places.map((p) => p.opens + p.previews + p.downloads))
      const radius = ['interpolate', ['linear'], ['sqrt', ['/', ['get', 'weight'], max]], 0, 5, 1, 22] as unknown as number
      // A soft halo, the place, then a ring where files were downloaded.
      m.addLayer({
        id: 'activity-halo',
        type: 'circle',
        source: 'activity',
        paint: { 'circle-color': series, 'circle-opacity': 0.16, 'circle-radius': ['*', radius, 1.9] as unknown as number, 'circle-blur': 0.6 },
      })
      m.addLayer({
        id: 'activity-dot',
        type: 'circle',
        source: 'activity',
        paint: {
          'circle-color': series,
          'circle-opacity': 0.85,
          'circle-radius': radius,
          'circle-stroke-color': ['case', ['get', 'selected'], token('--ink', '#1c2124'), sheet] as unknown as string,
          'circle-stroke-width': ['case', ['get', 'selected'], 2.5, 1.5] as unknown as number,
        },
      })
      m.addLayer({
        id: 'activity-downloads',
        type: 'circle',
        source: 'activity',
        filter: ['>', ['get', 'downloads'], 0],
        paint: {
          'circle-color': 'rgba(0,0,0,0)',
          'circle-radius': ['+', radius, 4] as unknown as number,
          'circle-stroke-color': ring,
          'circle-stroke-width': 2.5,
        },
      })
      const at = (e: MapLayerMouseEvent) => {
        const key = e.features?.[0]?.properties?.key as string | undefined
        return key ? latest.current.places.find((p) => placeKey(p) === key) : undefined
      }
      m.on('mousemove', 'activity-dot', (e) => {
        const p = at(e)
        if (!p) return
        m.getCanvas().style.cursor = 'pointer'
        popup.current!.setLngLat([p.lon, p.lat]).setHTML(popupHtml(p)).addTo(m)
      })
      m.on('mouseleave', 'activity-dot', () => {
        m.getCanvas().style.cursor = ''
        popup.current!.remove()
      })
      m.on('click', 'activity-dot', (e) => {
        const p = at(e)
        if (p) latest.current.onSelect?.(placeKey(p) === latest.current.selected ? null : placeKey(p))
      })
      m.resize()
      fit(m, cur.places)
    })
    // Keep everything framed as the card settles its size, until they move the map.
    let touched = false
    m.on('dragstart', () => (touched = true))
    m.on('zoomstart', (e) => {
      if ((e as { originalEvent?: Event }).originalEvent) touched = true
    })
    const ro = new ResizeObserver(() => {
      m.resize()
      if (ready.current && !touched) fit(m, latest.current.places)
    })
    ro.observe(el.current!)
    return () => {
      ro.disconnect()
      ready.current = false
      popup.current?.remove()
      m.remove()
      map.current = null
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [])

  // New data: redraw, and frame it when the set of places changed.
  const sig = places.map(placeKey).join(';')
  useEffect(() => {
    const m = map.current
    if (!m || !ready.current) return
    ;(m.getSource('activity') as GeoJSONSource | undefined)?.setData(toData(places, selected ?? null))
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [places, selected])
  useEffect(() => {
    const m = map.current
    if (!m || !ready.current) return
    fit(m, latest.current.places)
  }, [sig])

  // A place picked in the list flies there.
  useEffect(() => {
    const m = map.current
    if (!m || !ready.current || !selected) return
    const p = latest.current.places.find((x) => placeKey(x) === selected)
    if (p) m.flyTo({ center: [p.lon, p.lat], zoom: Math.max(m.getZoom(), 4), duration: 900 })
  }, [selected])

  return <div ref={el} className="amap" role="img" aria-label={label} />
}

function fit(m: MlMap, places: ActivityPlace[]) {
  if (places.length === 0) {
    m.jumpTo({ center: [20, 25], zoom: 0.6 })
    return
  }
  if (places.length === 1) {
    m.jumpTo({ center: [places[0]!.lon, places[0]!.lat], zoom: 3.2 })
    return
  }
  const b = new LngLatBounds()
  for (const p of places) b.extend([p.lon, p.lat])
  m.fitBounds(b, { padding: { top: 44, bottom: 64, left: 44, right: 64 }, maxZoom: 5, duration: 0 })
}
