// The drive's map, drawn with MapLibre GL over OpenFreeMap tiles (the style
// URLs come from /config). Loaded only when a map is shown (React.lazy), so
// nobody else downloads it.
//
//  - places: located files and folders, clustered; a click on a pin picks it,
//    on a cluster zooms in. Reports the view so the list can follow it.
//  - pick: one marker; click the map or drag the marker to move it.
//  - show: one marker, nothing to touch (the details panel).
//
// Placed 3D models (lib/mapModels.ts) stand on the map in places and pick
// mode: tilt with right-drag or two fingers to see them.

import { useEffect, useRef } from 'react'
import { LngLat, LngLatBounds, Map as MlMap, Marker, NavigationControl, setWorkerUrl, type GeoJSONSource, type LngLatLike, type MapLayerMouseEvent, type MapMouseEvent } from 'maplibre-gl'
import type { FeatureCollection, Point } from 'geojson'
import 'maplibre-gl/dist/maplibre-gl.css'
// MapLibre finds its worker next to its own file, which bundling moves: hand
// it the worker's URL (the file is self-contained, so it's copied as is).
import workerUrl from 'maplibre-gl/dist/maplibre-gl-worker.mjs?url'
import { useQueryClient } from '@tanstack/react-query'
import { keys } from '../api/queries'
import type { Config } from '../api/types'
import type { LatLon } from '../lib/geo'
import { ModelLayer, zoomToFit, type MapModel, type ModelInfo } from '../lib/mapModels'

export interface MapPlace extends LatLon {
  id: string
  name: string
  kind: 'file' | 'folder'
  /** A placed 3D model to draw when zoomed in. */
  model?: MapModel
}

/** Models drawn at once on the folder map, nearest the middle first, from this zoom in. */
const MAX_MODELS = 6
const MODEL_ZOOM = 14

export type GeoMapProps = {
  className?: string
  label: string
} & (
  | { mode: 'places'; places: MapPlace[]; selectedId?: string | null; onPick: (id: string | null) => void; onView?: (bbox: [number, number, number, number]) => void; fitKey?: string }
  | {
      mode: 'pick'
      value: LatLon | null
      onChange: (p: LatLon) => void
      focus?: { at: LatLon; bbox?: [number, number, number, number] } | null
      /** A 3D model standing at the pin (its placement's lat/lon is the pin's). */
      model?: MapModel | null
      onModelInfo?: (info: ModelInfo | null) => void
      /** Change it to frame the model again. */
      fitModel?: number
    }
  | { mode: 'show'; value: LatLon }
)

setWorkerUrl(workerUrl)

const LIGHT = 'https://tiles.openfreemap.org/styles/liberty'
const DARK = 'https://tiles.openfreemap.org/styles/dark'

function isDark() {
  const t = document.documentElement.dataset.theme
  if (t === 'dark') return true
  if (t === 'light') return false
  return window.matchMedia?.('(prefers-color-scheme: dark)').matches ?? false
}

function token(name: string, fallback: string) {
  return getComputedStyle(document.documentElement).getPropertyValue(name).trim() || fallback
}

const ll = (p: LatLon): LngLatLike => [p.lon, p.lat]

function placesData(places: MapPlace[], selected: string | null | undefined): FeatureCollection<Point> {
  return {
    type: 'FeatureCollection',
    features: places.map((p) => ({
      type: 'Feature',
      geometry: { type: 'Point', coordinates: [p.lon, p.lat] },
      properties: { id: p.id, name: p.name, kind: p.kind, selected: p.id === selected },
    })),
  }
}

export default function GeoMap(props: GeoMapProps) {
  const el = useRef<HTMLDivElement>(null)
  const map = useRef<MlMap | null>(null)
  const marker = useRef<Marker | null>(null)
  const ready = useRef(false)
  const models = useRef<ModelLayer | null>(null)
  const latest = useRef(props)
  latest.current = props
  const qc = useQueryClient()
  const cfg = qc.getQueryData<Config>(keys.config)?.map

  // Create once; props flow in through the effects below.
  useEffect(() => {
    const p = latest.current
    const start = p.mode === 'places' ? null : p.mode === 'pick' ? p.value : p.value
    const m = new MlMap({
      container: el.current!,
      style: isDark() ? (cfg?.style_dark ?? DARK) : (cfg?.style ?? LIGHT),
      center: start ? ll(start) : [134, -26], // Australia, until there's something to show
      zoom: start ? (p.mode === 'show' ? 14 : 15) : 2.6,
      interactive: p.mode !== 'show',
      attributionControl: { compact: true },
      cooperativeGestures: false,
      maxPitch: 75,
    })
    map.current = m
    if (p.mode !== 'show') m.addControl(new NavigationControl({ visualizePitch: true }), 'top-right')
    else m.touchZoomRotate.disableRotation()
    const accent = token('--accent', '#496497')

    if (p.mode !== 'places') {
      const mk = new Marker({ color: accent, draggable: p.mode === 'pick' })
      marker.current = mk
      if (start) mk.setLngLat(ll(start)).addTo(m)
      mk.on('dragend', () => {
        const at = mk.getLngLat()
        const cur = latest.current
        if (cur.mode === 'pick') cur.onChange({ lat: at.lat, lon: wrap(at.lng) })
      })
      if (p.mode === 'pick') {
        m.getCanvas().style.cursor = 'crosshair'
        m.on('click', (e: MapMouseEvent) => {
          const cur = latest.current
          if (cur.mode === 'pick') cur.onChange({ lat: e.lngLat.lat, lon: wrap(e.lngLat.lng) })
        })
      }
    }

    m.on('load', () => {
      ready.current = true
      const cur = latest.current
      // The credit starts open, which covers most of a small map: keep it
      // behind its (i) button there.
      if (cur.mode === 'show') {
        // MapLibre opens it again when the map first settles its size.
        const shut = () => el.current?.querySelector('.maplibregl-ctrl-attrib')?.classList.remove('maplibregl-compact-show')
        shut()
        m.once('idle', shut)
      }
      if (cur.mode !== 'show') {
        const layer = new ModelLayer()
        layer.onInfo = (id, info) => {
          const c = latest.current
          if (c.mode !== 'pick' || c.model?.id !== id) return
          c.onModelInfo?.(info)
          if (info) frameModel(m, c.model.placement, info)
        }
        models.current = layer
        m.addLayer(layer)
        if (cur.mode === 'pick') {
          showPickModel(layer, cur)
          // The map's own buildings stand where the model goes: see through them.
          for (const l of m.getStyle().layers) if (l.type === 'fill-extrusion') m.setPaintProperty(l.id, 'fill-extrusion-opacity', 0.35)
        }
      }
      if (cur.mode !== 'places') return
      m.addSource('places', { type: 'geojson', data: placesData(cur.places, cur.selectedId), cluster: true, clusterRadius: 44, clusterMaxZoom: 16 })
      const ink = token('--accent-ink', '#ffffff')
      m.addLayer({
        id: 'clusters',
        type: 'circle',
        source: 'places',
        filter: ['has', 'point_count'],
        paint: {
          'circle-color': accent,
          'circle-opacity': 0.88,
          'circle-radius': ['step', ['get', 'point_count'], 15, 10, 19, 100, 24, 1000, 30],
          'circle-stroke-width': 3,
          'circle-stroke-color': ink,
        },
      })
      m.addLayer({
        id: 'cluster-count',
        type: 'symbol',
        source: 'places',
        filter: ['has', 'point_count'],
        layout: { 'text-field': ['get', 'point_count_abbreviated'], 'text-size': 12, 'text-font': ['Noto Sans Bold'], 'text-allow-overlap': true },
        paint: { 'text-color': ink },
      })
      m.addLayer({
        id: 'place',
        type: 'circle',
        source: 'places',
        filter: ['!', ['has', 'point_count']],
        paint: {
          'circle-color': ['case', ['==', ['get', 'kind'], 'folder'], token('--warn', '#b7791f'), accent],
          'circle-radius': ['case', ['get', 'selected'], 10, 7],
          'circle-stroke-width': ['case', ['get', 'selected'], 4, 2.5],
          'circle-stroke-color': ink,
        },
      })
      m.addLayer({
        id: 'place-label',
        type: 'symbol',
        source: 'places',
        filter: ['!', ['has', 'point_count']],
        minzoom: 14,
        layout: { 'text-field': ['get', 'name'], 'text-size': 12, 'text-offset': [0, 1.2], 'text-anchor': 'top', 'text-font': ['Noto Sans Regular'], 'text-max-width': 12, 'text-optional': true },
        paint: { 'text-color': token('--ink', '#1c1c1a'), 'text-halo-color': token('--sheet', '#ffffff'), 'text-halo-width': 1.4 },
      })
      m.on('click', 'clusters', async (e: MapLayerMouseEvent) => {
        const f = e.features?.[0]
        if (!f) return
        const src = m.getSource('places') as GeoJSONSource
        const zoom = await src.getClusterExpansionZoom(f.properties.cluster_id as number)
        m.easeTo({ center: (f.geometry as Point).coordinates as [number, number], zoom })
      })
      m.on('click', 'place', (e: MapLayerMouseEvent) => {
        e.preventDefault()
        const id = e.features?.[0]?.properties.id as string | undefined
        const cur = latest.current
        if (id && cur.mode === 'places') cur.onPick(id)
      })
      m.on('click', (e: MapMouseEvent) => {
        if (e.defaultPrevented) return
        const hit = m.queryRenderedFeatures(e.point, { layers: ['place', 'clusters'] })
        const cur = latest.current
        if (hit.length === 0 && cur.mode === 'places') cur.onPick(null)
      })
      for (const layer of ['clusters', 'place']) {
        m.on('mouseenter', layer, () => (m.getCanvas().style.cursor = 'pointer'))
        m.on('mouseleave', layer, () => (m.getCanvas().style.cursor = ''))
      }
      fit(m, cur.places)
      showModels(m, models.current, cur.places)
      m.on('moveend', () => {
        const c = latest.current
        if (c.mode !== 'places') return
        showModels(m, models.current, c.places)
        if (!c.onView) return
        const b = m.getBounds()
        c.onView([b.getSouth(), b.getWest(), b.getNorth(), b.getEast()])
      })
    })
    return () => {
      ready.current = false
      m.remove()
      map.current = null
      marker.current = null
      models.current = null
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [])

  // Places changed: new data; a new folder (fitKey) fits the view to it.
  const places = props.mode === 'places' ? props.places : null
  const selectedId = props.mode === 'places' ? props.selectedId : null
  const fitKey = props.mode === 'places' ? props.fitKey : undefined
  useEffect(() => {
    const m = map.current
    if (!m || !ready.current || !places) return
    ;(m.getSource('places') as GeoJSONSource | undefined)?.setData(placesData(places, selectedId))
    showModels(m, models.current, places)
  }, [places, selectedId])
  useEffect(() => {
    const m = map.current
    if (!m || !ready.current || !places) return
    fit(m, places)
    // Only when the folder changes, not with every refetch of the view.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [fitKey])

  // The marker follows the value.
  const value = props.mode === 'places' ? null : props.value
  useEffect(() => {
    const m = map.current
    const mk = marker.current
    if (!m || !mk) return
    if (!value) {
      mk.remove()
      return
    }
    mk.setLngLat(ll(value)).addTo(m)
    if (latest.current.mode === 'show') m.jumpTo({ center: ll(value) })
    else if (!m.getBounds().contains(ll(value))) m.easeTo({ center: ll(value) })
  }, [value?.lat, value?.lon]) // eslint-disable-line react-hooks/exhaustive-deps

  // Pick mode: fly to an address found by search.
  const focus = props.mode === 'pick' ? props.focus : null
  useEffect(() => {
    const m = map.current
    if (!m || !focus) return
    if (focus.bbox) {
      const [s, w, n, e] = focus.bbox
      m.fitBounds([[w, s], [e, n]], { padding: 40, maxZoom: 18, duration: 600 })
    } else m.flyTo({ center: ll(focus.at), zoom: 17, duration: 600 })
  }, [focus])

  // Pick mode: the model follows the pin and its placement.
  const model = props.mode === 'pick' ? props.model : null
  const mp = model?.placement
  useEffect(() => {
    const cur = latest.current
    if (models.current && cur.mode === 'pick') showPickModel(models.current, cur)
  }, [model?.id, value?.lat, value?.lon, mp?.heading, mp?.scale, mp?.alt, mp?.anchor]) // eslint-disable-line react-hooks/exhaustive-deps
  const fitModel = props.mode === 'pick' ? props.fitModel : undefined
  useEffect(() => {
    const m = map.current
    const cur = latest.current
    if (!m || !fitModel || cur.mode !== 'pick' || !cur.model || !cur.value) return
    const info = models.current?.info(cur.model.id)
    if (info) frameModel(m, { ...cur.model.placement, ...cur.value }, info)
  }, [fitModel])

  return <div ref={el} className={`geo-map ${props.className ?? ''}`} role="region" aria-label={props.label} />
}

function showPickModel(layer: ModelLayer, p: Extract<GeoMapProps, { mode: 'pick' }>) {
  layer.set(p.model && p.value ? [{ ...p.model, placement: { ...p.model.placement, lat: p.value.lat, lon: p.value.lon } }] : [])
}

/** The folder map: the placed models nearest the middle of the view, once zoomed in. */
function showModels(m: MlMap, layer: ModelLayer | null, places: MapPlace[]) {
  if (!layer || !m.getLayer(layer.id)) return
  const near = m.getZoom() >= MODEL_ZOOM
  m.setLayoutProperty(layer.id, 'visibility', near ? 'visible' : 'none')
  if (!near) return // keep what's loaded for zooming back in
  const b = m.getBounds()
  const c = m.getCenter()
  const inView = places.filter((p) => p.model && b.contains(ll(p)))
  const away = (p: MapPlace) => c.distanceTo(new LngLat(p.lon, p.lat))
  inView.sort((x, y) => away(x) - away(y))
  layer.set(inView.slice(0, MAX_MODELS).map((p) => p.model!))
}

/** Tilt and zoom so the whole model is in view. */
function frameModel(m: MlMap, p: LatLon, info: ModelInfo) {
  const scale = (p as { scale?: number | null }).scale || 1
  // Tilted, a tall model reaches toward the camera: count its height too.
  const across = (Math.max(info.size[0], info.size[2]) + info.size[1]) * scale
  m.easeTo({ center: ll(p), zoom: zoomToFit(p.lat, across, m.getContainer().clientWidth), pitch: 55, duration: 700 })
}

function fit(m: MlMap, places: MapPlace[]) {
  if (places.length === 0) return
  if (places.length === 1) {
    m.jumpTo({ center: ll(places[0]), zoom: 15 })
    return
  }
  const b = new LngLatBounds()
  for (const p of places) b.extend(ll(p))
  m.fitBounds(b, { padding: 60, maxZoom: 16, duration: 0 })
}

function wrap(lon: number) {
  return ((((lon + 180) % 360) + 360) % 360) - 180
}
