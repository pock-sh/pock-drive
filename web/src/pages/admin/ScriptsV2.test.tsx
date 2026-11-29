import { afterEach, describe, expect, it, vi } from 'vitest'
import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import type { ReactNode } from 'react'
import { MemoryRouter } from 'react-router'
import { ApiError } from '../../api/client'
import { scriptsApi, type BindingRow, type Script, type ScriptRun, type ScriptVersionDetail } from '../../api/scripts'
import type { Me } from '../../api/types'
import { SessionProvider, type Session } from '../../lib/session'
import { fixtures } from '../../scripts/__fixtures__'
import { Label } from './ScriptsGraph'
import { ScriptsTab } from './ScriptsTab'

// Admin › Scripts' v2 additions, on the server's real answers
// (src/scripts/__fixtures__), each case changing only what it is about.

afterEach(() => vi.restoreAllMocks())

function wrap(children: ReactNode) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  const session = { me: { root_id: 'root', user: { id: 'a1', name: 'Admin' } } as unknown as Me, config: { scripts: true }, signOut: async () => {} } as unknown as Session
  return render(
    <QueryClientProvider client={qc}>
      <SessionProvider value={session}>
        <MemoryRouter>{children}</MemoryRouter>
      </SessionProvider>
    </QueryClientProvider>,
  )
}

const tab = (name: string) => fireEvent.click(screen.getByRole('tab', { name }))

const binding = (extra: Partial<BindingRow> = {}): BindingRow => ({
  ...fixtures.bindings().bindings[0]!,
  id: 'b1',
  script: { id: 's1', source: 'pock-projects', path: 'scripts/tidy.lua', title: 'Tidy' },
  actions: ['tidy'],
  hooks: [],
  schedules: [],
  ...extra,
})

const forbidden = (problems: { right: string; scope: string; reason: string }[]) =>
  new ApiError(403, 'forbidden', 'you can’t grant every right here', undefined, undefined, { body: { error: 'forbidden', message: 'x', problems } })

describe('Admin › Scripts › Bindings', () => {
  it('lists bindings with their state, the override badge and a needed re-attach', async () => {
    vi.spyOn(scriptsApi, 'list').mockResolvedValue({ items: [] })
    vi.spyOn(scriptsApi, 'state').mockResolvedValue({ stopped: false })
    vi.spyOn(scriptsApi, 'bindings').mockResolvedValue({
      bindings: [binding({ bound_with_override: true }), binding({ id: 'b2', state: 'paused', state_reason: 'needs_rebind: drive.trash', folder: { id: 'f2', name: 'Stark Tower', uri: '/n/f2' } })],
    })
    wrap(<ScriptsTab />)
    tab('Bindings')
    const table = await screen.findByRole('table', { name: 'Bindings' })
    expect(within(table).getByText('Bound with override')).toBeTruthy()
    expect(within(table).getByText('Needs re-attaching')).toBeTruthy()
    expect(within(table).getByText(/asks for drive\.trash/)).toBeTruthy()
  })

  it('lists the databases a binding’s db.run right changes now, and any later placed at that path', async () => {
    vi.spyOn(scriptsApi, 'list').mockResolvedValue({ items: [] })
    vi.spyOn(scriptsApi, 'state').mockResolvedValue({ stopped: false })
    vi.spyOn(scriptsApi, 'bindings').mockResolvedValue({
      bindings: [
        binding({
          databases: [{ binding_id: 'b1', folder: 'Avengers Tower', id: 'd1', name: 'ledger.sqlite', path: 'Data/ledger.sqlite' }],
          databases_note: 'Its databases are those at “Data/*.sqlite” under this folder: it changes the database listed, and any database later placed at that path.',
        }),
      ],
    })
    wrap(<ScriptsTab />)
    tab('Bindings')
    const table = await screen.findByRole('table', { name: 'Bindings' })
    expect(within(table).getByText('Data/ledger.sqlite')).toBeTruthy()
    expect(within(table).getByText(/and any database later placed at that path/)).toBeTruthy()
  })

  it('resumes, shows the binder check’s reasons, and uses the override only when asked', async () => {
    vi.spyOn(scriptsApi, 'list').mockResolvedValue({ items: [] })
    vi.spyOn(scriptsApi, 'state').mockResolvedValue({ stopped: false })
    vi.spyOn(scriptsApi, 'bindings').mockResolvedValue({ bindings: [binding({ state: 'paused', state_reason: 'drill' })] })
    const resume = vi
      .spyOn(scriptsApi, 'resumeBinding')
      .mockRejectedValueOnce(forbidden([{ right: 'drive.trash', scope: 'binding', reason: 'only through your admin override' }]))
      .mockResolvedValueOnce({ binding: binding() })
    wrap(<ScriptsTab />)
    tab('Bindings')
    fireEvent.click(await screen.findByRole('button', { name: 'Resume' }))
    expect(await screen.findByText(/only through your admin override/)).toBeTruthy()
    expect(resume).toHaveBeenLastCalledWith('b1', false)
    fireEvent.click(screen.getByRole('button', { name: 'Use my admin override' }))
    await waitFor(() => expect(resume).toHaveBeenLastCalledWith('b1', true))
  })

  it('pauses only with a reason', async () => {
    vi.spyOn(scriptsApi, 'list').mockResolvedValue({ items: [] })
    vi.spyOn(scriptsApi, 'state').mockResolvedValue({ stopped: false })
    vi.spyOn(scriptsApi, 'bindings').mockResolvedValue({ bindings: [binding()] })
    const pause = vi.spyOn(scriptsApi, 'pauseBinding').mockResolvedValue({ binding: binding({ state: 'paused' }) })
    wrap(<ScriptsTab />)
    tab('Bindings')
    fireEvent.click(await screen.findByRole('button', { name: 'Pause' }))
    const dialog = screen.getByRole('dialog')
    // It names what is being paused.
    expect(within(dialog).getByText(/^Pause “.+” on “.+”\?$/)).toBeTruthy()
    const go = within(dialog).getByRole('button', { name: 'Pause' }) as HTMLButtonElement
    expect(go.disabled).toBe(true)
    fireEvent.change(within(dialog).getByLabelText('Why'), { target: { value: 'audit' } })
    fireEvent.click(go)
    await waitFor(() => expect(pause).toHaveBeenCalledWith('b1', 'audit'))
  })
})

const version: ScriptVersionDetail = {
  ...fixtures.version(),
  id: 'v2',
  script_id: 's1',
  path: 'scripts/tidy.lua',
  sha256: 'c'.repeat(64),
  bundle_id: 'b',
  bundle_sha256: 'd'.repeat(64),
  tag: 'v0.2.0',
  commit: null,
  version: '0.2.0',
  state: 'fetched',
  fetched_at: '2026-11-23T00:00:00Z',
  source: 'return {}',
  declaration: null,
  problems: [],
  // The server's sentences, deliberately unlike anything the page would write.
  rights: [
    { right: 'drive.trash', scope: 'binding', sentence: 'SERVER: bin things in the folder' },
    { right: 'tags.write', scope: 'binding', only: ['doc.kind', 'inbox.request'], sentence: 'SERVER: tag things starting with doc.kind or inbox.request' },
  ],
  risk: { level: 'high', reason: 'it can move items to the trash' },
  trusts: ['SERVER: runs on its own, without anyone clicking'],
  actions: [],
  change: {
    added_rights: [{ right: 'drive.trash', scope: 'binding' }],
    removed_rights: [],
    unchanged_rights: [],
    widened_rights: [{ right: 'tags.write', scope: 'binding', added: ['inbox.request'] }],
    added_actions: [],
    removed_actions: [],
    who_changed: [],
    added_schedules: ['weekly_count'],
    first_version: false,
  },
  code_unchanged: false,
  granted: [],
  binder_problems: [{ binding_id: 'b1', problems: [{ right: 'drive.trash', scope: 'binding', reason: 'you can’t move items to the trash in this folder' }] }],
}

const script: Script = {
  id: 's1',
  source: 'pock-projects',
  path: 'scripts/tidy.lua',
  principal: { id: 'p1', name: 'Script tidy' },
  approved_version: { ...version, id: 'v1', state: 'approved' },
  versions: [version],
  pending: 1,
  bindings: [{ id: 'b1', script_id: 's1', anchor_id: 'f1', anchor_name: 'Avengers Tower', version_id: 'v1', state: 'on', role: 'editor', created_at: '2026-11-20T00:00:00Z' }],
  created_at: '2026-11-20T00:00:00Z',
}

const runRow = (extra: Partial<ScriptRun>): ScriptRun => ({
  ...fixtures.runStatus(),
  id: 'r',
  script_id: 's1',
  version_id: 'v1',
  binding_id: 'b1',
  trigger: 'click',
  entry: 'tidy',
  caller: { id: 'u1', name: 'Ada' },
  state: 'succeeded',
  input: null,
  result: null,
  error: null,
  log: [],
  log_dropped: 0,
  calls: [],
  writes: [],
  revealed: [],
  duration_ms: 50,
  peak_rss_kib: null,
  queued_at: '2026-11-23T00:00:00Z',
  finished_at: null,
  ...extra,
})

describe('Admin › Scripts › a version and its runs', () => {
  it('shows the server’s right sentences with their narrowing, flags trash high, and lists what grew', async () => {
    vi.spyOn(scriptsApi, 'list').mockResolvedValue({ items: [script] })
    vi.spyOn(scriptsApi, 'state').mockResolvedValue({ stopped: false })
    vi.spyOn(scriptsApi, 'runs').mockResolvedValue({ items: [] })
    vi.spyOn(scriptsApi, 'version').mockResolvedValue(version)
    wrap(<ScriptsTab />)
    const rights = await screen.findByRole('list', { name: 'Requested rights' })
    const trash = within(rights).getByText('SERVER: bin things in the folder').closest('li')!
    expect(within(trash).getByText('high')).toBeTruthy()
    expect(within(trash).getByText('new')).toBeTruthy()
    const tags = within(rights).getByText(/SERVER: tag things/).closest('li')!
    expect(within(tags).getByText('widened: inbox.request')).toBeTruthy()
    // The narrowing the sentence already names isn't repeated beside it.
    expect(tags.textContent).toContain('doc.kind')
    expect(within(tags).queryByText('doc.kind')).toBeNull()
    expect(screen.getByText('SERVER: runs on its own, without anyone clicking')).toBeTruthy()
    expect(screen.getByText(/New schedules:/).closest('li')!.textContent).toContain('weekly_count')
    // Per existing binding: what this admin couldn't grant there.
    expect(screen.getByText('you can’t move items to the trash in this folder')).toBeTruthy()
  })

  it('warns of a loop it makes possible, shows the groups as pinned, and a run’s place in its chain', async () => {
    vi.spyOn(scriptsApi, 'list').mockResolvedValue({ items: [script] })
    vi.spyOn(scriptsApi, 'state').mockResolvedValue({ stopped: false })
    vi.spyOn(scriptsApi, 'version').mockResolvedValue({
      ...version,
      actions: [
        {
          action: 'request',
          label: 'Request files',
          run: 'Who can run this: people who are at least manager on the folder where they use it (inside the folder it is attached to; their role on that folder itself does not count), or members of 2 named groups.',
          see: '',
          groups: [
            { ref: 'leads', resolved: true, id: 'g1', name: 'Leads', pinned: true },
            { ref: 'ghosts', resolved: false, pinned: true },
          ],
        },
      ],
      cycle_warnings: [{ path: ['this version (Tidy)', '—script.tidy.done→', 'avengers/scripts/b.lua on Avengers Tower', '—script.b.pong→', 'this version (Tidy)'], all_reentrant: false, message: 'a possible loop; at run time the drive stops it the first time a hook comes back (loop_detected)' }],
    })
    const lineage = [
      { hop: 1, kind: 'click' as const, binding_id: 'b0', entry: 'go', run_id: 'r0000000-0' },
      { hop: 2, kind: 'event' as const, binding_id: 'b1', entry: 'script.lc.go', event_type: 'script.lc.go', run_id: 'r1' },
    ]
    vi.spyOn(scriptsApi, 'runs').mockResolvedValue({ items: [runRow({ id: 'r1', trigger: 'event', caller: null, lineage })] })
    wrap(<ScriptsTab />)
    const loops = await screen.findByRole('region', { name: 'Possible loops' })
    expect(within(loops).getByText(/avengers\/scripts\/b.lua on Avengers Tower/)).toBeTruthy()
    expect(within(loops).getByText(/stops it the first time a hook comes back/)).toBeTruthy()
    expect(screen.getByText(/on the folder where they use it \(inside the folder it is attached to/)).toBeTruthy()
    expect(screen.getByText('Leads')).toBeTruthy()
    expect(screen.getByText(/1 group that didn’t exist when it was approved \(admits nobody\)/)).toBeTruthy()
    expect(screen.getByText(/fixed when approved/)).toBeTruthy()
    const table = await screen.findByRole('table', { name: 'Runs' })
    fireEvent.click(within(table).getByRole('button', { name: 'Details' }))
    const place = await screen.findByRole('region', { name: 'Its place in the chain' })
    expect(place.textContent).toContain('go')
    expect(within(place).getByText('this run')).toBeTruthy()
  })

  it('tells previews from real runs and counts the folders each made or would make', async () => {
    vi.spyOn(scriptsApi, 'list').mockResolvedValue({ items: [script] })
    vi.spyOn(scriptsApi, 'state').mockResolvedValue({ stopped: false })
    vi.spyOn(scriptsApi, 'version').mockResolvedValue(version)
    vi.spyOn(scriptsApi, 'runs').mockResolvedValue({
      items: [
        runRow({ id: 'r1', dry_run: true, plan: { sentence: '', counts: {}, items: [{ seq: 1, op: 'drive.folders.ensure', summary: 'x', target: null, result: 'plan:1' }] } }),
        runRow({ id: 'r2', writes: [{ seq: 1, method: 'drive.folders.ensure_path', outcome: 'ok', created: ['a', 'b'] }] }),
      ],
    })
    wrap(<ScriptsTab />)
    const table = await screen.findByRole('table', { name: 'Runs' })
    const [, preview, real] = within(table).getAllByRole('row')
    expect(within(preview!).getByText('preview')).toBeTruthy()
    expect(within(preview!).getByText('would make 1 folder')).toBeTruthy()
    expect(within(real!).getByText('real')).toBeTruthy()
    expect(within(real!).getByText('2 folders')).toBeTruthy()
  })

  it('attaches with the binder check, and with the override only when asked', async () => {
    vi.spyOn(scriptsApi, 'list').mockResolvedValue({ items: [{ ...script, bindings: [] }] })
    vi.spyOn(scriptsApi, 'state').mockResolvedValue({ stopped: false })
    vi.spyOn(scriptsApi, 'runs').mockResolvedValue({ items: [] })
    vi.spyOn(scriptsApi, 'version').mockResolvedValue(version)
    const { api } = await import('../../api/client')
    vi.spyOn(api, 'node').mockResolvedValue({ node: { id: 'root', name: '', parent_id: null, kind: 'folder', can: { upload: true } }, path: [] } as never)
    vi.spyOn(api, 'children').mockResolvedValue({ items: [], next_cursor: null } as never)
    const bind = vi
      .spyOn(scriptsApi, 'bind')
      .mockRejectedValueOnce(forbidden([{ right: 'drive.trash', scope: 'binding', reason: 'you can’t move items to the trash in this folder' }]))
      .mockResolvedValueOnce(script.bindings[0]!)
    wrap(<ScriptsTab />)
    fireEvent.click(await screen.findByRole('button', { name: 'Attach to a folder' }))
    const here = (await screen.findByRole('button', { name: 'Attach here' })) as HTMLButtonElement
    await waitFor(() => expect(here.disabled).toBe(false))
    fireEvent.click(here)
    expect(await screen.findByRole('dialog', { name: 'Attach with your admin override?' })).toBeTruthy()
    expect(bind).toHaveBeenLastCalledWith('s1', 'root', { useOverride: false })
    fireEvent.click(screen.getByRole('button', { name: 'Use my admin override' }))
    await waitFor(() => expect(bind).toHaveBeenLastCalledWith('s1', 'root', { useOverride: true }))
  })
})

describe('Admin › Scripts › Automation', () => {
  it('says why automation is off', async () => {
    vi.spyOn(scriptsApi, 'list').mockResolvedValue({ items: [] })
    vi.spyOn(scriptsApi, 'state').mockResolvedValue({ stopped: false })
    vi.spyOn(scriptsApi, 'automation').mockResolvedValue({ on: false, off_reason: 'needs DRIVE_SCRIPTS_SLOTS of 2 or more', slots: 1, automation_slots: 0, cursor: { seq: 0, horizon: 0, lag_seconds: 0 }, subscriptions: [] })
    vi.spyOn(scriptsApi, 'deliveries').mockResolvedValue({ deliveries: [], next_cursor: null })
    wrap(<ScriptsTab />)
    tab('Automation')
    expect(await screen.findByText(/needs DRIVE_SCRIPTS_SLOTS of 2 or more/)).toBeTruthy()
  })

  it('says which parts are switched off (the release switches)', async () => {
    vi.spyOn(scriptsApi, 'list').mockResolvedValue({ items: [] })
    vi.spyOn(scriptsApi, 'state').mockResolvedValue({ stopped: false })
    vi.spyOn(scriptsApi, 'automation').mockResolvedValue({
      on: true,
      parts: { clicks: true, hooks: true, schedules: false, calls: false },
      slots: 2,
      automation_slots: 1,
      cursor: { seq: 0, horizon: 0, lag_seconds: 0 },
      subscriptions: [],
    })
    vi.spyOn(scriptsApi, 'deliveries').mockResolvedValue({ deliveries: [], next_cursor: null })
    wrap(<ScriptsTab />)
    tab('Automation')
    const parts = await screen.findByRole('list', { name: 'Parts switched on' })
    const row = (name: string) => within(parts).getByText(name).closest('li')!.textContent ?? ''
    expect(row('Clicks')).toContain('on')
    expect(row('Hooks')).toContain('switched on')
    expect(row('Schedules')).toContain('off: a version with schedules can’t be approved')
    expect(row('Direct calls')).toContain('scripts set each other off by events only')
    expect(row('Direct calls')).toContain('DRIVE_SCRIPTS_CALLS')
  })

  it('shows hooks and schedules per binding, the next tick, and retries or skips a dead letter', async () => {
    vi.spyOn(scriptsApi, 'list').mockResolvedValue({ items: [] })
    vi.spyOn(scriptsApi, 'state').mockResolvedValue({ stopped: false })
    vi.spyOn(scriptsApi, 'automation').mockResolvedValue({
      on: true,
      slots: 2,
      automation_slots: 1,
      cursor: { seq: 10, horizon: 12, lag_seconds: 3 },
      gap: { from_seq: 1, to_seq: 9, at: '2026-11-23T00:00:00Z' },
      subscriptions: [
        { id: 'sub1', binding_id: 'b1', script: { id: 's1', source: 'pock-projects', path: 'scripts/request_files.lua', title: 'Request files' }, kind: 'on', name: 'file.created', last: { state: 'succeeded', at: '2026-11-23T00:00:00Z', run_id: 'r1' }, queued: 0, dead: 1, dropped: 0, skipped_self: 2, missed_ticks: 0 },
        { id: 'sub2', binding_id: 'b1', script: { id: 's1', source: 'pock-projects', path: 'scripts/request_files.lua', title: 'Request files' }, kind: 'every', name: 'weekly_count', next_at: '2030-01-01T08:00:00Z', last: null, queued: 0, dead: 0, dropped: 0, skipped_self: 0, missed_ticks: 3 },
      ],
    })
    vi.spyOn(scriptsApi, 'deliveries').mockResolvedValue({
      deliveries: [{ id: 'd1', subscription: { id: 'sub1', kind: 'on', name: 'file.created' }, binding_id: 'b1', event: { id: 'e7', type: 'file.created', node_id: 'n1' }, state: 'dead', reason: null, attempts: 8, next_at: '2026-11-23T00:00:00Z', last_run_id: 'r9', last_error: { code: 'forbidden' }, created_at: '2026-11-23T00:00:00Z' }],
      next_cursor: null,
    })
    const retry = vi.spyOn(scriptsApi, 'retryDelivery').mockResolvedValue({ delivery: {} as never })
    const skip = vi.spyOn(scriptsApi, 'skipDelivery').mockResolvedValue({ delivery: {} as never })
    wrap(<ScriptsTab />)
    tab('Automation')
    const section = await screen.findByRole('region', { name: 'Request files: hooks and schedules' })
    expect(within(section).getByText('weekly_count')).toBeTruthy()
    expect(within(section).getByText('3 missed ticks')).toBeTruthy()
    expect(within(section).getByText('2 events it caused itself')).toBeTruthy()
    expect(screen.getByText(/Events 1–9/)).toBeTruthy()
    const dead = await screen.findByRole('table', { name: 'Dead letters' })
    expect(within(dead).getByText('forbidden')).toBeTruthy()
    // The script by name, what woke it and the item, not "file.created · event file.created".
    expect(within(dead).getByText('Request files')).toBeTruthy()
    expect(within(dead).getByRole('link', { name: 'the item' }).getAttribute('href')).toBe('/n/n1')
    fireEvent.click(within(dead).getByRole('button', { name: 'Retry' }))
    await waitFor(() => expect(retry).toHaveBeenCalledWith('d1'))
    fireEvent.click(within(dead).getByRole('button', { name: 'Skip' }))
    await waitFor(() => expect(skip).toHaveBeenCalledWith('d1', 'admin'))
  })
})

describe('Admin › Scripts › Chains', () => {
  it('lists chains, and one chain’s budget use and runs with the limit it hit', async () => {
    vi.spyOn(scriptsApi, 'list').mockResolvedValue({ items: [] })
    vi.spyOn(scriptsApi, 'state').mockResolvedValue({ stopped: false })
    const chain = { id: 'c1', root_kind: 'click' as const, root_run_id: 'r1', person: { id: 'u1', name: 'Ada' }, runs: 20, writes: 37, run_ms: 4200, max_depth: 2, limited: 'runs' as const, created_at: '2026-11-23T00:00:00Z' }
    vi.spyOn(scriptsApi, 'chains').mockResolvedValue({ chains: [chain], next_cursor: null })
    vi.spyOn(scriptsApi, 'chain').mockResolvedValue({
      chain,
      runs: [
        { id: 'r2', parent_run_id: 'r1', script: { id: 's2', source: 'pock-projects', path: 'scripts/inbox_tagger.lua' }, entry: 'file.created', trigger: 'event', depth: 1, state: 'skipped', duration_ms: null, writes: 0 },
        { id: 'r1', parent_run_id: null, script: { id: 's1', source: 'pock-projects', path: 'scripts/request_files.lua', title: 'Request files' }, entry: 'request_files', trigger: 'click', depth: 0, state: 'succeeded', duration_ms: 300, writes: 5 },
      ],
    })
    wrap(<ScriptsTab />)
    tab('Chains')
    fireEvent.click(await screen.findByRole('option', { name: /a click · 20 runs/ }))
    expect(await screen.findByText(/set off more than 20 runs/)).toBeTruthy()
    expect(screen.getByRole('meter', { name: 'Runs' }).getAttribute('aria-valuenow')).toBe('20')
    const runs = within(screen.getByRole('list', { name: 'Runs in this chain' })).getAllByRole('listitem')
    // The click first, then what it set off.
    expect(runs[0]!.textContent).toContain('Request files')
    // A script without a title is named after its file, made readable.
    expect(runs[1]!.textContent).toContain('Inbox tagger')
  })

  it('builds the tree from each run’s lineage, and shows a loop that was not run', async () => {
    vi.spyOn(scriptsApi, 'list').mockResolvedValue({ items: [] })
    vi.spyOn(scriptsApi, 'state').mockResolvedValue({ stopped: false })
    const chain = { id: 'c2', root_kind: 'click' as const, root_run_id: 'r1', person: { id: 'u1', name: 'Ada' }, runs: 3, writes: 0, run_ms: 90, max_depth: 2, limited: 'loop' as const, created_at: '2026-11-23T00:00:00Z' }
    const hop = (n: number, kind: 'click' | 'event', b: string, entry: string, run: string) => ({ hop: n, kind, binding_id: b, entry, run_id: run })
    const l1 = [hop(1, 'click', 'bg', 'go', 'r1')]
    const l2 = [...l1, hop(2, 'event', 'ba', 'script.lc.go', 'r2')]
    const l3 = [...l2, hop(3, 'event', 'bb', 'script.la.ping', 'r3')]
    vi.spyOn(scriptsApi, 'chains').mockResolvedValue({ chains: [chain], next_cursor: null })
    vi.spyOn(scriptsApi, 'chain').mockResolvedValue({
      chain,
      runs: [
        { id: 'r3', parent_run_id: null, script: { id: 's3', source: 'avengers', path: 'scripts/pinger_b.lua', title: 'Pinger B' }, entry: 'script.la.ping', trigger: 'event', depth: 2, state: 'succeeded', duration_ms: 30, writes: 0, lineage: l3 },
        { id: 'r1', parent_run_id: null, script: { id: 's1', source: 'avengers', path: 'scripts/go.lua', title: 'Go' }, entry: 'go', trigger: 'click', depth: 0, state: 'succeeded', duration_ms: 30, writes: 0, lineage: l1 },
        { id: 'r2', parent_run_id: null, script: { id: 's2', source: 'avengers', path: 'scripts/pinger_a.lua', title: 'Pinger A' }, entry: 'script.lc.go', trigger: 'event', depth: 1, state: 'succeeded', duration_ms: 30, writes: 0, lineage: l2 },
      ],
      deliveries: [
        { id: 'd9', binding_id: 'ba', script: { id: 's2', source: 'avengers', path: 'scripts/pinger_a.lua', title: 'Pinger A' }, hook: 'script.lb.pong', depth: 3, state: 'skipped', reason: 'loop_detected', run_id: null, lineage: l3 },
      ],
    })
    wrap(<ScriptsTab />)
    tab('Chains')
    fireEvent.click(await screen.findByRole('option', { name: /a click · 3 runs/ }))
    expect(await screen.findByText(/came back to a hook already on its path/)).toBeTruthy()
    const runs = within(screen.getByRole('list', { name: 'Runs in this chain' })).getAllByRole('listitem')
    expect(runs.map((r) => r.querySelector('strong')!.textContent)).toEqual(['Go', 'Pinger A', 'Pinger B'])
    const notRun = within(screen.getByRole('list', { name: 'Deliveries not run' })).getAllByRole('listitem')
    expect(notRun[0]!.textContent).toContain('a loop: this hook is already on the path that led here')
    expect(notRun[0]!.textContent).toContain('go → script.lc.go → script.la.ping')
  })
})

describe('Admin › Scripts › Graph', () => {
  it('sets a long event name on two lines, namespace above, instead of cutting it off', () => {
    const { container } = render(
      <svg>
        <Label text="script.project.file_classified" event />
        <Label text="file.created" event />
      </svg>,
    )
    const [long, short] = container.querySelectorAll('text')
    expect([...long!.querySelectorAll('tspan')].map((t) => t.textContent)).toEqual(['script.project.', 'file_classified'])
    expect(short!.textContent).toBe('file.created')
  })
  it('draws the graph and lists what one script can trigger', async () => {
    vi.spyOn(scriptsApi, 'list').mockResolvedValue({ items: [] })
    vi.spyOn(scriptsApi, 'state').mockResolvedValue({ stopped: false })
    vi.spyOn(scriptsApi, 'bindings').mockResolvedValue({
      bindings: [
        binding({ id: 'b1', script: { id: 's1', source: 'pock-projects', path: 'scripts/request_files.lua', title: 'Request files' } }),
        binding({ id: 'b2', script: { id: 's2', source: 'pock-projects', path: 'scripts/inbox_tagger.lua', title: 'Inbox tagger' } }),
        binding({ id: 'b3', script: { id: 's3', source: 'pock-projects', path: 'scripts/handover.lua', title: 'Handover' } }),
      ],
    })
    vi.spyOn(scriptsApi, 'graph').mockResolvedValue({
      // As the server names them: binding:<id>, event:<type>; a hook's
      // edge runs from the event to the binding.
      nodes: [
        { id: 'binding:b1', kind: 'binding', label: 'request_files.lua on Avengers Tower' },
        { id: 'binding:b2', kind: 'binding', label: 'inbox_tagger.lua on Avengers Tower' },
        { id: 'binding:b3', kind: 'binding', label: 'handover.lua on Avengers Tower' },
        { id: 'event:script.project.files_requested', kind: 'event', label: 'script.project.files_requested' },
        { id: 'event:folder.created', kind: 'event', label: 'folder.created' },
      ],
      edges: [
        { from: 'binding:b1', to: 'event:script.project.files_requested', kind: 'emits' },
        { from: 'binding:b1', to: 'event:folder.created', kind: 'writes' },
        { from: 'event:script.project.files_requested', to: 'binding:b2', kind: 'subscribes' },
        { from: 'binding:b1', to: 'binding:b3', kind: 'calls' },
      ],
    })
    wrap(<ScriptsTab />)
    tab('Graph')
    expect(await screen.findByRole('img', { name: /What can trigger what/ })).toBeTruthy()
    fireEvent.change(screen.getByLabelText('Script'), { target: { value: 'Request files' } })
    const can = screen.getByLabelText('What Request files can trigger')
    expect(within(can).getByText('script.project.files_requested')).toBeTruthy()
    expect(within(can).getByText('folder.created')).toBeTruthy()
    expect(within(can).getByText('Inbox tagger')).toBeTruthy()
    expect(within(can).getByText('Handover')).toBeTruthy()
  })
})

describe('Admin › Scripts on the server’s own answers', () => {
  it('renders bindings, automation, chains, the graph and a review exactly as the server sent them', async () => {
    vi.spyOn(scriptsApi, 'list').mockResolvedValue({ items: [] })
    vi.spyOn(scriptsApi, 'state').mockResolvedValue({ stopped: false })
    vi.spyOn(scriptsApi, 'bindings').mockResolvedValue(fixtures.bindings())
    vi.spyOn(scriptsApi, 'automation').mockResolvedValue(fixtures.automation())
    vi.spyOn(scriptsApi, 'deliveries').mockResolvedValue(fixtures.deliveries())
    vi.spyOn(scriptsApi, 'chains').mockResolvedValue(fixtures.chains())
    vi.spyOn(scriptsApi, 'chain').mockResolvedValue(fixtures.chain())
    vi.spyOn(scriptsApi, 'graph').mockResolvedValue(fixtures.graph())
    wrap(<ScriptsTab />)

    tab('Bindings')
    expect(await screen.findByText('Watcher')).toBeTruthy()

    tab('Automation')
    // The automation list sends no title: the script is named after its file, made readable.
    const section = await screen.findByRole('region', { name: 'Watcher: hooks and schedules' })
    expect(within(section).getByText('tidy')).toBeTruthy()
    expect(within(section).getByText('folder.created')).toBeTruthy()

    tab('Chains')
    fireEvent.click((await screen.findAllByRole('option'))[0]!)
    const runs = within(await screen.findByRole('list', { name: 'Runs in this chain' })).getAllByRole('listitem')
    expect(runs[0]!.textContent).toContain('Watcher')

    tab('Graph')
    expect(await screen.findByRole('img', { name: /What can trigger what/ })).toBeTruthy()
    fireEvent.change(screen.getByLabelText('Script'), { target: { value: 'Watcher' } })
    expect(screen.getByLabelText('What Watcher can trigger')).toBeTruthy()
  })
})
