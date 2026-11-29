import { afterEach, describe, expect, it, vi } from 'vitest'
import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { MemoryRouter } from 'react-router'
import { scriptsApi, type NodeAction } from '../api/scripts'
import type { DriveNode, Me } from '../api/types'
import type { MenuItem } from '../components/Menu'
import { SessionProvider, type Session } from '../lib/session'
import { fixtures } from './__fixtures__'
import { useScriptActions } from './ActionSlot'

// Placement (spec S-21): the toolbar, the new entries, the folder menu and a
// row's menu, each only where the script put the action; nothing when scripts
// are off or stopped.

afterEach(() => vi.restoreAllMocks())

const all = { read: true, upload: true, write: true, delete: true, share: true, manage: true }
const node = (id: string, name: string, extra: Partial<DriveNode> = {}) => ({ id, name, kind: 'folder', parent_id: 'root', can: all, ...extra }) as unknown as DriveNode
const projects = node('projects', 'Projects')
const tower = node('tower', 'Avengers Tower')
const script = { id: 's1', title: 'Projects', source: 'pock-projects', path: 'scripts/create_project.lua' }
// The server's own action (src/scripts/__fixtures__), placed and named per case.
const act = (action: string, label: string, placement: string[], extra: Partial<NodeAction> = {}): NodeAction => ({
  ...fixtures.nodeActions().actions[0]!,
  binding_id: 'b1',
  action,
  label,
  placement,
  script,
  preview: 'none',
  form: [],
  steps: null,
  ...extra,
})

function labels(items: MenuItem[]) {
  return items.map((i) => (i === 'separator' ? '—' : `${i.label}${i.shortcut ? ` [${i.shortcut}]` : ''}`)).join(' | ')
}

function Probe({ folder, menuNode }: { folder: DriveNode | null; menuNode?: DriveNode | null }) {
  const s = useScriptActions(folder, menuNode)
  return (
    <>
      <div role="toolbar" aria-label="Folder actions">
        {s.toolbar}
      </div>
      <p data-testid="new">{labels(s.newItems)}</p>
      <p data-testid="folder">{labels(s.folderItems)}</p>
      <p data-testid="row">{menuNode ? labels(s.rowItems(menuNode)) : ''}</p>
      {s.modal}
    </>
  )
}

function wrap(ui: React.ReactNode, scripts = true) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  const session = { me: { root_id: 'root', user: { id: 'u1', name: 'Ada' } } as unknown as Me, config: { scripts }, signOut: async () => {} } as unknown as Session
  return render(
    <QueryClientProvider client={qc}>
      <SessionProvider value={session}>
        <MemoryRouter>{ui}</MemoryRouter>
      </SessionProvider>
    </QueryClientProvider>,
  )
}

describe('script actions where people work', () => {
  it('puts each action where the script said, marked as from a script', async () => {
    vi.spyOn(scriptsApi, 'nodeActions').mockImplementation(async (id) =>
      id === 'projects'
        ? {
            actions: [
              act('create_project', 'Create project', ['new_menu', 'toolbar'], { icon: 'folder-plus' }),
              act('request_files', 'Request files', ['folder_menu']),
              act('handover', 'Hand over', ['item_menu']),
            ],
          }
        : { actions: [act('handover', 'Hand over', ['item_menu']), act('request_files', 'Request files', ['folder_menu'])] },
    )
    wrap(<Probe folder={projects} menuNode={tower} />)
    const btn = await screen.findByRole('button', { name: 'Create project' })
    expect(btn.getAttribute('title')).toBe('From the script “Projects”')
    expect(document.getElementById(btn.getAttribute('aria-describedby')!)!.textContent).toBe('From the script “Projects”')
    expect(screen.getByTestId('new').textContent).toBe('Create project [Script]')
    expect(screen.getByTestId('folder').textContent).toBe('— | Request files [Script]')
    // A row's menu: the row's own actions, item_menu only, asked about that row.
    await waitFor(() => expect(screen.getByTestId('row').textContent).toBe('— | Hand over [Script]'))
    expect(scriptsApi.nodeActions).toHaveBeenCalledWith('tower', expect.anything())
  })

  it('opens the run dialog from the toolbar', async () => {
    vi.spyOn(scriptsApi, 'nodeActions').mockResolvedValue({ actions: [act('create_project', 'Create project', ['toolbar'], { form: [{ name: 'name', type: 'text', label: 'Name' }] })] })
    wrap(<Probe folder={projects} />)
    fireEvent.click(await screen.findByRole('button', { name: 'Create project' }))
    expect(await screen.findByRole('dialog')).toBeTruthy()
    expect(screen.getByText(/on “Projects”/)).toBeTruthy()
  })

  it('shows nothing and asks nothing when scripts are off', async () => {
    const list = vi.spyOn(scriptsApi, 'nodeActions')
    wrap(<Probe folder={projects} menuNode={tower} />, false)
    await new Promise((r) => setTimeout(r, 10))
    expect(list).not.toHaveBeenCalled()
    expect(screen.queryByRole('button')).toBeNull()
    expect(screen.getByTestId('new').textContent).toBe('')
  })

  it('shows nothing while scripts are stopped, or when no script admits the person', async () => {
    vi.spyOn(scriptsApi, 'nodeActions').mockResolvedValueOnce({ actions: [act('create_project', 'Create project', ['toolbar'])], stopped: true })
    wrap(<Probe folder={projects} />)
    await waitFor(() => expect(scriptsApi.nodeActions).toHaveBeenCalled())
    expect(screen.queryByRole('button', { name: 'Create project' })).toBeNull()
  })

  it('keeps the toolbar to two buttons and puts the rest under More', async () => {
    vi.spyOn(scriptsApi, 'nodeActions').mockResolvedValue({ actions: ['A', 'B', 'C'].map((l) => act(l.toLowerCase(), l, ['toolbar'])) })
    wrap(<Probe folder={projects} />)
    await screen.findByRole('button', { name: 'A' })
    expect(screen.getByRole('button', { name: 'B' })).toBeTruthy()
    expect(screen.queryByRole('button', { name: 'C' })).toBeNull()
    expect(screen.getByRole('button', { name: 'More actions from scripts' })).toBeTruthy()
  })

  it('offers nothing in a generated folder', async () => {
    const list = vi.spyOn(scriptsApi, 'nodeActions')
    wrap(<Probe folder={node('g', 'Renders', { generated: { rule: 'r' } as never })} />)
    await new Promise((r) => setTimeout(r, 10))
    expect(list).not.toHaveBeenCalled()
  })
})
