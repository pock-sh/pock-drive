import { describe, expect, it } from 'vitest'
import type { DriveNode, SavedSearch } from '../api/types'
import {
  describeSaved,
  draftFromSearch,
  folderOfPath,
  indexInfo,
  matchStrength,
  linkLocator,
  openFileQuery,
  parsePage,
  passageHref,
  searchUrlFor,
  suggestName,
  waitsForProcessing,
} from './discover'
import { NO_FILTERS, filtersFromParams } from './search'

function file(patch: Partial<DriveNode> = {}): DriveNode {
  return {
    id: 'f1',
    parent_id: 'p',
    kind: 'file',
    name: 'Spec.pdf',
    size: 10,
    mime: 'application/pdf',
    restricted: false,
    created_at: '',
    updated_at: '',
    created_by: null,
    current_version: null,
    role: 'viewer',
    can: { read: true, upload: false, write: false, delete: false, share: false, manage: false },
    uri: '',
    thumbnail: false,
    indexed: 'none',
    trashed_at: null,
    ...patch,
  }
}

function saved(patch: Partial<SavedSearch> = {}): SavedSearch {
  return {
    id: 's1',
    name: 'Drawings',
    q: '',
    type: [],
    modified_within_days: null,
    owner: null,
    folder: null,
    pinned: false,
    mine: true,
    created_by: { id: 'u', name: 'Ada' },
    created_at: '',
    updated_at: '',
    ...patch,
  }
}

describe('indexInfo', () => {
  it('says how many passages an indexed file holds, and what an indexed image is found by', () => {
    expect(indexInfo(file({ index_state: 'indexed', index_passages: 14 }))?.label).toBe('Indexed for search · 14 passages')
    expect(indexInfo(file({ index_state: 'indexed', index_passages: 1 }))?.label).toBe('Indexed for search · 1 passage')
    expect(indexInfo(file({ index_state: 'indexed', mime: 'image/jpeg', index_passages: 0 }))?.label).toBe('Indexed for search · by what it shows')
    expect(indexInfo(file({ index_state: 'indexed' }))?.label).toBe('Indexed for search')
  })

  it('flags only what is still in progress or gave up, so healthy folders stay plain', () => {
    const flagged = (['pending', 'deferred', 'indexed', 'name_only', 'skipped', 'failed'] as const).filter((s) => indexInfo(file({ index_state: s }))!.flag)
    expect(flagged).toEqual(['pending', 'deferred', 'failed'])
    expect(indexInfo(file({ index_state: 'deferred' }))).toMatchObject({ label: 'Waiting to index', tone: 'warn' })
    expect(indexInfo(file({ index_state: 'failed' }))).toMatchObject({ label: 'Couldn’t index', tone: 'danger' })
    expect(indexInfo(file({ index_state: 'name_only' }))?.label).toBe('Searchable by name only')
  })

  it('says plainly when its uploader deferred or skipped processing, without a dot', () => {
    expect(indexInfo(file({ index_state: 'low_priority' }))).toMatchObject({ label: 'Processed when the drive is quiet', tone: 'quiet', flag: false })
    expect(indexInfo(file({ index_state: 'not_processed' }))).toMatchObject({ label: 'Not processed yet', tone: 'quiet', flag: false })
    expect(waitsForProcessing(file({ index_state: 'low_priority' }))).toBe(true)
    expect(waitsForProcessing(file({ index_state: 'not_processed' }))).toBe(true)
    expect(waitsForProcessing(file({ index_state: 'pending' }))).toBe(false)
    expect(waitsForProcessing(file({ kind: 'folder', index_state: 'not_processed' }))).toBe(false)
  })

  it('has nothing to say about folders and shortcuts', () => {
    expect(indexInfo(file({ kind: 'folder' }))).toBeNull()
    expect(indexInfo(file({ kind: 'shortcut' }))).toBeNull()
  })

  it('falls back to the coarse field from an older server', () => {
    expect(indexInfo(file({ indexed: 'pending' }))?.state).toBe('pending')
    expect(indexInfo(file({ indexed: 'semantic' }))?.state).toBe('indexed')
    expect(indexInfo(file({ indexed: 'none' }))?.state).toBe('skipped')
  })
})

describe('matchStrength and paths', () => {
  it('turns cosine into words, never the number', () => {
    expect(matchStrength(0.93)).toBe('Strong')
    expect(matchStrength(0.9)).toBe('Strong')
    expect(matchStrength(0.84)).toBe('Related')
  })

  it('keeps the folder part of a path', () => {
    expect(folderOfPath('/Drive/Projects/CBUS/Spec.pdf')).toBe('Drive / Projects / CBUS')
    expect(folderOfPath('/Drive/…/Spec.pdf')).toBe('Drive / …')
    expect(folderOfPath('/Spec.pdf')).toBe('')
  })
})

describe('saved searches from the search page', () => {
  const now = new Date(2026, 9, 26, 15, 0)

  it('keeps dates as "the last N days", counted from today, so the search stays live', () => {
    const f = filtersFromParams(new URLSearchParams('type=pdf,drawing&modified_after=2026-10-20&owner=me&folder=abc'))
    const d = draftFromSearch(' fire stairs ', f, now)
    expect(d.body).toEqual({ q: 'fire stairs', type: ['pdf', 'drawing'], modified_within_days: 7, owner: 'me', folder_id: 'abc' })
    expect(d.dropped).toEqual([])
    expect(draftFromSearch('', { ...NO_FILTERS, after: '2026-10-26' }, now).body.modified_within_days).toBe(1)
  })

  it('says when an end date can’t be kept', () => {
    const d = draftFromSearch('x', { ...NO_FILTERS, after: '2026-01-01', before: '2026-02-01' }, now)
    expect(d.dropped).toEqual(['the end date'])
    expect(d.body.modified_within_days).toBe(299)
  })

  it('suggests a name from the words, else the filters', () => {
    expect(suggestName('  glazing schedule ', NO_FILTERS)).toBe('glazing schedule')
    expect(suggestName('', { ...NO_FILTERS, types: ['pdf', 'drawing'] })).toBe('PDFs, Drawings (CAD)')
    expect(suggestName('', NO_FILTERS)).toBe('My search')
  })

  it('opens a saved search in the search page with the same filters', () => {
    const url = searchUrlFor(saved({ q: 'riser', type: ['drawing'], modified_within_days: 7, owner: 'me', folder: { id: 'abc', name: 'CBUS' } }), now)
    const back = filtersFromParams(new URLSearchParams(url.split('?')[1]))
    expect(url.startsWith('/search?q=riser')).toBe(true)
    expect(back).toEqual({ types: ['drawing'], after: '2026-10-20', before: null, owner: 'me', folder: 'abc' })
    // Round trip: saving that search again gives the same definition.
    expect(draftFromSearch('riser', back, now).body.modified_within_days).toBe(7)
  })

  it('describes what a saved search looks for', () => {
    expect(describeSaved(saved({ type: ['pdf'], modified_within_days: 7, owner: 'me', folder: { id: 'a', name: 'CBUS' } }))).toBe(
      'PDFs · Last 7 days · Created by me · in CBUS',
    )
    expect(describeSaved(saved({ q: 'riser', modified_within_days: 1 }))).toBe('“riser” · Today')
    expect(describeSaved(saved())).toBe('Everything')
  })

  it('keeps tag filters: saved, named, described and opened in search', () => {
    const tags = ['model.constructor:Vitra', '-status:draft', 'model.category.chair']
    expect(draftFromSearch('', NO_FILTERS, now, tags).body).toEqual({ q: '', tags })
    expect(suggestName('', NO_FILTERS, tags)).toBe('Vitra, not draft and 1 more')
    expect(describeSaved(saved({ tags: tags.slice(0, 2), folder: { id: 'a', name: 'CBUS' } }))).toBe('Tagged Vitra, not draft · in CBUS')
    const url = searchUrlFor(saved({ tags }), now)
    expect(new URLSearchParams(url.split('?')[1]).getAll('tag')).toEqual(tags)
  })
})

describe('links into a file at a page', () => {
  it('reads ?page= strictly', () => {
    expect(parsePage('12')).toBe(12)
    expect(parsePage('0')).toBeNull()
    expect(parsePage('-3')).toBeNull()
    expect(parsePage('3a')).toBeNull()
    expect(parsePage(null)).toBeNull()
  })

  it('reads a stable link’s locator: #page, #t, or the older ?page', () => {
    expect(linkLocator('', '#page=3')).toBe('page=3')
    expect(linkLocator('', '#t=83')).toBe('t=83')
    expect(linkLocator('', '#t=83.5')).toBe('t=83.5')
    expect(linkLocator('?page=12', '')).toBe('page=12')
    expect(linkLocator('?page=12', '#t=4')).toBe('t=4')
    expect(linkLocator('', '#page=0')).toBeNull()
    expect(linkLocator('', '#x=1')).toBeNull()
    expect(linkLocator('?page=abc', '#javascript:1')).toBeNull()
  })

  it('opens the preview, or selects the file and opens it at the locator', () => {
    expect(openFileQuery('f1', null)).toBe('?preview=f1')
    const p = new URLSearchParams(openFileQuery('f1', 'page=12').slice(1))
    expect(p.get('sel')).toBe('f1')
    expect(p.get('at')).toBe('page=12')
    expect(new URLSearchParams(openFileQuery('f1', 't=83').slice(1)).get('at')).toBe('t=83')
  })

  it('links a passage to its file at its page or moment', () => {
    expect(passageHref({ node_id: 'f1', page: 12 })).toBe('/n/f1#page=12')
    expect(passageHref({ node_id: 'f1', locator: { start: 83.4, end: 90, transcript: true } })).toBe('/n/f1#t=83')
    expect(passageHref({ node_id: 'f1' })).toBe('/n/f1')
  })
})
