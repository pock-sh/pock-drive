import { afterEach, describe, expect, it, vi } from 'vitest'
import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import type { ReactNode } from 'react'
import { MemoryRouter } from 'react-router'
import { scriptsApi, type Script, type ScriptVersionDetail } from '../../api/scripts'
import { fixtures } from '../../scripts/__fixtures__'
import { ScriptsTab } from './ScriptsTab'

const version: ScriptVersionDetail = {
  ...fixtures.version(),
  binder_problems: [],
  id: 'v1',
  script_id: 's1',
  path: 'scripts/tower.lua',
  sha256: 'a'.repeat(64),
  bundle_id: 'b1',
  bundle_sha256: 'b'.repeat(64),
  tag: 'v0.1.0',
  commit: null,
  version: '0.1.0',
  state: 'fetched',
  title: 'Avengers Tower floors',
  fetched_at: '2026-11-20T00:00:00Z',
  source: 'return drive.script { api = 1 }',
  declaration: {
    api: 1,
    title: 'Avengers Tower floors',
    rights: [{ right: 'drive.create', scope: 'binding' }],
    actions: { add_floor: { label: 'Add floor', placement: ['toolbar'], where: 'anchor', who: { see: { min_role: 'editor' }, run: { min_role: 'editor' } } } },
  },
  problems: [],
  rights: [{ right: 'drive.create', scope: 'binding', sentence: 'Create folders in the folder it is attached to' }],
  risk: { level: 'low', reason: 'reads and creates folders inside the folder it is attached to' },
  // The server's sentences (scriptdecl.WhoSentence), deliberately unlike
  // anything the page could work out from the declaration's rule.
  actions: [{ action: 'add_floor', label: 'Add floor', run: 'Server says: who can run this.', see: 'Server says: who can see this.' }],
  change: { added_rights: [], removed_rights: [], unchanged_rights: [], added_actions: ['add_floor'], removed_actions: [], who_changed: [], added_operations: [], first_version: true },
  code_unchanged: false,
  granted: [],
}

const script: Script = {
  id: 's1',
  source: 'avengers-tower-scripts',
  path: 'scripts/tower.lua',
  principal: { id: 'p1', name: 'Script avengers-tower-scripts/scripts/tower.lua' },
  approved_version: null,
  versions: [version],
  pending: 1,
  bindings: [],
  created_at: '2026-11-20T00:00:00Z',
}

function wrap(children: ReactNode) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  return render(
    <QueryClientProvider client={qc}>
      <MemoryRouter>{children}</MemoryRouter>
    </QueryClientProvider>,
  )
}

afterEach(() => vi.restoreAllMocks())

describe('ScriptsTab', () => {
  it('shows a new version’s rights in words and approves the exact version reviewed', async () => {
    vi.spyOn(scriptsApi, 'list').mockResolvedValue({ items: [script] })
    vi.spyOn(scriptsApi, 'state').mockResolvedValue({ stopped: false })
    vi.spyOn(scriptsApi, 'runs').mockResolvedValue({ items: [] })
    // The review's baseline goes back with the approval (external review 2026-11, D).
    vi.spyOn(scriptsApi, 'version').mockResolvedValue({ ...version, baseline: 'base-1' })
    const approve = vi.spyOn(scriptsApi, 'approve').mockResolvedValue({ ...version, state: 'approved' })
    wrap(<ScriptsTab />)
    expect(await screen.findByText('Create folders in the folder it is attached to')).toBeTruthy()
    // Who may run each action: the server's words, not the page's own.
    const actions = screen.getByText('Add floor').closest('li')!
    expect(actions.textContent).toContain('Server says: who can run this.')
    expect(actions.textContent).toContain('Server says: who can see this.')
    expect(actions.textContent).not.toMatch(/editors and above/)
    fireEvent.click(screen.getByRole('button', { name: 'Approve these rights' }))
    await waitFor(() => expect(approve).toHaveBeenCalledWith('v1', 'a'.repeat(64), '', 'base-1'))
    // Nothing can be attached before a version is approved.
    expect((screen.getByRole('button', { name: 'Attach to a folder' }) as HTMLButtonElement).disabled).toBe(true)
  })

  it('stops every script only with a reason', async () => {
    vi.spyOn(scriptsApi, 'list').mockResolvedValue({ items: [] })
    vi.spyOn(scriptsApi, 'state').mockResolvedValue({ stopped: false })
    const set = vi.spyOn(scriptsApi, 'setState').mockResolvedValue({ stopped: true, reason: 'drill' })
    wrap(<ScriptsTab />)
    // The switch asks in a dialog; its button stays off until there is a reason.
    fireEvent.click(await screen.findByRole('button', { name: 'Stop all scripts' }))
    const dialog = await screen.findByRole('dialog', { name: 'Stop every script?' })
    const confirm = within(dialog).getByRole('button', { name: 'Stop all scripts' }) as HTMLButtonElement
    expect(confirm.disabled).toBe(true)
    fireEvent.change(within(dialog).getByRole('textbox', { name: 'Reason to stop scripts' }), { target: { value: 'drill' } })
    fireEvent.click(confirm)
    await waitFor(() => expect(set).toHaveBeenCalledWith(true, 'drill'))
  })
})
