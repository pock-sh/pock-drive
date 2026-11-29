import { describe, expect, it } from 'vitest'
import {
  actorName,
  cappedRole,
  describeEvent,
  endOfDayIso,
  fileKind,
  kindLabel,
  formatBytes,
  formatDuration,
  formatRelative,
  formatTimeRange,
  initials,
  locatorFragment,
  locatorLabel,
  mediaMatch,
  previewKind,
  splitName,
  validateName,
  citeLabel,
  relevanceLevel,
} from './format'

describe('formatBytes', () => {
  it('formats across units', () => {
    expect(formatBytes(0)).toBe('0 B')
    expect(formatBytes(1023)).toBe('1023 B')
    expect(formatBytes(1024)).toBe('1 KB')
    expect(formatBytes(1536)).toBe('1.5 KB')
    expect(formatBytes(16 * 1024 * 1024)).toBe('16 MB')
    expect(formatBytes(123.4 * 1024 * 1024)).toBe('123 MB')
    expect(formatBytes(2.25 * 1024 ** 3)).toBe('2.3 GB')
    expect(formatBytes(5 * 1024 ** 4)).toBe('5 TB')
  })
  it('handles junk', () => {
    expect(formatBytes(-1)).toBe('—')
    expect(formatBytes(null)).toBe('—')
    expect(formatBytes(Number.NaN)).toBe('—')
  })
})

describe('formatRelative', () => {
  const now = new Date('2026-10-26T12:00:00')
  const ago = (ms: number) => new Date(now.getTime() - ms).toISOString()
  it('covers recent ranges', () => {
    expect(formatRelative(ago(10_000), now)).toBe('just now')
    expect(formatRelative(ago(5 * 60_000), now)).toBe('5 min ago')
    expect(formatRelative(ago(3 * 3_600_000), now)).toBe('3 h ago')
    expect(formatRelative(new Date('2026-10-25T09:00:00').toISOString(), now)).toBe('Yesterday')
  })
  it('uses dates for older items', () => {
    expect(formatRelative(new Date('2026-03-12T09:00:00').toISOString(), now)).toMatch(/12 Mar/)
    expect(formatRelative(new Date('2024-03-12T09:00:00').toISOString(), now)).toMatch(/2024/)
  })
  it('describes future expiries', () => {
    expect(formatRelative(new Date(now.getTime() + 3 * 86_400_000).toISOString(), now)).toBe('in 3 days')
    expect(formatRelative(new Date(now.getTime() + 2 * 60_000).toISOString(), now)).toBe('in 2 min')
  })
  it('says “just now” for a past event a server clock a little ahead puts in the future', () => {
    const ahead = (ms: number) => new Date(now.getTime() + ms).toISOString()
    expect(formatRelative(ahead(60_000), now, { past: true })).toBe('just now')
    expect(formatRelative(ahead(4 * 60_000), now, { past: true })).toBe('just now')
    // Further out it isn't clock drift: it says so rather than hide it.
    expect(formatRelative(ahead(10 * 60_000), now, { past: true })).toBe('in 10 min')
    expect(formatRelative(ago(5 * 60_000), now, { past: true })).toBe('5 min ago')
  })
  it('handles missing values', () => {
    expect(formatRelative(null, now)).toBe('—')
    expect(formatRelative('garbage', now)).toBe('—')
  })
})

describe('names and kinds', () => {
  it('splits names on the last dot, keeping dotfiles whole', () => {
    expect(splitName('Plans v2.final.pdf')).toEqual(['Plans v2.final', '.pdf'])
    expect(splitName('.env')).toEqual(['.env', ''])
    expect(splitName('README')).toEqual(['README', ''])
    expect(splitName('trailing.')).toEqual(['trailing.', ''])
  })
  it('detects kinds by extension, then mime', () => {
    expect(fileKind('folder', '', 'x')).toBe('folder')
    expect(fileKind('file', 'application/octet-stream', 'tower.usdz')).toBe('model')
    expect(fileKind('file', 'application/octet-stream', 'L03.dwg')).toBe('cad')
    expect(fileKind('file', 'image/png', 'noext')).toBe('image')
    expect(fileKind('file', 'application/pdf', 'x')).toBe('pdf')
    expect(fileKind('file', '', 'weird')).toBe('file')
  })
  it('only previews what browsers render', () => {
    expect(previewKind('file', 'image/vnd.adobe.photoshop', 'a.psd')).toBeNull()
    expect(previewKind('file', 'image/jpeg', 'a.jpg')).toBe('image')
    expect(previewKind('file', 'text/markdown', 'notes.md')).toBe('text')
    expect(previewKind('file', 'video/mp4', 'walk.mp4')).toBe('video')
    expect(previewKind('folder', '', 'x')).toBeNull()
  })
  it('validates names', () => {
    expect(validateName('  ')).toMatch(/Enter/)
    expect(validateName('a/b')).toMatch(/\//)
    expect(validateName('..')).toMatch(/reserved/)
    expect(validateName('Plans')).toBeNull()
  })
  it('initials', () => {
    expect(initials('Ada Lovelace')).toBe('AL')
    expect(initials('Harrison')).toBe('HA')
    expect(initials('')).toBe('?')
    expect(initials('Harrison (admin)')).toBe('HA')
    expect(initials('Casey Contractor (guest)')).toBe('CC')
  })
})

describe('roles', () => {
  it('caps guests at editor', () => {
    expect(cappedRole('manager', 'guest')).toBe('editor')
    expect(cappedRole('viewer', 'guest')).toBe('viewer')
    expect(cappedRole('manager', 'member')).toBe('manager')
  })
})

describe('locators', () => {
  it('labels common locators', () => {
    expect(locatorLabel({ page: 3 })).toBe('Page 3')
    expect(locatorLabel({ seconds: 83 })).toBe('At 1:23')
    expect(locatorLabel({ slide: 4 })).toBe('Slide 4')
    expect(locatorLabel({ sheet: 'Costs' })).toBe('Sheet Costs')
    expect(locatorLabel(null)).toBeNull()
    expect(locatorLabel({})).toBeNull()
    // Extractor bookkeeping is no label (search used to show "char 0").
    expect(locatorLabel({ char: 0 })).toBeNull()
    expect(locatorLabel({ paragraph: 4 })).toBeNull()
    expect(locatorLabel({ filename: true })).toBeNull()
  })
  it('cites search passages the way a reader would', () => {
    expect(citeLabel({ page: 12 })).toBe('p. 12')
    expect(citeLabel({ page: 12, char: 1800 })).toBe('p. 12')
    expect(citeLabel({ slide: 4, char: 0 })).toBe('Slide 4')
    expect(citeLabel({ seconds: 83 })).toBe('1:23')
    expect(citeLabel({ start: 3725.4 })).toBe('1:02:05')
    expect(citeLabel({ sheet: 'Costs', row: 41 })).toBe('Sheet Costs, row 41')
    expect(citeLabel({ sheet: 'Costs', row: 1 })).toBe('Sheet Costs')
    expect(citeLabel({ char: 0 })).toBeNull()
    expect(citeLabel({ paragraph: 7 })).toBeNull()
    expect(citeLabel(null)).toBeNull()
  })
  it('shows a matched video shot or sound window by its time, not its text', () => {
    expect(mediaMatch({ modality: 'video', locator: { start: 42, end: 47.96, frames: 3, frame: 42 } })).toEqual({
      kind: 'video',
      label: 'Scene 0:42–0:48',
      at: '0:42',
      frame: 42,
      fragment: 't=42',
    })
    expect(mediaMatch({ modality: 'audio', locator: { start: 60, end: 90 } })).toEqual({
      kind: 'audio',
      label: 'Sound 1:00–1:30',
      at: '1:00',
      frame: null,
      fragment: 't=60',
    })
    // A shot without a still, and one with no times at all.
    expect(mediaMatch({ modality: 'video', locator: { start: 3725.4, end: 3731 } })).toMatchObject({ label: 'Scene 1:02:05–1:02:11', frame: null })
    expect(mediaMatch({ modality: 'video', locator: null })).toMatchObject({ label: 'Scene', at: '', fragment: '' })
    // Text (transcripts too) keeps its excerpt and chip.
    expect(mediaMatch({ modality: 'text', locator: { start: 12, end: 20, transcript: true } })).toBeNull()
    expect(mediaMatch({ locator: { page: 3 } })).toBeNull()
  })
  it('formats time ranges', () => {
    expect(formatTimeRange(42, 48)).toBe('0:42–0:48')
    expect(formatTimeRange(42, 42.4)).toBe('0:42–0:43')
    expect(formatTimeRange(42, 42)).toBe('0:42')
    expect(formatTimeRange(42)).toBe('0:42')
    expect(formatTimeRange(42, null)).toBe('0:42')
  })
  it('words relevance in bands', () => {
    expect(relevanceLevel(0.92)).toEqual({ level: 'strong', label: 'Strong match' })
    expect(relevanceLevel(0.7)?.level).toBe('strong')
    expect(relevanceLevel(0.45)?.level).toBe('good')
    expect(relevanceLevel(0.2)?.level).toBe('weak')
    expect(relevanceLevel(0)).toBeNull()
    expect(relevanceLevel(undefined)).toBeNull()
  })
  it('builds deep-link fragments', () => {
    expect(locatorFragment({ page: 3 })).toBe('page=3')
    expect(locatorFragment({ seconds: 83.6 })).toBe('t=83')
    expect(locatorFragment(null)).toBe('')
  })
  it('formats durations', () => {
    expect(formatDuration(5)).toBe('0:05')
    expect(formatDuration(3725)).toBe('1:02:05')
  })
})

describe('describeEvent', () => {
  it('reads common data keys and falls back to the type', () => {
    expect(describeEvent({ type: 'node.renamed', data: { from: 'a', to: 'b' }, node_name: 'b' })).toBe('renamed “a” to “b”')
    // A re-point names only targets the viewer can open (the server leaves the others' names out).
    expect(describeEvent({ type: 'shortcut.retargeted', data: { from_target_id: 'a', from_name: 'v1', to_target_id: 'b', to_name: 'v2' }, node_name: 'current' })).toBe(
      'pointed this shortcut at “v2” instead of “v1”',
    )
    expect(describeEvent({ type: 'shortcut.retargeted', data: { from_target_id: 'a', from_name: 'v1', to_target_id: 'b' }, node_name: 'current' })).toBe(
      'pointed this shortcut at an item you can’t open instead of “v1”',
    )
    expect(describeEvent({ type: 'shortcut.retargeted', data: { from_target_id: null, to_target_id: 'b' }, node_name: 'current' })).toBe('pointed this shortcut at an item you can’t open')
    expect(describeEvent({ type: 'access.granted', data: { principal_name: 'Ada', role: 'editor' }, node_name: 'X' }, { withNode: true })).toBe(
      'gave Ada editor access to X',
    )
    expect(describeEvent({ type: 'file.created', data: {}, node_name: 'Plans.pdf' }, { withNode: true })).toBe('uploaded Plans.pdf')
    expect(describeEvent({ type: 'mystery.thing', data: {}, node_name: null })).toBe('mystery thing')
  })

  it('names service accounts', () => {
    expect(actorName({ actor: { kind: 'service', id: 's', name: 'Render farm' } })).toBe('Render farm (service)')
    expect(describeEvent({ type: 'token.created', data: { name: 'prod', service_name: 'Render farm' }, node_name: null })).toBe('created API token “prod” for Render farm')
    expect(describeEvent({ type: 'service.updated', data: { name: 'Render farm', disabled: true }, node_name: null })).toBe('turned off service account Render farm')
    expect(describeEvent({ type: 'service.updated', data: { guard_exempt: true }, node_name: null })).toBe('updated service account')
  })
})

describe('endOfDayIso', () => {
  it('converts a date input to an end-of-day timestamp', () => {
    const iso = endOfDayIso('2026-11-01')!
    expect(new Date(iso).getHours()).toBe(23)
    expect(endOfDayIso('')).toBeUndefined()
  })
})

describe('kindLabel', () => {
  it('names formats whose kind undersells them', () => {
    expect(kindLabel('file', 'application/octet-stream', 'Booth.rfa')).toBe('Revit family')
    expect(kindLabel('file', '', 'Tower.RVT')).toBe('Revit project')
    expect(kindLabel('file', '', 'plan.dwg')).toBe('Drawing')
    expect(kindLabel('folder', '', 'models.usdz')).toBe('Folder')
  })
})
