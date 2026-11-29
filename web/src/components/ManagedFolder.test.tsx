import { describe, expect, it, vi } from 'vitest'
import { fireEvent, render, screen } from '@testing-library/react'
import type { ManagedRefusal } from '../api/client'
import type { DriveNode, ManagedTree } from '../api/types'
import { ManagedFolderAsk, ManagedFolderBanner, ManagedFolderMark } from './ManagedFolder'

const by = { kind: 'service' as const, name: 'Library service', owner: { id: 's', name: 'Library service' }, since: '2026-11-24T00:00:00Z', yours: false }
const tree = (over: Partial<ManagedTree> = {}): ManagedTree => ({
  folder: { id: 'm', name: 'Materials' },
  root: true,
  managed_by: by,
  message: 'Drop new materials in Avengers Tower/ingest instead.',
  yours: false,
  can_force: false,
  ...over,
})
const folder = (t: ManagedTree) => ({ id: 'm', name: 'Materials', kind: 'folder', managed_tree: t }) as unknown as DriveNode

describe('ManagedFolder', () => {
  it('names the mark and the note for screen readers', () => {
    render(<ManagedFolderMark tree={tree()} />)
    expect(screen.getByRole('img', { name: 'Structure managed by Library service' })).toBeTruthy()
  })

  it('says who manages the folder, its note, and what the reader can still do', () => {
    render(<ManagedFolderBanner folder={folder(tree())} />)
    const note = screen.getByRole('note', { name: 'Managed by Library service' })
    expect(note.textContent).toContain('This folder is managed by the service “Library service”.')
    expect(note.textContent).toContain('Drop new materials in Avengers Tower/ingest instead.')
    expect(note.textContent).toContain('save new versions of files you can edit')
  })

  it('tells a folder’s manager they can override, and the service that it is theirs', () => {
    const { rerender } = render(<ManagedFolderBanner folder={folder(tree({ can_force: true, root: false }))} />)
    expect(screen.getByRole('note').textContent).toContain('“Materials” is managed by')
    expect(screen.getByRole('note').textContent).toContain('you can override after confirming')
    rerender(<ManagedFolderBanner folder={folder(tree({ yours: true }))} />)
    expect(screen.getByRole('note').textContent).toContain('Your service manages this structure.')
  })

  it('asks before overriding, and answers', () => {
    const onAnswer = vi.fn()
    const refusal: ManagedRefusal = { message: 'm', managedBy: by, item: 'Board.pdf', action: 'added here', tree: tree({ can_force: true, root: false }), method: 'POST' }
    render(<ManagedFolderAsk refusal={refusal} tree={refusal.tree!} onAnswer={onAnswer} />)
    expect(screen.getByRole('dialog').textContent).toContain('“Board.pdf” can’t be added here by hand')
    fireEvent.click(screen.getByRole('button', { name: 'Override and continue' }))
    expect(onAnswer).toHaveBeenCalledWith(true)
  })
})
