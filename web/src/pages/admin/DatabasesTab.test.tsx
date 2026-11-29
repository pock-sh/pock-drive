import { afterEach, describe, expect, it, vi } from 'vitest'
import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import type { ReactNode } from 'react'
import { MemoryRouter } from 'react-router'
import { dbApi, type DBAdminRow, type DBOperation } from '../../api/databases'
import { DatabasesTab, sortDatabases } from './DatabasesTab'

const row = (over: Partial<DBAdminRow>): DBAdminRow => ({
  node_id: 'n1',
  name: 'project.sqlite',
  path: '/Projects/project.sqlite',
  size: 40960,
  head_version_id: 'v9',
  seq: 9,
  commits_hour: 2,
  commits_day: 8,
  reads_hour: 10,
  reads_day: 40,
  conflicts_day: 1,
  errors_day: 0,
  queue_ms_day: 80,
  transaction_ms_day: 400,
  last_writer: { id: 'u1', name: 'Render farm' },
  last_commit_at: '2026-11-22T01:00:00Z',
  inflight_now: 0,
  hot_score: 12,
  editors_edit_rows: false,
  protected: true,
  versions: 9,
  version_bytes: 9 * 40960,
  ...over,
})

const op: DBOperation = {
  id: 'o1',
  node_id: 'n1',
  name: 'project.sqlite',
  kind: 'transaction',
  actor: { id: 'u1', name: 'Render farm' },
  actor_kind: 'service',
  token_name: 'farm',
  channel: 'api',
  statements: ['insert_media_version', 'bump_revision'],
  operation_id: 'job-7/out-1',
  outcome: 'conflict',
  reason: 'version_conflict: the database changed',
  rows_changed: 0,
  version_id: null,
  attempts: 1,
  queue_ms: 3,
  duration_ms: 42,
  sql_excerpt: null,
  at: '2026-11-22T01:00:00Z',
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

describe('DatabasesTab', () => {
  it('sorts by each measure', () => {
    const a = row({ node_id: 'a', path: '/a.db', commits_day: 1, queue_ms_day: 900, hot_score: 1 })
    const b = row({ node_id: 'b', path: '/b.db', commits_day: 5, queue_ms_day: 10, hot_score: 9 })
    expect(sortDatabases([a, b], 'hot').map((r) => r.node_id)).toEqual(['b', 'a'])
    expect(sortDatabases([a, b], 'queue').map((r) => r.node_id)).toEqual(['a', 'b'])
    expect(sortDatabases([b, a], 'name').map((r) => r.node_id)).toEqual(['a', 'b'])
    expect(sortDatabases([a, row({ node_id: 'c', path: '/c.db', version_bytes: 1 << 30 })], 'versions').map((r) => r.node_id)).toEqual(['c', 'a'])
  })

  it('says why databases are off, and asks the API nothing', () => {
    const list = vi.spyOn(dbApi, 'adminList')
    const inflight = vi.spyOn(dbApi, 'adminInflight')
    wrap(<DatabasesTab off="disabled: sandbox unavailable: landlock" />)
    expect(screen.getByText('Databases are off')).toBeTruthy()
    expect(screen.getByText(/disabled: sandbox unavailable: landlock/)).toBeTruthy()
    expect(list).not.toHaveBeenCalled()
    expect(inflight).not.toHaveBeenCalled()
  })

  it('shows databases, what is open now, hot files, and a filtered operations log', async () => {
    const list = vi.spyOn(dbApi, 'adminList').mockResolvedValue({ items: [row({}), row({ node_id: 'n2', name: 'quiet.db', path: '/quiet.db', hot_score: 0, commits_day: 0, conflicts_day: 0 })] })
    vi.spyOn(dbApi, 'adminInflight').mockResolvedValue({
      items: [{ id: 'i1', node_id: 'n1', name: 'project.sqlite', kind: 'edit', state: 'running', actor: { id: 'u2', name: 'Carl' }, channel: 'web', statements: ['direct:update:floor'], replica: 'api-1/7', started_at: '', heartbeat_at: '', age_ms: 1200 }],
      copies_per_replica: 2,
      queue_per_replica: 16,
      running_by_replica: { 'api-1/7': 1 },
    })
    const ops = vi.spyOn(dbApi, 'adminOperations').mockResolvedValue({ items: [op] })
    wrap(<DatabasesTab />)

    expect(await screen.findByText('1 / 2')).toBeTruthy()
    // Versions and the bytes they hold; protected or plain.
    expect(screen.getAllByText('9 · 360 KB').length).toBe(2)
    expect(screen.getAllByText('protected').length).toBe(2)
    expect(screen.getByText('direct:update:floor', { exact: false })).toBeTruthy()
    const hot = screen.getByText('Hot files').parentElement!
    expect(within(hot).getByText('project.sqlite')).toBeTruthy()
    expect(within(hot).queryByText('quiet.db')).toBeNull()
    expect(within(hot).getByText('11 %')).toBeTruthy()

    // Search goes to the server.
    fireEvent.change(screen.getByRole('searchbox', { name: 'Search databases' }), { target: { value: 'proj' } })
    await waitFor(() => expect(list).toHaveBeenLastCalledWith('proj', 'hot', expect.anything()))

    // The log: who, how, what, outcome; filters reach the API.
    expect(await screen.findByText('version_conflict: the database changed')).toBeTruthy()
    expect(screen.getByText(/service via api · token farm/)).toBeTruthy()
    fireEvent.change(screen.getByRole('combobox', { name: 'Outcome' }), { target: { value: 'conflict' } })
    await waitFor(() => expect(ops).toHaveBeenLastCalledWith(expect.objectContaining({ outcome: 'conflict' }), expect.anything()))
    fireEvent.change(screen.getByRole('combobox', { name: 'Kind' }), { target: { value: 'edit' } })
    await waitFor(() => expect(ops).toHaveBeenLastCalledWith(expect.objectContaining({ kind: 'edit', outcome: 'conflict' }), expect.anything()))
    fireEvent.click(screen.getAllByRole('button', { name: 'Render farm' })[0])
    await waitFor(() => expect(ops).toHaveBeenLastCalledWith(expect.objectContaining({ actor_id: 'u1' }), expect.anything()))
  })

  it('opens a database’s drill-down', async () => {
    vi.spyOn(dbApi, 'adminList').mockResolvedValue({ items: [row({})] })
    vi.spyOn(dbApi, 'adminInflight').mockResolvedValue({ items: [], copies_per_replica: 2, queue_per_replica: 16, running_by_replica: {} })
    vi.spyOn(dbApi, 'adminOperations').mockResolvedValue({ items: [op] })
    vi.spyOn(dbApi, 'adminDetail').mockResolvedValue({
      database: row({}),
      operations: [op],
      changes: [{ seq: 9, kind: 'commit', operations: [], version_id: 'v9', base_version_id: 'v8', operation_id: 'job-6/out-1', statements: ['insert_media_version'], actor: { id: 'u1', name: 'Render farm' }, at: '2026-11-22T00:00:00Z' }],
      statements: [{ name: 'insert_media_version', sql: 'INSERT INTO media_version …', description: '', params: [], internal: false, updated_at: '' }],
      deliveries: [{ id: 'd1', event_id: 'e1', event_type: 'database.committed', status: 'delivered', attempts: 1, response_code: 200, last_error: null, created_at: '2026-11-22T00:00:00Z', delivered_at: null, webhook_id: 'w1', webhook_url: 'https://manifest.example/hook', seq: 9 }],
    })
    wrap(<DatabasesTab />)
    expect(await screen.findByText('Nothing is being written right now.')).toBeTruthy()
    fireEvent.click(screen.getAllByText('project.sqlite')[0].closest('tr')!)
    const dialog = await screen.findByRole('dialog')
    expect(await within(dialog).findByText('https://manifest.example/hook')).toBeTruthy()
    expect(within(dialog).getByText('job-6/out-1')).toBeTruthy()
    expect(within(dialog).getByText(/protected: editors may not edit rows directly/)).toBeTruthy()
    expect(within(dialog).getByText(/9 versions holding 360 KB/)).toBeTruthy()
  })
})
