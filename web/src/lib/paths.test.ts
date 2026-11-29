import { describe, expect, it } from 'vitest'
import type { PathSegment } from '../api/types'
import {
  childUrl,
  driveCrumbs,
  driveFolderUrl,
  driveParentUrl,
  driveUrl,
  editText,
  joinChild,
  locationTarget,
  parentPath,
  parsePathInput,
} from './paths'

const ok = (raw: string) => {
  const r = parsePathInput(raw)
  if (!r.ok) throw new Error(`expected ${raw} to parse: ${r.error}`)
  return r.target
}
const err = (raw: string) => {
  const r = parsePathInput(raw)
  if (r.ok) throw new Error(`expected ${raw} to be refused`)
  return r.error
}

describe('parsePathInput', () => {
  it('takes a drive path literally', () => {
    expect(ok('/Projects/435 Bourke')).toEqual({ segments: ['Projects', '435 Bourke'] })
    expect(ok('  Projects/x/ ')).toEqual({ segments: ['Projects', 'x'] })
    expect(ok('/')).toEqual({ segments: [] })
    // A name may hold "%": a typed drive path isn't decoded.
    expect(ok('/Budget 100%/Q1%20draft')).toEqual({ segments: ['Budget 100%', 'Q1%20draft'] })
  })

  it('decodes the drive’s own /drive/ URLs', () => {
    expect(ok('/drive/Projects/435%20Bourke')).toEqual({ segments: ['Projects', '435 Bourke'] })
    expect(ok('/drive')).toEqual({ segments: [] })
    expect(ok('/drive/')).toEqual({ segments: [] })
    expect(ok('/drive/100%25%20done')).toEqual({ segments: ['100% done'] })
    // A malformed escape stays as typed rather than failing.
    expect(ok('/drive/50%off')).toEqual({ segments: ['50%off'] })
    // Spaces typed into a /drive/ URL are fine too.
    expect(ok('/drive/Projects/435 Bourke')).toEqual({ segments: ['Projects', '435 Bourke'] })
  })

  it('uses the path of a pasted link to this app', () => {
    expect(ok('https://drive.pock.test/drive/Projects/435%20Bourke?preview=1')).toEqual({ segments: ['Projects', '435 Bourke'] })
  })

  it('reads paths in the mounted drive (Finder, Windows, UNC)', () => {
    expect(ok('/Volumes/dav/Projects/435 Bourke/plan.pdf')).toEqual({ segments: ['Projects', '435 Bourke', 'plan.pdf'] })
    expect(ok('/Volumes/dav-1/Projects')).toEqual({ segments: ['Projects'] })
    expect(ok('/Volumes/dav')).toEqual({ segments: [] })
    expect(ok('W:\\Projects\\435 Bourke')).toEqual({ segments: ['Projects', '435 Bourke'] })
    expect(ok('W:')).toEqual({ segments: [] })
    expect(ok('\\\\drive.pock.example@SSL\\dav\\Projects')).toEqual({ segments: ['Projects'] })
    expect(ok('\\\\drive.pock.example@SSL\\DavWWWRoot\\dav\\Projects')).toEqual({ segments: ['Projects'] })
    expect(err('/Volumes/dav/Projects/../x')).toMatch(/“\.” and “\.\.”/)
    // Another volume is just a drive path.
    expect(ok('/Volumes/Other/x')).toEqual({ segments: ['Volumes', 'Other', 'x'] })
  })

  it('refuses empty input, traversal, backslashes and other schemes', () => {
    expect(err('   ')).toMatch(/Type a path/)
    expect(err('/Projects/../secret')).toMatch(/“\.” and “\.\.”/)
    expect(err('/drive/%2E%2E/x')).toMatch(/“\.” and “\.\.”/)
    expect(err('/Projects\\x')).toMatch(/not \\/)
    expect(err('ftp://host/x')).toMatch(/drive path/)
    expect(err('omniverse://host.example.com/Projects/x.usd')).toMatch(/drive path/)
  })
})

describe('URLs', () => {
  it('encodes each segment', () => {
    expect(driveUrl([])).toBe('/')
    expect(driveUrl(['Projects', '435 Bourke'])).toBe('/drive/Projects/435%20Bourke')
    expect(driveUrl(['100% & more', 'a#b?c'])).toBe('/drive/100%25%20%26%20more/a%23b%3Fc')
  })

  it('a file’s URL is its folder’s plus its name', () => {
    expect(childUrl('/', 'plan.pdf')).toBe('/drive/plan.pdf')
    expect(childUrl('/drive/Projects/435%20Bourke', 'a b#1.pdf')).toBe('/drive/Projects/435%20Bourke/a%20b%231.pdf')
  })

  it('round-trips through the location', () => {
    const names = ['Projects', '435 Bourke', 'Ünïcödé', '50%']
    expect(locationTarget(driveUrl(names))).toEqual({ segments: names })
    expect(locationTarget('/')).toEqual({ segments: [] })
    expect(locationTarget('/shared')).toBeNull()
    expect(locationTarget('/f/123')).toBeNull()
  })

  it('shows the editable text for a place', () => {
    expect(editText({ segments: ['Projects', '435 Bourke'] })).toBe('/Projects/435 Bourke')
    expect(editText({ segments: [] })).toBe('/')
  })

  it('joins and splits paths', () => {
    expect(parentPath('/a/b/c')).toBe('/a/b')
    expect(parentPath('/a')).toBe('/')
    expect(parentPath('/')).toBe('/')
    expect(joinChild('/', 'x y')).toBe('/x y')
    expect(joinChild('/a/', 'b')).toBe('/a/b')
  })
})

describe('breadcrumbs', () => {
  const root: PathSegment = { id: 'root', name: 'Drive' }
  const projects: PathSegment = { id: 'p', name: 'Projects' }

  it('the root is just Drive', () => {
    expect(driveCrumbs([], null, 'root')).toEqual([{ key: 'drive', label: 'Drive', href: '/', driveId: 'root', current: true }])
    expect(driveCrumbs([], { id: 'root', name: 'Drive' }, 'root')).toHaveLength(1)
  })

  it('every segment links to its path and is a drop target', () => {
    const c = driveCrumbs([root, projects], { id: 'b', name: '435 Bourke' }, 'root')
    expect(c.map((x) => x.label)).toEqual(['Drive', 'Projects', '435 Bourke'])
    expect(c.map((x) => x.href)).toEqual(['/', '/drive/Projects', '/drive/Projects/435%20Bourke'])
    expect(c.map((x) => x.driveId)).toEqual(['root', 'p', 'b'])
    expect(c.map((x) => !!x.current)).toEqual([false, false, true])
  })

  it('past a hidden folder, links fall back to permalinks', () => {
    const c = driveCrumbs([root, { id: null, name: '…' }, { id: 's', name: 'Shared bit' }], { id: 'f', name: 'Here' }, 'root')
    expect(c.map((x) => x.href)).toEqual(['/', undefined, '/f/s', '/f/f'])
    expect(c[1]!.driveId).toBeUndefined()
  })

  it('an unreadable root still shows as Drive', () => {
    const c = driveCrumbs([{ id: null, name: '…' }, projects], { id: 'b', name: 'B' }, 'root')
    expect(c.map((x) => x.label)).toEqual(['Drive', 'Projects', 'B'])
    expect(c[2]!.href).toBe('/drive/Projects/B')
  })

  it('a folder’s canonical URL, and its parent’s', () => {
    expect(driveFolderUrl([root, projects], { id: 'b', name: '435 Bourke', parent_id: 'p' }, 'root')).toBe('/drive/Projects/435%20Bourke')
    expect(driveFolderUrl([], { id: 'root', name: 'Drive', parent_id: null }, 'root')).toBe('/')
    expect(driveFolderUrl([root, { id: null, name: '…' }], { id: 'x', name: 'X', parent_id: 'h' }, 'root')).toBeNull()
    expect(driveParentUrl([root, projects], 'root')).toBe('/drive/Projects')
    expect(driveParentUrl([root], 'root')).toBe('/')
  })
})
