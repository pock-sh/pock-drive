import { describe, expect, it } from 'vitest'
import type { DriveNode, ManagedTree } from '../api/types'
import { dropRefusal } from './dnd'
import { judgeDrop, judgeShortcutDrop } from './dragmove'
import { describeEvent } from './format'
import { treeGuarded, treeLocked, treeRefusal, treeSummary } from './managedTree'

const by = { kind: 'service' as const, name: 'Library service', owner: { id: 's', name: 'Library service' }, since: '2026-11-24T00:00:00Z', yours: false }
const tree = (over: Partial<ManagedTree> = {}): ManagedTree => ({
  folder: { id: 'm', name: 'Materials' },
  root: false,
  managed_by: by,
  message: 'Drop new materials in Avengers Tower/ingest instead.',
  yours: false,
  can_force: false,
  ...over,
})
const can = { read: true, upload: true, write: true, delete: true, share: false, manage: false }
const node = (id: string, over: Partial<DriveNode> = {}) => ({ id, name: id, kind: 'folder', parent_id: 'p', can, ...over }) as unknown as DriveNode

describe('managed folders', () => {
  it('locks only callers who are neither the service nor able to override', () => {
    expect(treeLocked(node('a'))).toBe(false)
    expect(treeLocked(node('a', { managed_tree: tree() }))).toBe(true)
    expect(treeLocked(node('a', { managed_tree: tree({ can_force: true }) }))).toBe(false)
    expect(treeGuarded(node('a', { managed_tree: tree({ can_force: true }) }))).toBe(true)
    expect(treeLocked(node('a', { managed_tree: tree({ yours: true }) }))).toBe(false)
    expect(treeGuarded(node('a', { managed_tree: tree({ yours: true }) }))).toBe(false)
  })

  it('says who, where and the service’s note, without naming a folder the caller can’t open', () => {
    expect(treeSummary(tree())).toBe(
      '“Materials” is managed by the service “Library service”: only it adds, renames, moves or removes items there. Drop new materials in Avengers Tower/ingest instead.',
    )
    expect(treeSummary(tree({ root: true }))).toMatch(/^This folder is managed by .* items here\./)
    expect(treeSummary(tree({ folder: undefined, message: undefined }))).toBe(
      'A folder above this one is managed by the service “Library service”: only it adds, renames, moves or removes items there.',
    )
    expect(treeRefusal(node('a', { managed_tree: tree({ can_force: true }) }))).toBeNull()
  })

  it('refuses file drops and moves into, out of and within a locked tree', () => {
    const locked = node('in', { managed_tree: tree() })
    expect(dropRefusal(locked)).toContain('Library service')
    expect(dropRefusal(node('plain'))).toBeNull()
    // Out of (or within) it.
    expect(judgeDrop([locked], { id: 't', name: 'Elsewhere', can })).toMatchObject({ ok: false, reason: expect.stringContaining('Library service') })
    // Into it, and shortcuts into it.
    const target = { id: 'in', name: 'in', can, refusal: treeRefusal(locked) }
    expect(judgeDrop([node('x')], target)).toMatchObject({ ok: false, reason: expect.stringContaining('only it adds') })
    expect(judgeShortcutDrop([node('x')], target)).toMatchObject({ ok: false })
    // Someone who can override: the server asks.
    expect(judgeDrop([node('x')], { id: 'in', name: 'in', can, refusal: treeRefusal(node('in', { managed_tree: tree({ can_force: true }) })) })).toMatchObject({ ok: true })
  })

  it('describes the activity', () => {
    expect(describeEvent({ type: 'folder.managed', data: { name: 'Materials' }, node_name: 'Materials' }, { withNode: true })).toBe('started managing the structure of Materials')
    expect(describeEvent({ type: 'folder.managed', data: { updated: true }, node_name: null })).toBe('changed the note on this folder')
    expect(describeEvent({ type: 'folder.unmanaged', data: { managed_by: { name: 'Library service' } }, node_name: null })).toBe('stopped Library service managing this folder')
  })
})
