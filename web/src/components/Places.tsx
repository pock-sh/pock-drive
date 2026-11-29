// Locations in the web app: the folder map view, the Location row in the
// details panel, and the dialog for setting one. The map itself (MapLibre)
// is split off in GeoMap and loaded only when one is on screen.

import { Suspense, useMemo, useState, type FormEvent } from 'react'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import { api, errorMessage, thumbnailUrl } from '../api/client'
import { signedDerivativeUrl } from '../api/governance'
import { keys, patchNodeInCaches } from '../api/queries'
import type { Config, DriveNode, Geo, GeocodeResult } from '../api/types'
import { lazyPage } from '../lib/build'
import { fileKind } from '../lib/format'
import {
  MODEL_UNITS,
  SOURCE_LABEL,
  externalMapUrl,
  formatLatLon,
  formatModelSize,
  normHeading,
  parseLocation,
  placementSummary,
  plainLatLon,
  shortLabel,
  unitOf,
  type LatLon,
} from '../lib/geo'
import { copyText } from '../lib/keys'
import type { MapModel, ModelInfo } from '../lib/mapModels'
import { viewerBudget, viewerPlan } from '../lib/viewer'
import { useDerivatives } from './AecPreview'
import { Dialog } from './Dialog'
import { FileIcon } from './FileIcon'
import type { MapPlace } from './GeoMap'
import { Icon } from './Icon'
import { toast } from './Toast'
import { Button, EmptyState, ErrorState, Field, IconButton, Select, Spinner, TextInput } from './ui'

const GeoMap = lazyPage(() => import('./GeoMap'))

function MapLoading() {
  return (
    <div className="geo-map geo-map-loading">
      <Spinner label="Loading map" />
    </div>
  )
}

/** A model's GLB, for the map to draw: the worker's copy, or a .glb file itself (`direct`). */
function mapModel(node: DriveNode, geo: Pick<Geo, 'lat' | 'lon' | 'alt' | 'heading' | 'scale' | 'anchor'>, direct = false): MapModel {
  const version = node.current_version?.id
  return {
    id: `${node.id}:${version ?? ''}`,
    placement: { lat: geo.lat, lon: geo.lon, alt: geo.alt, heading: geo.heading, scale: geo.scale, anchor: geo.anchor },
    resolve: (signal) =>
      direct ? api.signedContentUrl(node.id, { disposition: 'inline', version }, signal) : signedDerivativeUrl(node.id, 'model', version, signal),
  }
}

/** Something in the drive that can have a location of its own. */
export function canLocate(n: DriveNode) {
  return n.kind !== 'shortcut' && n.parent_id !== null
}

// --- the folder's map view -----------------------------------------------------

export function PlacesView({ folder, onOpen }: { folder: DriveNode; onOpen: (n: DriveNode) => void }) {
  // The whole folder first; when that's more than the API returns at once,
  // the map's view narrows it.
  const [box, setBox] = useState<[number, number, number, number] | null>(null)
  const [picked, setPicked] = useState<string | null>(null)
  const whole = useQuery({ queryKey: keys.places(folder.id), queryFn: () => api.places(folder.id) })
  const narrowed = useQuery({
    queryKey: keys.places(folder.id, box?.map((v) => v.toFixed(3)).join(',')),
    queryFn: () => api.places(folder.id, box!),
    enabled: !!box && !!whole.data?.truncated,
    placeholderData: (prev) => prev,
  })
  const data = (whole.data?.truncated && narrowed.data) || whole.data
  const places = useMemo<MapPlace[]>(() => {
    // Models open on their own on the map only when the 3D viewer would open them on its own.
    const budget = viewerBudget()
    return (data?.items ?? []).map(({ node, geo }) => ({
      id: node.id,
      name: node.name,
      kind: node.kind === 'folder' ? 'folder' : 'file',
      lat: geo.lat,
      lon: geo.lon,
      model: geo.model_size && viewerPlan(geo.model_size, null, budget).mode === 'auto' ? mapModel(node, geo, geo.model_file) : undefined,
    }))
  }, [data])
  const pick = data?.items.find((p) => p.node.id === picked)

  if (whole.isPending) return <div className="places places-loading"><Spinner label="Loading places" /></div>
  if (whole.error) return <ErrorState error={whole.error} onRetry={() => void whole.refetch()} />
  if (whole.data.items.length === 0) {
    return (
      <EmptyState icon="map" title={folder.parent_id ? 'Nothing in this folder has a location yet' : 'Nothing in the drive has a location yet'}>
        Photos with GPS, videos from phones and IFC models with a site location appear here by themselves. To place anything else, open its details and choose Add location.
      </EmptyState>
    )
  }
  return (
    <div className="places">
      <Suspense fallback={<MapLoading />}>
        <GeoMap
          mode="places"
          label={`Map of ${folder.parent_id ? folder.name : 'the drive'}`}
          places={places}
          selectedId={picked}
          onPick={setPicked}
          onView={whole.data.truncated ? setBox : undefined}
          fitKey={folder.id}
        />
      </Suspense>
      <div className="places-count" aria-live="polite">
        {data!.truncated ? `Showing the newest ${places.length.toLocaleString()}: zoom in for the rest` : `${places.length.toLocaleString()} ${places.length === 1 ? 'place' : 'places'}`}
        {narrowed.isFetching && <Spinner size={12} />}
      </div>
      {pick && (
        <div className="place-card" role="dialog" aria-label={pick.node.name}>
          <div className="place-card-thumb">
            {pick.node.thumbnail ? <img src={thumbnailUrl(pick.node)} alt="" loading="lazy" /> : <FileIcon kind={pick.node.kind} mime={pick.node.mime} name={pick.node.name} size={30} />}
          </div>
          <div className="place-card-body">
            <strong title={pick.node.name}>{pick.node.name}</strong>
            <span>{pick.geo.label || formatLatLon(pick.geo, 4)}</span>
          </div>
          <Button size="s" variant="primary" onClick={() => onOpen(pick.node)}>
            {pick.node.kind === 'folder' ? 'Open' : 'Preview'}
          </Button>
          <IconButton icon="x" label="Close" size={15} onClick={() => setPicked(null)} />
        </div>
      )}
    </div>
  )
}

// --- the details panel ---------------------------------------------------------

export function LocationRow({ node }: { node: DriveNode }) {
  const [editing, setEditing] = useState(false)
  const geo = node.geo
  const canEdit = node.can.write && canLocate(node)
  if (!geo && !canEdit) return null
  return (
    <div className="info-row info-location">
      <dt>Location</dt>
      <dd>
        {geo ? (
          <>
            <Suspense fallback={<MapLoading />}>
              <GeoMap mode="show" value={geo} label={`Where ${node.name} is`} className="geo-mini" />
            </Suspense>
            {geo.label && <span>{geo.label}</span>}
            <span className="info-sub">
              {formatLatLon(geo)}
              <IconButton icon="copy" label="Copy coordinates" size={13} onClick={async () => toast((await copyText(plainLatLon(geo))) ? 'Coordinates copied.' : 'Couldn’t copy.')} />
            </span>
            <span className="info-sub">{SOURCE_LABEL[geo.source]}</span>
            {placementSummary(geo) && <span className="info-sub">{placementSummary(geo)}</span>}
            <span className="location-actions">
              <a href={externalMapUrl(geo)} target="_blank" rel="noreferrer noopener" className="link">
                Open in Maps
              </a>
              {canEdit && (
                <Button size="s" variant="ghost" onClick={() => setEditing(true)}>
                  {geo.source === 'manual' ? 'Change' : 'Set by hand'}
                </Button>
              )}
            </span>
          </>
        ) : (
          <Button size="s" variant="ghost" icon="place" onClick={() => setEditing(true)}>
            Add location
          </Button>
        )}
      </dd>
      {editing && <LocationDialog node={node} onClose={() => setEditing(false)} />}
    </div>
  )
}

// --- setting one -----------------------------------------------------------------

export function LocationDialog({ node, onClose }: { node: DriveNode; onClose: () => void }) {
  const qc = useQueryClient()
  const addressSearch = qc.getQueryData<Config>(keys.config)?.map?.address_search ?? false
  const start = node.geo ?? null
  const [at, setAt] = useState<LatLon | null>(start ? { lat: start.lat, lon: start.lon } : null)
  const [label, setLabel] = useState(start?.source === 'manual' ? (start.label ?? '') : '')
  const [query, setQuery] = useState('')
  const [results, setResults] = useState<GeocodeResult[] | null>(null)
  const [focus, setFocus] = useState<{ at: LatLon; bbox?: [number, number, number, number] } | null>(null)
  const [finding, setFinding] = useState(false)
  const [findError, setFindError] = useState<string | null>(null)
  const [busy, setBusy] = useState(false)
  // Placing a 3D model: kept from the hand-set location, so saving a new pin doesn't lose it.
  const manual = start?.source === 'manual' ? start : null
  const [heading, setHeading] = useState(manual?.heading ?? 0)
  const [scale, setScale] = useState(manual?.scale ?? 1)
  const [height, setHeight] = useState(manual?.alt ?? 0)
  const [anchor, setAnchor] = useState<'center' | 'origin'>(manual?.anchor ?? start?.anchor ?? 'center')
  const glb = useModelCopy(node)
  const [modelInfo, setModelInfo] = useState<ModelInfo | null | undefined>(undefined)
  const [fitModel, setFitModel] = useState(0)
  const model = useMemo(
    () => (glb.drawable && at ? mapModel(node, { ...at, alt: height, heading, scale, anchor }, glb.direct) : null),
    [glb.drawable, glb.direct, node, at, height, heading, scale, anchor],
  )

  const choose = (p: LatLon, bbox?: [number, number, number, number]) => {
    setAt(p)
    setFocus({ at: p, bbox })
  }

  const find = async (e?: FormEvent) => {
    e?.preventDefault()
    setFindError(null)
    setResults(null)
    const q = query.trim()
    if (!q) return
    const p = parseLocation(q)
    if (p) return choose(p)
    if (!addressSearch) return setFindError('Paste coordinates or a map link, or click the map.')
    setFinding(true)
    try {
      const r = await api.geocode(q)
      if (r.items.length === 0) setFindError('No match. Try a fuller address, or click the map.')
      else if (r.items.length === 1) pickResult(r.items[0])
      else setResults(r.items)
    } catch (err) {
      setFindError(errorMessage(err))
    } finally {
      setFinding(false)
    }
  }

  const pickResult = (r: GeocodeResult) => {
    setResults(null)
    choose({ lat: r.lat, lon: r.lon }, r.bbox)
    if (!label.trim()) setLabel(shortLabel(r.label))
  }

  const finish = async (fn: () => Promise<DriveNode>, done: string) => {
    setBusy(true)
    try {
      const updated = await fn()
      patchNodeInCaches(qc, node.id, { geo: updated.geo })
      void qc.invalidateQueries({ queryKey: ['places'] })
      toast(done)
      onClose()
    } catch (err) {
      toast(`Couldn’t change the location of “${node.name}”. ${errorMessage(err)}`, { tone: 'danger' })
    } finally {
      setBusy(false)
    }
  }

  const save = () =>
    at &&
    finish(
      () =>
        api.setGeo(node.id, {
          lat: at.lat,
          lon: at.lon,
          label: label.trim(),
          alt: height || null,
          heading: heading || null,
          scale: scale === 1 ? null : scale,
          anchor: glb.isModel || manual?.anchor ? anchor : '',
        }),
      `Placed “${node.name}” on the map`,
    )
  const remove = () => finish(() => api.clearGeo(node.id), start && start.source !== 'manual' ? 'Back to the location from the file' : `Removed the location of “${node.name}”`)

  return (
    <Dialog
      open
      onClose={onClose}
      size="l"
      title={start ? `Location of “${node.name}”` : `Add a location to “${node.name}”`}
      description={
        (addressSearch ? 'Search for an address, paste coordinates or a Google Maps link, or click the map.' : 'Paste coordinates or a Google Maps link, or click the map.') +
        (glb.isModel ? ' Then turn and size the model to fit; right-drag or use two fingers to tilt the map.' : '')
      }
      footer={
        <>
          {start?.source === 'manual' && (
            <Button variant="danger-ghost" onClick={remove} disabled={busy} className="dialog-footer-start">
              Remove
            </Button>
          )}
          <Button onClick={onClose} disabled={busy}>
            Cancel
          </Button>
          <Button variant="primary" onClick={save} disabled={!at || busy}>
            {busy ? 'Saving…' : 'Save'}
          </Button>
        </>
      }
    >
      <form className="location-find" onSubmit={find}>
        <TextInput
          value={query}
          onChange={(e) => setQuery(e.target.value)}
          placeholder={addressSearch ? '100 Harris St, Pyrmont   or   -33.8688, 151.1956' : '-33.8688, 151.1956   or a map link'}
          aria-label="Address, coordinates or map link"
          maxLength={2000}
          data-autofocus
        />
        <Button type="submit" icon="search" disabled={!query.trim() || finding}>
          {finding ? 'Finding…' : 'Find'}
        </Button>
      </form>
      {findError && <p className="field-error" role="alert">{findError}</p>}
      {results && (
        <ul className="location-results" aria-label="Matches">
          {results.map((r, i) => (
            <li key={i}>
              <button type="button" onClick={() => pickResult(r)}>
                <Icon name="place" size={15} />
                <span>{r.label}</span>
              </button>
            </li>
          ))}
        </ul>
      )}
      <Suspense fallback={<MapLoading />}>
        <GeoMap
          mode="pick"
          value={at}
          onChange={setAt}
          focus={focus}
          label="Click to place the pin"
          className={`geo-pick ${glb.isModel ? 'is-model' : ''}`}
          model={model}
          onModelInfo={setModelInfo}
          fitModel={fitModel}
        />
      </Suspense>
      {glb.isModel && (
        <ModelPlacement
          heading={heading}
          onHeading={setHeading}
          scale={scale}
          onScale={setScale}
          height={height}
          onHeight={setHeight}
          anchor={anchor}
          onAnchor={setAnchor}
          status={
            !at
              ? 'Place the pin and the model stands there.'
              : glb.tooLarge
                ? `${glb.tooLarge} The pin and the numbers still work.`
                : modelInfo === undefined
                  ? 'Loading the model…'
                  : modelInfo === null
                    ? 'Couldn’t draw the model here. The pin and the numbers still work.'
                    : `Here it’s ${formatModelSize(modelInfo.size.map((v) => v * scale) as [number, number, number])}.`
          }
          onFit={modelInfo && at ? () => setFitModel((n) => n + 1) : undefined}
        />
      )}
      <div className="location-fields">
        <Field label="Place name (optional)" htmlFor="location-label">
          <TextInput id="location-label" value={label} onChange={(e) => setLabel(e.target.value)} maxLength={200} placeholder="100 Harris St, Pyrmont" />
        </Field>
        <p className="location-at" aria-live="polite">
          {at ? formatLatLon(at) : 'No pin yet'}
          {start && start.source !== 'manual' && <span className="info-sub">{SOURCE_LABEL[start.source]}: a pin you set wins over it.</span>}
        </p>
      </div>
      {addressSearch && <p className="location-credit">Address search by OpenStreetMap Nominatim.</p>}
    </Dialog>
  )
}

/** Whether a file has a 3D copy the map can stand on its pin. */
function useModelCopy(node: DriveNode): { isModel: boolean; drawable: boolean; direct: boolean; tooLarge: string | null } {
  const isModelFile = node.kind === 'file' && fileKind(node.kind, node.mime, node.name) === 'model'
  const q = useDerivatives(isModelFile ? { nodeId: node.id, versionId: node.current_version?.id } : null)
  const copy = q.data?.items?.find((i) => i.kind === 'model')?.size
  // A .glb opens as it is: the worker keeps no copy of it.
  const direct = !copy && isModelFile && /\.glb$/i.test(node.name)
  const size = copy ?? (direct ? node.size : node.geo?.model_size)
  if (!size) return { isModel: false, drawable: false, direct: false, tooLarge: null }
  const triangles = Number(q.data?.metadata?.triangles)
  const plan = viewerPlan(size, Number.isFinite(triangles) && triangles > 0 ? triangles : null, viewerBudget())
  return plan.mode === 'too_large' ? { isModel: true, drawable: false, direct, tooLarge: plan.reason } : { isModel: true, drawable: true, direct, tooLarge: null }
}

function ModelPlacement(p: {
  heading: number
  onHeading: (v: number) => void
  scale: number
  onScale: (v: number) => void
  height: number
  onHeight: (v: number) => void
  anchor: 'center' | 'origin'
  onAnchor: (v: 'center' | 'origin') => void
  status: string
  onFit?: () => void
}) {
  const unit = unitOf(p.scale)
  const turn = (by: number) => p.onHeading(normHeading(p.heading + by))
  const num = (v: string, fallback: number) => {
    const n = Number(v)
    return v.trim() !== '' && Number.isFinite(n) ? n : fallback
  }
  return (
    <fieldset className="model-placement">
      <legend>Place the model</legend>
      <div className="model-heading">
        <label htmlFor="model-heading">Facing</label>
        <input
          type="range"
          min={0}
          max={359.9}
          step={0.1}
          value={p.heading}
          onChange={(e) => p.onHeading(normHeading(Number(e.target.value)))}
          aria-label="Facing, degrees clockwise from north"
        />
        <span className="model-number">
          <TextInput id="model-heading" type="number" inputMode="decimal" step={0.1} value={p.heading} onChange={(e) => p.onHeading(normHeading(num(e.target.value, 0)))} />
          <span>°</span>
        </span>
        <span className="model-turns">
          <IconButton icon="rotate-ccw" label="Turn 15° anticlockwise" size={14} onClick={() => turn(-15)} />
          <Button size="s" variant="ghost" onClick={() => turn(-1)} aria-label="Turn 1° anticlockwise">−1°</Button>
          <Button size="s" variant="ghost" onClick={() => turn(1)} aria-label="Turn 1° clockwise">+1°</Button>
          <IconButton icon="rotate-cw" label="Turn 15° clockwise" size={14} onClick={() => turn(15)} />
        </span>
      </div>
      <div className="model-fields">
        <Field label="Its numbers are in" htmlFor="model-units">
          <Select id="model-units" value={unit} onChange={(e) => p.onScale(MODEL_UNITS.find((u) => u.id === e.target.value)?.scale ?? p.scale)}>
            {MODEL_UNITS.map((u) => (
              <option key={u.id} value={u.id}>
                {u.label}
              </option>
            ))}
            {unit === 'custom' && <option value="custom">Scaled ×{p.scale}</option>}
          </Select>
        </Field>
        <Field label="Scale" htmlFor="model-scale">
          <TextInput
            id="model-scale"
            type="number"
            inputMode="decimal"
            min={0.0001}
            max={1000}
            step="any"
            value={p.scale}
            onChange={(e) => {
              const v = num(e.target.value, p.scale)
              if (v > 0 && v <= 1000) p.onScale(v)
            }}
          />
        </Field>
        <Field label="Height above ground (m)" htmlFor="model-height">
          <TextInput id="model-height" type="number" inputMode="decimal" step="any" value={p.height} onChange={(e) => p.onHeight(num(e.target.value, 0))} />
        </Field>
        <Field label="The pin is" htmlFor="model-anchor">
          <Select id="model-anchor" value={p.anchor} onChange={(e) => p.onAnchor(e.target.value as 'center' | 'origin')}>
            <option value="center">The middle of its base</option>
            <option value="origin">Its own origin (0, 0, 0)</option>
          </Select>
        </Field>
      </div>
      <p className="model-status" aria-live="polite">
        <span>{p.status}</span>
        {p.onFit && (
          <Button size="s" variant="ghost" icon="maximize" onClick={p.onFit}>
            Frame the model
          </Button>
        )}
      </p>
    </fieldset>
  )
}
