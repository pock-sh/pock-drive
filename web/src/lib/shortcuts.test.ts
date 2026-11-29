import { describe, expect, it } from 'vitest'
import type { DriveNode } from '../api/types'
import { capabilities, isBroken, openAction, resolveNode, shownKind } from './shortcuts'

function node(id: string, over: Partial<DriveNode> = {}): DriveNode {
  return {
    id,
    parent_id: 'p',
    kind: 'file',
    name: id,
    size: 10,
    mime: 'application/pdf',
    restricted: false,
    created_at: '',
    updated_at: '',
    created_by: null,
    current_version: null,
    role: 'editor',
    can: { read: true, upload: true, write: true, delete: true, share: true, manage: true },
    uri: '',
    thumbnail: false,
    indexed: 'none',
    trashed_at: null,
    ...over,
  }
}

const file = node('f')
const folder = node('d', { kind: 'folder', mime: '' })
const toFile = node('s1', { kind: 'shortcut', target: file, target_id: 'f' })
const toFolder = node('s2', { kind: 'shortcut', target: folder, target_id: 'd' })
const broken = node('s3', { kind: 'shortcut', target: null, target_id: null })

describe('resolving shortcuts', () => {
  it('resolves to the target; plain nodes to themselves; broken to null', () => {
    expect(resolveNode(toFile)).toBe(file)
    expect(resolveNode(file)).toBe(file)
    expect(resolveNode(broken)).toBeNull()
    expect(isBroken(broken)).toBe(true)
    expect(isBroken(toFile)).toBe(false)
    expect(isBroken(file)).toBe(false)
    expect([toFile, toFolder, broken, folder].map(shownKind)).toEqual(['file', 'folder', null, 'folder'])
  })
})

describe('openAction', () => {
  it('a folder shortcut goes into the original folder', () => {
    expect(openAction(toFolder)).toEqual({ kind: 'folder', to: '/f/d' })
    expect(openAction(node('s', { kind: 'shortcut', target: node('root', { kind: 'folder' }) }), 'root')).toEqual({ kind: 'folder', to: '/' })
  })
  it('a file shortcut previews under the shortcut’s id (the row stays selected)', () => {
    expect(openAction(toFile)).toEqual({ kind: 'preview', id: 's1' })
    expect(openAction(file)).toEqual({ kind: 'preview', id: 'f' })
  })
  it('a broken shortcut opens nothing', () => {
    expect(openAction(broken)).toEqual({ kind: 'broken' })
  })
})

describe('capabilities', () => {
  it('shortcuts lose sharing, links, pins, covers, restriction and versions', () => {
    for (const sc of [toFile, toFolder]) {
      const c = capabilities(sc)
      expect(c).toMatchObject({ share: false, copyLink: false, pin: false, cover: false, versions: false, restrict: false })
    }
  })
  it('but rename, move and trash act on the shortcut itself (its own can)', () => {
    expect(capabilities(toFile)).toMatchObject({ rename: true, move: true, trash: true, open: true, download: true, showOriginal: true, shortcut: true })
    const locked = node('s4', { kind: 'shortcut', target: file, can: { ...file.can, write: false, delete: false } })
    expect(capabilities(locked)).toMatchObject({ rename: false, move: false, trash: false, download: true })
  })
  it('download follows the target’s read access', () => {
    const unreadable = node('s5', { kind: 'shortcut', target: node('x', { can: { ...file.can, read: false } }) })
    expect(capabilities(unreadable).download).toBe(false)
  })
  it('a broken shortcut can only be renamed, moved or deleted', () => {
    expect(capabilities(broken)).toMatchObject({ open: false, download: false, showOriginal: false, shortcut: false, trash: true })
  })
  it('plain nodes: covers only for writable folders, versions only for files', () => {
    expect(capabilities(folder).cover).toBe(true)
    expect(capabilities(node('ro', { kind: 'folder', can: { ...file.can, write: false } })).cover).toBe(false)
    expect(capabilities(file)).toMatchObject({ cover: false, versions: true, share: true, pin: true, showOriginal: false })
  })
})

