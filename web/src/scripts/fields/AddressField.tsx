import { Component, Suspense, useState, type KeyboardEvent, type ReactNode } from 'react'
import { useQueryClient } from '@tanstack/react-query'
import { errorMessage } from '../../api/client'
import { keys } from '../../api/queries'
import { scriptsApi, type GeocodeMatch } from '../../api/scripts'
import type { Config } from '../../api/types'
import { Icon } from '../../components/Icon'
import { Button, Select, Spinner, TextInput } from '../../components/ui'
import { lazyPage } from '../../lib/build'
import { formatLatLon, parseLocation, type LatLon } from '../../lib/geo'
import type { AddressDraft } from '../runFlow'
import { FieldGroup } from './pickers'
import type { FieldProps } from './types'

// The address field (spec S-20): a search box that searches when you press
// Enter (never as you type: Nominatim's rules), the app's own map with a pin
// you can drag, and the address's parts to check or correct. Without the map
// or the address search it is still a plain address form: coordinates or a
// map link pasted into the search box place the pin.

const GeoMap = lazyPage(() => import('../../components/GeoMap'))

class MapBoundary extends Component<{ children: ReactNode; fallback: ReactNode }, { failed: boolean }> {
  override state = { failed: false }
  static getDerivedStateFromError() {
    return { failed: true }
  }
  override render() {
    return this.state.failed ? this.props.fallback : this.props.children
  }
}

const PARTS: { key: 'line1' | 'line2' | 'locality' | 'region' | 'postcode'; label: string; wide?: boolean; auto: string; needed?: boolean }[] = [
  { key: 'line1', label: 'Street address', wide: true, auto: 'address-line1', needed: true },
  { key: 'line2', label: 'Unit, floor or building (optional)', wide: true, auto: 'address-line2' },
  { key: 'locality', label: 'Suburb or town', auto: 'address-level2', needed: true },
  { key: 'region', label: 'State or region', auto: 'address-level1' },
  { key: 'postcode', label: 'Postcode', auto: 'postal-code' },
]

// ISO 3166-1 alpha-2, for the country list when the script names none: the
// browser's own names (Intl.DisplayNames) label them, sorted by name.
const ISO_COUNTRIES =
  'AD AE AF AG AI AL AM AO AQ AR AS AT AU AW AX AZ BA BB BD BE BF BG BH BI BJ BL BM BN BO BQ BR BS BT BV BW BY BZ CA CC CD CF CG CH CI CK CL CM CN CO CR CU CV CW CX CY CZ DE DJ DK DM DO DZ EC EE EG EH ER ES ET FI FJ FK FM FO FR GA GB GD GE GF GG GH GI GL GM GN GP GQ GR GS GT GU GW GY HK HM HN HR HT HU ID IE IL IM IN IO IQ IR IS IT JE JM JO JP KE KG KH KI KM KN KP KR KW KY KZ LA LB LC LI LK LR LS LT LU LV LY MA MC MD ME MF MG MH MK ML MM MN MO MP MQ MR MS MT MU MV MW MX MY MZ NA NC NE NF NG NI NL NO NP NR NU NZ OM PA PE PF PG PH PK PL PM PN PR PS PT PW PY QA RE RO RS RU RW SA SB SC SD SE SG SH SI SJ SK SL SM SN SO SR SS ST SV SX SY SZ TC TD TF TG TH TJ TK TL TM TN TO TR TT TV TW TZ UA UG UM US UY UZ VA VC VE VG VI VN VU WF WS YE YT ZA ZM ZW'.split(' ')

/** Which parts of an address the step's error is about, so only those are marked. */
export function missingParts(a: AddressDraft, error: string | null): Set<string> {
  const out = new Set<string>()
  if (!error) return out
  if (!a.line1?.trim()) out.add('line1')
  if (!a.locality?.trim()) out.add('locality')
  if (!a.country || !/^[A-Z]{2}$/.test(a.country)) out.add('country')
  if (typeof a.lat !== 'number' || typeof a.lon !== 'number') out.add('pin')
  if (out.size > 0) return out
  // Every part is there but the script still refuses: the words say which part
  // ("add the postcode"); a country outside its list is the country.
  if (/post ?code|zip/i.test(error)) out.add('postcode')
  if (/\b(region|state)\b/i.test(error)) out.add('region')
  if (/\b(street|line1)\b/i.test(error)) out.add('line1')
  if (/\b(suburb|town|city|locality)\b/i.test(error)) out.add('locality')
  if (out.size === 0 && /country|must be in/i.test(error)) out.add('country')
  return out
}

export function AddressField({ field, value, onChange, error, id, autoFocus }: FieldProps<AddressDraft | null>) {
  const qc = useQueryClient()
  const cfg = qc.getQueryData<Config>(keys.config)
  const canSearch = cfg?.map?.address_search ?? false
  const canMap = !!cfg?.map
  const a: AddressDraft = value ?? {}
  const [query, setQuery] = useState('')
  const [finding, setFinding] = useState(false)
  const [findNote, setFindNote] = useState<string | null>(null)
  const [results, setResults] = useState<GeocodeMatch[] | null>(null)
  const [focus, setFocus] = useState<{ at: LatLon; bbox?: [number, number, number, number] } | null>(null)
  const pin: LatLon | null = typeof a.lat === 'number' && typeof a.lon === 'number' ? { lat: a.lat, lon: a.lon } : null

  const set = (patch: Partial<AddressDraft>) => onChange({ ...a, ...patch })

  const choose = (r: GeocodeMatch) => {
    setResults(null)
    setFindNote(null)
    const d = r.address ?? {}
    onChange({
      ...a,
      label: r.label,
      // Without the parts (an older server), the first piece of the label is the street.
      line1: d.line1 ?? r.label.split(',')[0]?.trim() ?? '',
      locality: d.locality ?? a.locality ?? '',
      region: d.region ?? a.region,
      postcode: d.postcode ?? a.postcode,
      country: d.country ? d.country.toUpperCase() : a.country,
      lat: r.lat,
      lon: r.lon,
      pin_source: 'geocoder:nominatim',
    })
    setFocus({ at: { lat: r.lat, lon: r.lon }, bbox: r.bbox })
  }

  const find = async () => {
    setFindNote(null)
    setResults(null)
    const q = query.trim()
    if (!q) return
    const p = parseLocation(q)
    if (p) {
      set({ lat: p.lat, lon: p.lon, pin_source: 'manual' })
      setFocus({ at: p })
      return
    }
    if (!canSearch) return setFindNote('Address search isn’t available here: type the address below, and paste coordinates or a map link to place the pin.')
    setFinding(true)
    try {
      const found = await scriptsApi.geocode(q)
      if (found.length === 0) setFindNote('No match. Try a fuller address, or click the map to place the pin.')
      else if (found.length === 1) choose(found[0]!)
      else setResults(found)
    } catch (e) {
      setFindNote(`The address search didn’t answer (${errorMessage(e)}). Type the address below instead.`)
    } finally {
      setFinding(false)
    }
  }

  // Escape with the matches open closes the matches, not the whole dialog
  // (and with it every answer given so far).
  const closeResults = (e: KeyboardEvent) => {
    if (e.key !== 'Escape' || !results) return
    e.preventDefault()
    e.stopPropagation()
    setResults(null)
    document.getElementById(`${id}-search`)?.focus()
  }

  const countries = field.countries?.length ? field.countries : ISO_COUNTRIES
  const hint = field.help ?? (canSearch ? 'Search, then check the pin and the address.' : 'Type the address; paste coordinates or a map link to place the pin.')
  const missing = missingParts(a, error)

  return (
    <FieldGroup label={field.label} help={hint} error={error} className={`sv-address ${missing.has('pin') ? 'is-pin-missing' : ''}`}>
      <div className="location-find sv-address-find">
        <TextInput
          id={`${id}-search`}
          value={query}
          onChange={(e) => setQuery(e.target.value)}
          onKeyDown={(e) => {
            closeResults(e)
            // Enter searches here; it never moves the wizard on.
            if (e.key === 'Enter' && !e.nativeEvent.isComposing) {
              e.preventDefault()
              void find()
            }
          }}
          placeholder={canSearch ? 'Street and town, then Enter' : 'Coordinates (-33.87, 151.20) or a map link'}
          aria-label={canSearch ? `Search for ${field.label}` : `Coordinates or map link for ${field.label}`}
          maxLength={300}
          data-autofocus={autoFocus || undefined}
        />
        <Button icon="search" onClick={() => void find()} disabled={!query.trim() || finding} busy={finding}>
          {canSearch ? 'Search' : 'Place pin'}
        </Button>
      </div>
      {findNote && (
        <p className="field-hint sv-address-note" role="status">
          {findNote}
        </p>
      )}
      {results && (
        <ul className="location-results" aria-label="Matching addresses" onKeyDown={closeResults}>
          {results.map((r, i) => (
            <li key={i}>
              <button type="button" onClick={() => choose(r)}>
                <Icon name="place" size={15} />
                <span>{r.label}</span>
              </button>
            </li>
          ))}
        </ul>
      )}
      {canMap && (
        <MapBoundary fallback={<p className="field-hint sv-map-off">The map couldn’t load. Type the address below; coordinates pasted above place the pin.</p>}>
          <Suspense
            fallback={
              <div className="geo-map geo-map-loading sv-address-map">
                <Spinner label="Loading map" />
              </div>
            }
          >
            <GeoMap
              mode="pick"
              className="sv-address-map"
              label={`Map for ${field.label}: click or drag the pin to place it`}
              value={pin}
              focus={focus}
              onChange={(p) => set({ lat: p.lat, lon: p.lon, pin_source: 'manual' })}
            />
          </Suspense>
        </MapBoundary>
      )}
      <p className="sv-pin" aria-live="polite">
        <Icon name="place" size={14} />
        {pin ? (
          <span>
            Pin at {formatLatLon(pin)}
            {a.pin_source === 'manual' ? ', placed by hand' : a.pin_source ? ', from the address search' : ''}.
          </span>
        ) : (
          <span className="muted">No pin yet.</span>
        )}
      </p>
      <div className="sv-address-parts">
        {PARTS.map((p) => (
          <label key={p.key} className={`sv-part ${p.wide ? 'is-wide' : ''} ${missing.has(p.key) ? 'is-missing' : ''}`}>
            <span className="sv-part-label">{p.label}</span>
            <TextInput
              value={a[p.key] ?? ''}
              onChange={(e) => set({ [p.key]: e.target.value })}
              maxLength={200}
              autoComplete={p.auto}
              aria-invalid={missing.has(p.key) || undefined}
              aria-required={p.needed || undefined}
            />
          </label>
        ))}
        <label className={`sv-part ${missing.has('country') ? 'is-missing' : ''}`}>
          <span className="sv-part-label">Country</span>
          <Select value={a.country ?? ''} onChange={(e) => set({ country: e.target.value })} autoComplete="country" aria-invalid={missing.has('country') || undefined}>
            <option value="">Choose…</option>
            {sortedCountries(countries).map(([c, name]) => (
              <option key={c} value={c}>
                {name}
              </option>
            ))}
          </Select>
        </label>
      </div>
    </FieldGroup>
  )
}

function countryName(code: string): string {
  try {
    const names = new Intl.DisplayNames(undefined, { type: 'region' })
    return names.of(code) ?? code
  } catch {
    return code
  }
}

function sortedCountries(codes: string[]): [string, string][] {
  return codes.map((c) => [c, countryName(c)] as [string, string]).sort((x, y) => x[1].localeCompare(y[1]))
}
