import { describe, expect, it, vi } from 'vitest'
import { ensureFolders, folderPaths, fromFileInput, walkEntries, type EntryLike } from './dnd'

function file(name: string): EntryLike {
  return {
    isFile: true,
    isDirectory: false,
    name,
    file: (ok: (f: File) => void) => ok(new File(['x'], name)),
  } as EntryLike
}

function dir(name: string, children: EntryLike[], batch = 2): EntryLike {
  return {
    isFile: false,
    isDirectory: true,
    name,
    createReader() {
      let i = 0
      return {
        readEntries(ok: (e: EntryLike[]) => void) {
          // Return in batches to exercise the read-until-empty loop.
          const out = children.slice(i, i + batch)
          i += batch
          ok(out)
        },
      }
    },
  } as EntryLike
}

describe('walkEntries', () => {
  it('walks nested folders in batches, records paths, skips junk, keeps empty folders', async () => {
    const tree = [
      file('top.pdf'),
      dir('Site', [file('a.jpg'), file('.DS_Store'), file('b.jpg'), dir('North', [file('c.jpg')]), dir('Empty', [])]),
    ]
    const r = await walkEntries(tree)
    expect(r.files.map((f) => [...f.dirs, f.file.name].join('/'))).toEqual(['top.pdf', 'Site/a.jpg', 'Site/b.jpg', 'Site/North/c.jpg'])
    expect(r.emptyDirs).toEqual([['Site', 'Empty']])
  })
})

describe('fromFileInput', () => {
  it('uses webkitRelativePath for folder pickers', () => {
    const f = new File(['x'], 'c.jpg')
    Object.defineProperty(f, 'webkitRelativePath', { value: 'Site/North/c.jpg' })
    expect(fromFileInput([f])[0]!.dirs).toEqual(['Site', 'North'])
  })
})

describe('folderPaths', () => {
  it('lists every ancestor once, parents first', () => {
    const f = (dirs: string[]) => ({ file: new File([], 'x'), dirs })
    expect(folderPaths([f(['A', 'B', 'C']), f(['A', 'D']), f([])], [['E']])).toEqual([['A'], ['E'], ['A', 'B'], ['A', 'D'], ['A', 'B', 'C']])
  })
})

describe('ensureFolders', () => {
  it('creates in order, reuses existing folders on conflict, renames when a file holds the name', async () => {
    const conflict = new Error('409')
    let n = 0
    const deps = {
      create: vi.fn(async (_p: string, name: string) => {
        if (name === 'Existing' || name === 'Clash') throw conflict
        return { id: `new-${++n}` }
      }),
      findFolder: vi.fn(async (_p: string, name: string) => (name === 'Existing' ? 'existing-id' : null)),
      createRenamed: vi.fn(async () => ({ id: 'renamed-id' })),
      isConflict: (e: unknown) => e === conflict,
    }
    const ids = await ensureFolders('root', [['Existing'], ['Clash'], ['Existing', 'Inner']], deps)
    expect(ids.get('Existing')).toBe('existing-id')
    expect(ids.get('Clash')).toBe('renamed-id')
    expect(ids.get('Existing/Inner')).toBe('new-1')
    expect(deps.create).toHaveBeenLastCalledWith('existing-id', 'Inner')
  })
})
