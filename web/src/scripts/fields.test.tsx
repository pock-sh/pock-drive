import { afterEach, describe, expect, it, vi } from 'vitest'
import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { useState, type ReactNode } from 'react'
import { MemoryRouter } from 'react-router'
import { keys } from '../api/queries'
import { scriptsApi, type ScriptField } from '../api/scripts'
import type { Config } from '../api/types'
import { ScriptFieldInput } from './fields'
import { missingParts } from './fields/AddressField'
import { fieldHint, planGroups, refusalOf, toWire, wireValue, type UiValue } from './runFlow'
import { ApiError } from '../api/client'

vi.mock('../components/GeoMap', () => ({
  default: ({ onChange }: { onChange: (p: { lat: number; lon: number }) => void }) => (
    <button type="button" onClick={() => onChange({ lat: -33.87, lon: 151.2 })}>
      drop pin
    </button>
  ),
}))

afterEach(() => vi.restoreAllMocks())

const NOW = new Date('2026-11-24T10:00:00Z')
const f = (type: ScriptField['type'], extra: Partial<ScriptField> = {}): ScriptField => ({ name: 'x', type, label: 'X', ...extra })

describe('each field’s hints (the server has the last word)', () => {
  it('text and textarea: required, length, pattern', () => {
    expect(fieldHint(f('text', { required: true }), '', NOW)).toBe('This is needed.')
    expect(fieldHint(f('text', { required: true }), '   ', NOW)).toBe('This is needed.')
    expect(fieldHint(f('text', { max_length: 3 }), 'abcd', NOW)).toBe('Use at most 3 characters.')
    expect(fieldHint(f('text', { pattern: '[a-z]+' }), 'abc1', NOW)).toBe('This isn’t in the form asked for.')
    expect(fieldHint(f('text', { pattern: '[a-z]+' }), 'abc', NOW)).toBeNull()
    expect(fieldHint(f('textarea'), 'x'.repeat(2001), NOW)).toBe('Use at most 2000 characters.')
    expect(fieldHint(f('text'), '', NOW)).toBeNull()
  })
  it('number: a number, whole, in range', () => {
    expect(fieldHint(f('number'), 'abc', NOW)).toBe('Enter a number.')
    expect(fieldHint(f('number', { integer: true }), '2.5', NOW)).toBe('Enter a whole number.')
    expect(fieldHint(f('number', { min: 1, max: 120 }), '0', NOW)).toBe('Enter 1 or more.')
    expect(fieldHint(f('number', { min: 1, max: 120 }), '121', NOW)).toBe('Enter 120 or less.')
    expect(fieldHint(f('number', { min: 1, max: 120 }), '40', NOW)).toBeNull()
  })
  it('select: one of the options', () => {
    expect(fieldHint(f('select', { options: [{ value: 'a', label: 'A' }] }), 'b', NOW)).toBe('Choose one of the options.')
    expect(fieldHint(f('select', { options: [{ value: 'a', label: 'A' }, { value: 'b', label: 'B' }] }), 'b', NOW)).toBeNull()
  })
  it('checkbox: never a hint', () => {
    expect(fieldHint(f('checkbox', { required: true }), false, NOW)).toBeNull()
  })
  it('date: today and today+N in UTC', () => {
    expect(fieldHint(f('date', { min: 'today', max: 'today+90' }), '2026-11-23', NOW)).toMatch(/or later/)
    expect(fieldHint(f('date', { min: 'today', max: 'today+90' }), '2027-02-23', NOW)).toMatch(/or earlier/)
    expect(fieldHint(f('date', { min: 'today', max: 'today+90' }), '2027-02-22', NOW)).toBeNull()
    expect(fieldHint(f('date'), 'soon', NOW)).toBe('Enter a date.')
  })
  it('people: required and how many', () => {
    expect(fieldHint(f('people', { required: true }), [], NOW)).toBe('Choose someone.')
    expect(fieldHint(f('people', { max: 1 }), [{ id: 'a', name: 'A' }, { id: 'b', name: 'B' }], NOW)).toBe('Choose at most one person.')
    expect(fieldHint(f('people', { max: 5 }), [{ id: 'a', name: 'A' }], NOW)).toBeNull()
  })
  it('folder: required', () => {
    expect(fieldHint(f('folder', { required: true }), null, NOW)).toBe('Choose a folder.')
    expect(fieldHint(f('folder', { required: true }), { id: 'f', name: 'F' }, NOW)).toBeNull()
  })
  it('tags: how many and the prefix on a dot or colon boundary', () => {
    expect(fieldHint(f('tags', { max: 1 }), ['a', 'b'], NOW)).toBe('Use at most 1 tags.')
    expect(fieldHint(f('tags', { prefix: 'doc.kind' }), ['doc.kinds'], NOW)).toBe('Tags here start with doc.kind.')
    expect(fieldHint(f('tags', { prefix: 'doc.kind' }), ['doc.kind:drawing', 'doc.kind.sub'], NOW)).toBeNull()
  })
  it('address: street, town, country and a pin', () => {
    const ok = { line1: '1 Harbour St', locality: 'Sydney', country: 'AU', lat: -33.8, lon: 151.2 }
    expect(fieldHint(f('address', { required: true }), null, NOW)).toBe('Enter an address.')
    expect(fieldHint(f('address'), { ...ok, locality: '' }, NOW)).toMatch(/suburb or town/)
    expect(fieldHint(f('address'), { ...ok, country: 'Australia' }, NOW)).toBe('Choose the country.')
    expect(fieldHint(f('address', { countries: ['NZ'] }), ok, NOW)).toBe('This address must be in NZ.')
    expect(fieldHint(f('address'), { ...ok, lat: null }, NOW)).toMatch(/Place the pin/)
    expect(fieldHint(f('address'), ok, NOW)).toBeNull()
  })
})

describe('what goes on the wire', () => {
  it('converts each type and drops the values of steps that do not apply', () => {
    const steps = [
      { title: 'A', fields: [f('select', { name: 'kind', options: [{ value: 'tower', label: 'Tower' }, { value: 'house', label: 'House' }] }), f('people', { name: 'team', max: 3 }), f('folder', { name: 'where' })] },
      { title: 'B', when: { field: 'kind', is: 'tower' }, fields: [f('number', { name: 'floors' }), f('checkbox', { name: 'lift' })] },
    ]
    const values = { kind: 'house', team: [{ id: 'u1', name: 'Ada' }], where: { id: 'f1', name: 'Inbox' }, floors: '40', lift: true }
    expect(toWire(steps, values)).toEqual({ kind: 'house', team: ['u1'], where: 'f1' })
    expect(toWire(steps, { ...values, kind: 'tower' })).toEqual({ kind: 'tower', team: ['u1'], where: 'f1', floors: 40, lift: true })
  })
  it('sends the address in the spec’s shape, with a label', () => {
    const v = wireValue(f('address'), { line1: '1 Harbour St ', locality: 'Sydney', country: 'AU', lat: -33.8, lon: 151.2, pin_source: 'manual' })
    expect(v).toEqual({ label: '1 Harbour St, Sydney', line1: '1 Harbour St', locality: 'Sydney', country: 'AU', lat: -33.8, lon: 151.2, pin_source: 'manual' })
  })
})

describe('the preview’s groups and refusals', () => {
  it('groups by what each item does and flags moves and trash', () => {
    const groups = planGroups({
      sentence: '',
      counts: {},
      items: [
        { seq: 2, op: 'drive.nodes.trash', summary: 'Move “Old” to the trash', target: null, result: null },
        { seq: 1, op: 'drive.nodes.move', summary: 'Move “a.pdf” into plan:9', target: null, result: null },
        { seq: 3, op: 'drive.folders.create', summary: 'Create folder “Inbox”', target: { id: 'plan:9', name: 'Inbox', path: '/x' }, result: 'plan:9' },
      ],
    })
    expect(groups.map((g) => [g.title, g.tone])).toEqual([
      ['Moves', 'warn'],
      ['To the trash', 'warn'],
      ['Folders', undefined],
    ])
    expect(groups[0]!.items[0]!.text).toBe('Move “a.pdf” into “Inbox”')
  })
  it('words each refusal the spec lists', () => {
    expect(refusalOf(new ApiError(429, 'busy', 'x')).kind).toBe('busy')
    expect(refusalOf(new ApiError(409, 'conflict', 'x')).kind).toBe('in_flight')
    expect(refusalOf(new ApiError(503, 'scripts_off', 'x')).kind).toBe('off')
    expect(refusalOf(new ApiError(403, 'forbidden', 'x')).retry).toBe(false)
  })
})

function Harness({ field, start }: { field: ScriptField; start?: UiValue }) {
  const [v, setV] = useState<UiValue>(start ?? null)
  return (
    <>
      <ScriptFieldInput field={field} value={v} onChange={setV} error={null} id="f" ctx={{ nodeId: 'projects', nodeName: 'Projects' }} />
      <output data-testid="value">{JSON.stringify(v)}</output>
    </>
  )
}

function wrap(children: ReactNode, config?: Partial<Config>) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  if (config) qc.setQueryData(keys.config, config)
  return render(
    <QueryClientProvider client={qc}>
      <MemoryRouter>{children}</MemoryRouter>
    </QueryClientProvider>,
  )
}

const value = () => JSON.parse(screen.getByTestId('value').textContent || 'null')

describe('the address field', () => {
  const address = f('address', { name: 'site', label: 'Site address', required: true })
  const map = { map: { style: 's', style_dark: 'd', address_search: true } }

  it('searches on Enter only, never as you type, and fills the parts from the match', async () => {
    const geocode = vi.spyOn(scriptsApi, 'geocode').mockResolvedValue([
      { label: '1 Harbour St, Sydney NSW 2000, Australia', lat: -33.86, lon: 151.2, address: { line1: '1 Harbour St', locality: 'Sydney', region: 'NSW', postcode: '2000', country: 'au' } },
    ])
    wrap(<Harness field={address} />, map)
    const box = screen.getByLabelText('Search for Site address')
    fireEvent.change(box, { target: { value: '1 Harbour St' } })
    expect(geocode).not.toHaveBeenCalled()
    fireEvent.keyDown(box, { key: 'Enter' })
    await waitFor(() => expect(geocode).toHaveBeenCalledWith('1 Harbour St'))
    await waitFor(() => expect(value()).toMatchObject({ line1: '1 Harbour St', locality: 'Sydney', region: 'NSW', postcode: '2000', country: 'AU', lat: -33.86, lon: 151.2, pin_source: 'geocoder:nominatim' }))
    expect(await screen.findByTestId('value')).toBeTruthy()
  })

  it('closes the list of matches on Escape without letting the dialog close', async () => {
    vi.spyOn(scriptsApi, 'geocode').mockResolvedValue([
      { label: '1 Stark Plaza, Testville', lat: 1, lon: 2 },
      { label: '1 Stark Plaza, Otherville', lat: 3, lon: 4 },
    ])
    wrap(<Harness field={address} />, map)
    const box = screen.getByLabelText('Search for Site address')
    fireEvent.change(box, { target: { value: '1 Stark Plaza' } })
    fireEvent.keyDown(box, { key: 'Enter' })
    await screen.findByRole('list', { name: 'Matching addresses' })
    // fireEvent returns false when a handler called preventDefault: the dialog never sees its cancel.
    expect(fireEvent.keyDown(box, { key: 'Escape' })).toBe(false)
    expect(screen.queryByRole('list', { name: 'Matching addresses' })).toBeNull()
    // With nothing open, Escape is the dialog's again.
    expect(fireEvent.keyDown(box, { key: 'Escape' })).toBe(true)
  })

  it('marks only the parts that are missing, and offers every country by name', () => {
    expect([...missingParts({ line1: '', locality: 'Testville', country: 'AU', lat: 1, lon: 2 }, 'Enter the street.')]).toEqual(['line1'])
    expect([...missingParts({ line1: '1 Stark Plaza', locality: '', country: '', lat: null, lon: null }, 'x')].sort()).toEqual(['country', 'locality', 'pin'])
    // Every part there but still an error (a country outside the allowed list): the country is what's wrong.
    expect([...missingParts({ line1: '1 Stark Plaza', locality: 'Testville', country: 'US', lat: 1, lon: 2 }, 'This address must be in AU.')]).toEqual(['country'])
    expect(missingParts({ line1: '1 Stark Plaza', locality: 'Testville', country: 'AU', lat: 1, lon: 2 }, null).size).toBe(0)
    // A script's own refusal names the part ("add the postcode"): that part, not the country.
    expect([...missingParts({ line1: '1 Stark Plaza', locality: 'Testville', country: 'AU', lat: 1, lon: 2 }, 'Add the postcode.')]).toEqual(['postcode'])
    expect(missingParts({ line1: '1 Stark Plaza', locality: 'Testville', country: 'AU', lat: 1, lon: 2 }, 'Something else.').size).toBe(0)
    wrap(<Harness field={address} />, {})
    const country = screen.getByLabelText('Country') as HTMLSelectElement
    expect(country.tagName).toBe('SELECT')
    expect(country.value).toBe('')
    expect([...country.options].some((o) => o.value === 'AU' && /Australia/.test(o.textContent ?? ''))).toBe(true)
  })

  it('a pin placed on the map is manual', async () => {
    wrap(<Harness field={address} />, map)
    fireEvent.click(await screen.findByRole('button', { name: 'drop pin' }))
    expect(value()).toMatchObject({ lat: -33.87, lon: 151.2, pin_source: 'manual' })
  })

  it('without a map or address search it is a plain address form, and coordinates place the pin', () => {
    const geocode = vi.spyOn(scriptsApi, 'geocode')
    wrap(<Harness field={address} />, {})
    expect(screen.queryByRole('button', { name: 'drop pin' })).toBeNull()
    const box = screen.getByLabelText('Coordinates or map link for Site address')
    fireEvent.change(box, { target: { value: '-33.8688, 151.1956' } })
    fireEvent.keyDown(box, { key: 'Enter' })
    expect(geocode).not.toHaveBeenCalled()
    expect(value()).toMatchObject({ lat: -33.8688, lon: 151.1956, pin_source: 'manual' })
    fireEvent.change(screen.getByLabelText('Street address'), { target: { value: '9 Pier Rd' } })
    expect(value()).toMatchObject({ line1: '9 Pier Rd' })
  })
})

describe('the other fields render the app’s controls', () => {
  it('select offers the options with their labels', () => {
    wrap(<Harness field={f('select', { label: 'Link works for', options: [{ value: '7', label: 'a week' }, { value: '14', label: 'two weeks' }] })} start="14" />)
    const sel = screen.getByLabelText('Link works for') as HTMLSelectElement
    expect(sel.value).toBe('14')
    expect([...sel.options].map((o) => o.textContent)).toContain('a week')
  })
  it('checkbox is a labelled checkbox', () => {
    wrap(<Harness field={f('checkbox', { label: 'Seed the manifest' })} start={false} />)
    fireEvent.click(screen.getByLabelText('Seed the manifest'))
    expect(value()).toBe(true)
  })
  it('date limits the calendar to the allowed range', () => {
    wrap(<Harness field={f('date', { label: 'Needed by', min: '2026-12-01', max: '2027-01-01' })} />)
    const d = screen.getByLabelText('Needed by') as HTMLInputElement
    expect(d.type).toBe('date')
    expect(d.min).toBe('2026-12-01')
  })
  it('people searches the drive’s people and keeps the chosen ones as chips', async () => {
    const { api } = await import('../api/client')
    vi.spyOn(api, 'principals').mockResolvedValue({ users: [{ id: 'u2', name: 'Bruce Banner', email: 'bruce@example.com', base_role: 'member' }], groups: [] } as never)
    wrap(<Harness field={f('people', { label: 'Team', max: 3 })} start={[]} />)
    const box = screen.getByRole('combobox')
    fireEvent.focus(box)
    fireEvent.change(box, { target: { value: 'bru' } })
    fireEvent.click(await screen.findByText('Bruce Banner'))
    expect(value()).toEqual([{ id: 'u2', name: 'Bruce Banner' }])
    expect(screen.getByRole('button', { name: 'Remove Bruce Banner' })).toBeTruthy()
  })
  it('tags lists the chosen tags with a remove button each', () => {
    wrap(<Harness field={f('tags', { label: 'Kinds', prefix: 'doc.kind' })} start={['doc.kind:drawing']} />)
    expect(screen.getByText('doc.kind:drawing')).toBeTruthy()
    fireEvent.click(screen.getByRole('button', { name: 'Remove tag doc.kind:drawing' }))
    expect(value()).toEqual([])
  })
  it('folder starts empty and offers the picker', () => {
    wrap(<Harness field={f('folder', { label: 'Where' })} />)
    expect(screen.getByText('No folder chosen.')).toBeTruthy()
    expect(screen.getByRole('button', { name: 'Choose…' })).toBeTruthy()
  })
})
