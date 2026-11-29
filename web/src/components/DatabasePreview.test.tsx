import { afterEach, describe, expect, it, vi } from 'vitest'
import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import type { ReactNode } from 'react'
import { MemoryRouter } from 'react-router'
import { ApiError, api } from '../api/client'
import { dbApi, type DBInfo, type DBRows } from '../api/databases'
import type { DriveNode } from '../api/types'
import DatabasePreview from './DatabasePreview'

const node = {
  id: 'n1',
  parent_id: 'root',
  kind: 'file',
  name: 'todo.sqlite',
  size: 20480,
  mime: 'application/vnd.sqlite3',
  restricted: false,
  created_at: '2026-11-01T00:00:00Z',
  updated_at: '2026-11-20T00:00:00Z',
  created_by: null,
  current_version: { id: 'v2', number: 2, size: 20480, mime: 'application/vnd.sqlite3', sha256: null, created_at: '2026-11-20T00:00:00Z' },
  role: 'editor',
  can: { read: true, write: true, share: false, delete: false },
} as unknown as DriveNode

const todo = {
  name: 'todo',
  type: 'table' as const,
  sql: 'CREATE TABLE todo (…)',
  rows: 2,
  columns: [
    { name: 'id', type: 'INTEGER', not_null: false, default: null, pk: 1 },
    { name: 'title', type: 'TEXT', not_null: true, default: null, pk: 0 },
    { name: 'done', type: 'INTEGER', not_null: true, default: '0', pk: 0 },
    { name: 'photo', type: 'BLOB', not_null: false, default: null, pk: 0 },
  ],
  key_columns: ['id'],
  foreign_keys: [],
}
const openView = { name: 'open_todo', type: 'view' as const, sql: '', rows: 1, columns: [{ name: 'title', type: 'TEXT', not_null: false, default: null, pk: 0 }], key_columns: [], foreign_keys: [] }

function info(over: Partial<DBInfo> = {}): DBInfo {
  return {
    node_id: 'n1',
    name: 'todo.sqlite',
    version_id: 'v2',
    head_version_id: 'v2',
    is_head: true,
    size: 20480,
    seq: 2,
    user_version: 0,
    application_id: 0,
    tables: [todo, openView],
    statements: [{ name: 'add', sql: 'INSERT INTO todo (title) VALUES (:title)', description: 'Add a todo', params: ['title'], internal: false, updated_at: '2026-11-20T00:00:00Z' }],
    operations: [],
    protected: true,
    protected_set: false,
    editors_edit_rows: false,
    can: { read: true, write: false, manage: false, edit_rows: false },
    limits: {
      max_bytes: 64 << 20, statement_ms: 5000, transaction_ms: 15000, max_rows: 1000, max_result_bytes: 4 << 20, max_statements: 100, max_params_bytes: 256 << 10,
      max_bulk: 5000, max_operation_steps: 100, max_edits: 500, max_job_bytes: 16 << 20, max_reply_bytes: 8 << 20,
    },
    ...over,
  }
}

const rows: DBRows = {
  version_id: 'v2',
  table: 'todo',
  type: 'table',
  columns: ['id', 'title', 'done', 'photo'],
  key_columns: ['id'],
  keys: [[1], [2]],
  rows: [
    [1, 'milk', 0, null],
    [2, 'eggs', 1, { $blob_size: 2048 }],
  ],
  total: 2,
  offset: 0,
  limit: 100,
}

function wrap(children: ReactNode) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  return render(
    <QueryClientProvider client={qc}>
      <MemoryRouter>{children}</MemoryRouter>
    </QueryClientProvider>,
  )
}

function mocks(i: DBInfo) {
  vi.spyOn(api, 'versions').mockResolvedValue({
    items: [
      { id: 'v2', number: 2, size: 20480, mime: 'application/vnd.sqlite3', sha256: null, created_at: '2026-11-20T00:00:00Z' },
      { id: 'v1', number: 1, size: 20480, mime: 'application/vnd.sqlite3', sha256: null, created_at: '2026-11-19T00:00:00Z' },
    ],
  } as never)
  vi.spyOn(dbApi, 'info').mockImplementation(async (_id, version) => (version ? { ...i, version_id: version, is_head: false, can: { ...i.can, write: false, manage: false, edit_rows: false } } : i))
  return vi.spyOn(dbApi, 'rows').mockResolvedValue(rows)
}

afterEach(() => vi.restoreAllMocks())

describe('DatabasePreview', () => {
  it('shows tables and rows to a viewer, with no edit controls', async () => {
    const rowsCall = mocks(info())
    wrap(<DatabasePreview node={node} maxBytes={64 << 20} />)
    expect(await screen.findByText('milk')).toBeTruthy()
    expect(screen.getByText('NULL')).toBeTruthy()
    expect(screen.getByText(/^BLOB · 2/)).toBeTruthy()
    expect(screen.getByText('View only')).toBeTruthy()
    expect(screen.getByText('Protected')).toBeTruthy()
    expect(screen.queryByRole('button', { name: 'Add row' })).toBeNull()
    expect(screen.queryByRole('button', { name: 'Delete this row' })).toBeNull()
    expect(screen.queryByRole('button', { name: /Edit title/ })).toBeNull()
    expect(screen.queryByText('Statements')).toBeNull()
    expect(screen.queryByText('Settings')).toBeNull()
    // Sorting asks the server for the order.
    fireEvent.click(screen.getByRole('button', { name: 'title' }))
    await waitFor(() => expect(rowsCall).toHaveBeenLastCalledWith('n1', expect.objectContaining({ table: 'todo', order_by: 'title', desc: false }), expect.anything()))
  })

  it('lets an allowed editor change, add and delete rows, reviews them, and saves them in one commit', async () => {
    mocks(info({ can: { read: true, write: true, manage: false, edit_rows: true } }))
    const edits = vi.spyOn(dbApi, 'edits').mockResolvedValue({ operation_id: 'x', node_id: 'n1', version_id: 'v3', base_version_id: 'v2', seq: 3, attempts: 1, replayed: false, statements: [] })
    wrap(<DatabasePreview node={node} maxBytes={64 << 20} />)
    fireEvent.click(await screen.findByRole('button', { name: 'Edit title: milk' }))
    fireEvent.change(screen.getByRole('textbox', { name: 'title' }), { target: { value: 'oat milk' } })
    fireEvent.keyDown(screen.getByRole('textbox', { name: 'title' }), { key: 'Enter' })
    // The BLOB cell is not editable in the grid.
    expect(screen.queryByRole('button', { name: /Edit photo: BLOB/ })).toBeNull()
    fireEvent.click(screen.getAllByRole('button', { name: 'Delete this row' })[1])
    fireEvent.click(screen.getByRole('button', { name: 'Add row' }))
    fireEvent.change(screen.getByRole('textbox', { name: 'New row title' }), { target: { value: 'bread' } })
    expect(screen.getByText('3 unsaved changes')).toBeTruthy()

    fireEvent.click(screen.getByRole('button', { name: 'Save…' }))
    const dialog = await screen.findByRole('dialog')
    expect(within(dialog).getByText(/delete the row with id 2/)).toBeTruthy()
    expect(within(dialog).getByText(/title “milk” → “oat milk”/)).toBeTruthy()
    expect(within(dialog).getByText(/add a row \(title “bread”\)/)).toBeTruthy()
    expect(edits).not.toHaveBeenCalled()
    fireEvent.click(within(dialog).getByRole('button', { name: 'Save' }))
    await waitFor(() => expect(edits).toHaveBeenCalledTimes(1))
    const body = edits.mock.calls[0][1]
    expect(body.base_version_id).toBe('v2')
    expect(body.operation_id).toMatch(/^direct:/)
    expect(body.edits).toEqual([
      { op: 'delete', table: 'todo', key: { id: 2 } },
      { op: 'update', table: 'todo', key: { id: 1 }, values: { title: 'oat milk' } },
      { op: 'insert', table: 'todo', values: { title: 'bread' } },
    ])
    await waitFor(() => expect(screen.queryByText(/unsaved change/)).toBeNull())
  })

  it('discard drops the batch without saving', async () => {
    mocks(info({ can: { read: true, write: true, manage: false, edit_rows: true } }))
    const edits = vi.spyOn(dbApi, 'edits')
    wrap(<DatabasePreview node={node} maxBytes={64 << 20} />)
    fireEvent.click((await screen.findAllByRole('button', { name: 'Delete this row' }))[0])
    fireEvent.click(screen.getByRole('button', { name: 'Discard' }))
    expect(screen.queryByText(/unsaved change/)).toBeNull()
    expect(edits).not.toHaveBeenCalled()
  })

  it('says plainly when someone else saved first, and reloads', async () => {
    mocks(info({ can: { read: true, write: true, manage: false, edit_rows: true } }))
    vi.spyOn(dbApi, 'edits').mockRejectedValue(new ApiError(409, 'version_conflict', 'the database changed since this change was based on it; reload and try again'))
    wrap(<DatabasePreview node={node} maxBytes={64 << 20} />)
    fireEvent.click((await screen.findAllByRole('button', { name: 'Delete this row' }))[0])
    fireEvent.click(screen.getByRole('button', { name: 'Save…' }))
    fireEvent.click(within(await screen.findByRole('dialog')).getByRole('button', { name: 'Save' }))
    const alert = await screen.findByRole('alert')
    expect(alert.textContent).toContain('This database changed since you opened it')
    // The unsaved batch is still there until the reload.
    expect(screen.getByText('1 unsaved change')).toBeTruthy()
    fireEvent.click(within(alert).getByRole('button', { name: 'Reload' }))
    await waitFor(() => expect(screen.queryByRole('alert')).toBeNull())
    expect(screen.queryByText(/unsaved change/)).toBeNull()
  })

  it('keeps views and keyless tables read only, even for an allowed editor', async () => {
    mocks(info({ can: { read: true, write: true, manage: false, edit_rows: true } }))
    vi.spyOn(dbApi, 'rows').mockResolvedValue({ ...rows, table: 'open_todo', type: 'view', columns: ['title'], key_columns: [], keys: [[]], rows: [['milk']], total: 1 })
    wrap(<DatabasePreview node={node} maxBytes={64 << 20} />)
    fireEvent.click(await screen.findByRole('button', { name: /open_todo/ }))
    expect(await screen.findByText(/views are read only/)).toBeTruthy()
    expect(screen.queryByRole('button', { name: 'Add row' })).toBeNull()
  })

  it('shows statements, settings and changes to a manager only', async () => {
    mocks(info({ can: { read: true, write: true, manage: true, edit_rows: true } }))
    const run = vi.spyOn(dbApi, 'transaction').mockResolvedValue({ operation_id: 'x', node_id: 'n1', version_id: 'v3', base_version_id: null, seq: 3, attempts: 1, replayed: false, statements: [{ name: 'add', changes: 1, last_insert_rowid: 3 }] })
    wrap(<DatabasePreview node={node} maxBytes={64 << 20} />)
    fireEvent.click(await screen.findByRole('button', { name: /Statements/ }))
    fireEvent.change(screen.getByRole('textbox', { name: 'add title' }), { target: { value: 'jam' } })
    fireEvent.click(screen.getByRole('button', { name: 'Run' }))
    await waitFor(() => expect(run).toHaveBeenCalledTimes(1))
    expect(run.mock.calls[0][1].statements).toEqual([{ name: 'add', params: { title: 'jam' } }])
    expect(screen.getByRole('button', { name: /Settings/ })).toBeTruthy()
  })

  it('runs a registered operation whole and keeps internal statements off the run form', async () => {
    const steps = [
      { name: 'upsert_floor', sql: 'INSERT INTO floor …', description: '', params: ['floor', 'name'], internal: true, updated_at: '' },
      { name: 'bump', sql: 'UPDATE building …', description: '', params: ['building'], internal: true, updated_at: '' },
    ]
    const op = { name: 'set_floors', description: 'Replace floors', params: ['building', 'floors'], steps: [{ statement: 'upsert_floor', each: 'floors' }, { statement: 'bump' }], min_role: 'editor' as const, principals: [], may_call: true, updated_at: '' }
    const locked = { ...op, name: 'managers_only', min_role: 'manager' as const, steps: [{ statement: 'bump' }], params: ['building'], may_call: false }
    mocks(info({ can: { read: true, write: true, manage: false, edit_rows: false }, statements: steps, operations: [op, locked] }))
    const run = vi.spyOn(dbApi, 'transaction').mockResolvedValue({ operation_id: 'x', node_id: 'n1', version_id: 'v3', base_version_id: null, seq: 3, attempts: 1, replayed: false, statements: [{ name: 'set_floors', changes: 3, last_insert_rowid: 0 }] })
    wrap(<DatabasePreview node={node} maxBytes={64 << 20} />)
    fireEvent.click(await screen.findByRole('button', { name: /Statements/ }))
    expect(screen.getAllByText(/Internal: runs only as a step of an operation/)).toHaveLength(2)
    expect(screen.queryByRole('textbox', { name: 'upsert_floor floor' })).toBeNull()
    fireEvent.change(screen.getByRole('textbox', { name: 'set_floors building' }), { target: { value: '"B1"' } })
    fireEvent.change(screen.getByRole('textbox', { name: 'set_floors floors' }), { target: { value: '[{"floor": "L1", "name": "Level 1"}]' } })
    const buttons = screen.getAllByRole('button', { name: 'Run' })
    expect(buttons).toHaveLength(2)
    expect((buttons[1] as HTMLButtonElement).disabled).toBe(true)
    fireEvent.click(buttons[0])
    await waitFor(() => expect(run).toHaveBeenCalledTimes(1))
    expect(run.mock.calls[0][1].statements).toEqual([{ operation: 'set_floors', params: { building: 'B1', floors: [{ floor: 'L1', name: 'Level 1' }] } }])
    expect(await screen.findByText('3 rows changed')).toBeTruthy()
  })

  it('stays on the open view when a run makes a new head', async () => {
    const st = { name: 'add', sql: 'INSERT INTO todo (title) VALUES (:title)', description: '', params: ['title'], internal: false, updated_at: '' }
    const can = { read: true, write: true, manage: false, edit_rows: false }
    mocks(info({ can, statements: [st] }))
    vi.spyOn(dbApi, 'transaction').mockResolvedValue({ operation_id: 'x', node_id: 'n1', version_id: 'v3', base_version_id: 'v2', seq: 3, attempts: 1, replayed: false, statements: [{ name: 'add', changes: 1, last_insert_rowid: 3 }] })
    wrap(<DatabasePreview node={node} maxBytes={64 << 20} />)
    fireEvent.click(await screen.findByRole('button', { name: /Statements/ }))
    // The commit's refetch returns the new head, which remounts the view.
    const next = vi.spyOn(dbApi, 'info').mockResolvedValue(info({ version_id: 'v3', head_version_id: 'v3', seq: 3, can, statements: [st] }))
    fireEvent.change(screen.getByRole('textbox', { name: 'add title' }), { target: { value: '"bread"' } })
    fireEvent.click(screen.getByRole('button', { name: 'Run' }))
    await waitFor(() => expect(next).toHaveBeenCalled())
    await waitFor(() => expect(screen.getByRole('textbox', { name: 'add title' })).toBeTruthy())
    expect(screen.queryByText('milk')).toBeNull()
  })

  it('shows an older version read only and labelled', async () => {
    mocks(info({ can: { read: true, write: true, manage: true, edit_rows: true } }))
    wrap(<DatabasePreview node={node} maxBytes={64 << 20} />)
    await screen.findByText('milk')
    fireEvent.change(await screen.findByRole('combobox', { name: 'Version' }), { target: { value: 'v1' } })
    expect(await screen.findByText('Read only: an older version')).toBeTruthy()
    expect(screen.getByText(/You’re looking at version 1/)).toBeTruthy()
    expect(screen.queryByRole('button', { name: 'Add row' })).toBeNull()
    expect(dbApi.info).toHaveBeenLastCalledWith('n1', 'v1', expect.anything())
  })

  it('runs a read-only query and shows SQL errors clearly', async () => {
    mocks(info())
    const query = vi.spyOn(dbApi, 'query').mockRejectedValueOnce(new ApiError(422, 'sql_error', 'only reads are allowed here'))
    wrap(<DatabasePreview node={node} maxBytes={64 << 20} />)
    fireEvent.click(await screen.findByRole('button', { name: /Query/ }))
    fireEvent.change(screen.getByRole('textbox', { name: 'SQL query' }), { target: { value: 'DELETE FROM todo' } })
    fireEvent.click(screen.getByRole('button', { name: 'Run' }))
    expect((await screen.findByRole('alert')).textContent).toContain('only reads are allowed here')
    query.mockResolvedValueOnce({ version_id: 'v2', columns: ['n'], rows: [[2]], truncated: true, limit: 500 })
    fireEvent.change(screen.getByRole('textbox', { name: 'SQL query' }), { target: { value: 'SELECT count(*) AS n FROM todo' } })
    fireEvent.click(screen.getByRole('button', { name: 'Run' }))
    expect(await screen.findByText(/stopped at 500/)).toBeTruthy()
  })

  it('falls back to the plain preview for a file that is not a database or too large', async () => {
    vi.spyOn(dbApi, 'info').mockRejectedValue(new ApiError(422, 'not_a_database', 'not a SQLite database'))
    wrap(<DatabasePreview node={node} maxBytes={64 << 20} />)
    expect(await screen.findByText(/isn’t a SQLite database the drive can open/)).toBeTruthy()
    const info = vi.spyOn(dbApi, 'info')
    info.mockClear()
    wrap(<DatabasePreview node={{ ...node, size: 100 << 20 }} maxBytes={64 << 20} />)
    expect(screen.getByText(/larger than the 64/)).toBeTruthy()
    expect(info).not.toHaveBeenCalled()
  })

  it('lists a virtual table as not previewable and never asks for its rows', async () => {
    const vt = { name: 'docs', type: 'table' as const, sql: 'CREATE VIRTUAL TABLE docs USING fts5(body)', rows: null, columns: [], key_columns: [], foreign_keys: [], virtual: true }
    const rowsCall = mocks(info({ tables: [vt, todo], protected: false, statements: [] }))
    wrap(<DatabasePreview node={node} maxBytes={64 << 20} />)
    expect(await screen.findByText('Plain')).toBeTruthy()
    fireEvent.click(screen.getByRole('button', { name: /docs/ }))
    expect(await screen.findByText(/virtual table: not previewable/)).toBeTruthy()
    expect(rowsCall).not.toHaveBeenCalledWith('n1', expect.objectContaining({ table: 'docs' }), expect.anything())
  })

  it('pages on from where a page cut at the size limit stopped', async () => {
    const rowsCall = mocks(info())
    rowsCall.mockResolvedValue({ ...rows, total: 500, truncated: true })
    wrap(<DatabasePreview node={node} maxBytes={64 << 20} />)
    expect(await screen.findByText(/This page stopped at 2 rows/)).toBeTruthy()
    fireEvent.click(screen.getByRole('button', { name: /Next/ }))
    await waitFor(() => expect(rowsCall).toHaveBeenLastCalledWith('n1', expect.objectContaining({ table: 'todo', offset: 2 }), expect.anything()))
  })

  it('lets a manager switch protection, but not off while statements are registered', async () => {
    mocks(info({ can: { read: true, write: true, manage: true, edit_rows: true } }))
    wrap(<DatabasePreview node={node} maxBytes={64 << 20} />)
    fireEvent.click(await screen.findByRole('button', { name: /Settings/ }))
    const sw = await screen.findByRole('switch', { name: /Protected/ })
    expect((sw as HTMLButtonElement).disabled).toBe(true)
    expect(screen.getByText(/Always on while the database has named statements/)).toBeTruthy()
  })
})
