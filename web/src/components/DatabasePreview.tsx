import { useEffect, useState, type ReactNode } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { api, downloadUrl, isApiError } from '../api/client'
import { dbApi, dbKeys, type DBInfo, type DBQueryResult, type DBRegisteredOperation, type DBStatement, type DBTable, type DBValue } from '../api/databases'
import { keys } from '../api/queries'
import type { DriveNode } from '../api/types'
import { formatBytes, formatCount, formatDateTime, formatRelative, plural } from '../lib/format'
import {
  addRow,
  batchSize,
  cellKind,
  cellNote,
  cellText,
  deleteRow,
  describeBatch,
  editableCell,
  editableTable,
  emptyBatch,
  isConflict,
  keyOf,
  newOperationId,
  parseInput,
  parseParam,
  removeInsert,
  rowId,
  setCell,
  setInsertCell,
  sqlErrorMessage,
  toEdits,
  undeleteRow,
  type Batch,
} from '../lib/database'
import { ConfirmDialog } from './Dialog'
import { Icon } from './Icon'
import { MediaFallback } from './Preview'
import { toast } from './Toast'
import { Badge, Button, IconButton, Select, Spinner, Switch } from './ui'
import '../styles/databases.css'

// A SQLite file in the drive: its tables, rows, a read-only query box, and
// for people allowed to, grid edits, named statements and the change log
// (docs/databases.md). The server decides and enforces every permission;
// this only hides what it says is not allowed.

const PAGE = 100

type View = { kind: 'table'; name: string } | { kind: 'query' } | { kind: 'statements' } | { kind: 'changes' } | { kind: 'settings' }

export default function DatabasePreview({ node, maxBytes }: { node: DriveNode; maxBytes: number }) {
  const [pinned, setPinned] = useState<string | undefined>(undefined)
  // The open view outlives a version change (a commit remounts the view
  // below for the new version, and should not send the person back to the
  // first table).
  const [view, setView] = useState<View | null>(null)
  const info = useQuery({
    queryKey: dbKeys.info(node.id, pinned),
    queryFn: ({ signal }) => dbApi.info(node.id, pinned, signal),
    retry: false,
    enabled: node.size <= maxBytes,
  })
  const fallback = (reason: string) => <MediaFallback name={node.name} mime={node.mime} kind={node.kind} large reason={reason} downloadHref={downloadUrl(node.id, {})} />
  if (node.size > maxBytes) return fallback(`This database is larger than the ${formatBytes(maxBytes)} the drive opens. Download it to look inside.`)
  if (info.isPending) {
    return (
      <div className="preview dbv dbv-loading">
        <Spinner label="Opening the database" />
      </div>
    )
  }
  if (info.isError) {
    const e = info.error
    if (isApiError(e) && e.code === 'not_a_database') return fallback('This file isn’t a SQLite database the drive can open.')
    if (isApiError(e) && e.code === 'database_too_large') return fallback(`This database is larger than the ${formatBytes(maxBytes)} the drive opens. Download it to look inside.`)
    if (isApiError(e) && e.status === 404) return fallback('This file can’t be opened as a database here.')
    return fallback(`The database didn’t open. ${sqlErrorMessage(e)}`)
  }
  return <DatabaseView key={info.data.version_id} node={node} info={info.data} onPin={setPinned} openView={view} setView={setView} />
}

function DatabaseView({ node, info, onPin, openView, setView }: { node: DriveNode; info: DBInfo; onPin: (v: string | undefined) => void; openView: View | null; setView: (v: View) => void }) {
  const qc = useQueryClient()
  const tables = info.tables
  const first: View = tables[0] ? { kind: 'table', name: tables.find((t) => t.type === 'table')?.name ?? tables[0].name } : { kind: 'query' }
  const view: View = openView && (openView.kind !== 'table' || tables.some((t) => t.name === openView.name)) ? openView : first
  const [batch, setBatch] = useState<Batch>(emptyBatch)
  const [conflict, setConflict] = useState(false)
  const head = info.is_head
  const canEditRows = head && info.can.edit_rows
  const canRun = head && info.can.write
  const canManage = head && info.can.manage
  const pending = batchSize(batch)

  const versions = useQuery({ queryKey: keys.versions(node.id), queryFn: () => api.versions(node.id), staleTime: 30_000 })
  const vs = versions.data?.items ?? []
  const shown = vs.find((v) => v.id === info.version_id)

  const reload = () => {
    setBatch(emptyBatch())
    setConflict(false)
    onPin(undefined)
    void qc.invalidateQueries({ queryKey: dbKeys.all(node.id) })
    void qc.invalidateQueries({ queryKey: keys.node(node.id) })
    void qc.invalidateQueries({ queryKey: keys.versions(node.id) })
  }
  const committed = () => {
    void qc.invalidateQueries({ queryKey: dbKeys.all(node.id) })
    void qc.invalidateQueries({ queryKey: keys.node(node.id) })
    void qc.invalidateQueries({ queryKey: keys.versions(node.id) })
  }

  const nav: { id: string; label: ReactNode; view: View; title?: string }[] = [
    ...tables.map((t) => ({
      id: `t:${t.name}`,
      label: (
        <>
          <Icon name={t.type === 'view' ? 'eye' : 'sheet'} size={14} />
          <span className="dbv-nav-name">{t.name}</span>
          <span className="dbv-nav-count">{t.virtual ? 'virtual' : t.rows === null ? '' : formatCount(t.rows)}</span>
        </>
      ),
      view: { kind: 'table', name: t.name } as View,
      title: t.type === 'view' ? `View ${t.name}` : `Table ${t.name}`,
    })),
    { id: 'query', label: <><Icon name="code" size={14} /><span className="dbv-nav-name">Query</span></>, view: { kind: 'query' } },
    ...(canRun ? [{ id: 'statements', label: <><Icon name="play" size={14} /><span className="dbv-nav-name">Statements</span><span className="dbv-nav-count">{(info.operations?.length ?? 0) + info.statements.length}</span></>, view: { kind: 'statements' } as View }] : []),
    ...(info.can.write ? [{ id: 'changes', label: <><Icon name="history" size={14} /><span className="dbv-nav-name">Changes</span></>, view: { kind: 'changes' } as View }] : []),
    ...(canManage ? [{ id: 'settings', label: <><Icon name="key" size={14} /><span className="dbv-nav-name">Settings</span></>, view: { kind: 'settings' } as View }] : []),
  ]
  const viewId = view.kind === 'table' ? `t:${view.name}` : view.kind
  const table = view.kind === 'table' ? tables.find((t) => t.name === view.name) : undefined

  return (
    <div className="preview dbv">
      <div className="dbv-bar">
        <span className="dbv-bar-facts">
          {plural(tables.filter((t) => t.type === 'table').length, 'table')}
          {tables.some((t) => t.type === 'view') && ` · ${plural(tables.filter((t) => t.type === 'view').length, 'view')}`} · {formatBytes(info.size)}
          {info.user_version ? ` · schema ${info.user_version}` : ''}
        </span>
        {vs.length > 1 && (
          <label className="dbv-version">
            <span className="sr-only">Version</span>
            <Select
              value={info.version_id}
              disabled={pending > 0}
              onChange={(e) => onPin(e.target.value === info.head_version_id ? undefined : e.target.value)}
              aria-label="Version"
            >
              {vs.map((v) => (
                <option key={v.id} value={v.id}>
                  Version {v.number}
                  {v.id === info.head_version_id ? ' (current)' : ''} · {formatDateTime(v.created_at)}
                </option>
              ))}
            </Select>
          </label>
        )}
        {!head && <Badge tone="warn" icon="lock">Read only: an older version</Badge>}
        {head && !info.can.write && <Badge icon="eye">View only</Badge>}
        {info.protected ? (
          <Badge tone="accent" icon="key" title="Changed through its statements and migrations. Only people who manage it can replace the file or, unless allowed, edit rows directly.">
            Protected
          </Badge>
        ) : (
          <Badge title="A plain database: people with edit access can edit rows and replace the file.">Plain</Badge>
        )}
      </div>
      {!head && (
        <p className="dbv-note" role="status">
          You’re looking at version {shown?.number ?? '?'}
          {shown ? ` from ${formatDateTime(shown.created_at)}` : ''}. It can’t be changed.{' '}
          <button type="button" className="link-btn" onClick={() => onPin(undefined)}>
            Open the current version
          </button>
        </p>
      )}
      {conflict && (
        <div className="dbv-conflict" role="alert">
          <Icon name="alert" size={16} />
          <span>
            <strong>This database changed since you opened it.</strong> Your changes weren’t saved. Reload to see the latest version; your unsaved changes will be
            discarded.
          </span>
          <Button size="s" variant="primary" icon="refresh" onClick={reload}>
            Reload
          </Button>
        </div>
      )}
      <div className="dbv-body">
        <nav className="dbv-nav" aria-label="Tables">
          <Select className="dbv-nav-select" aria-label="Show" value={viewId} onChange={(e) => setView(nav.find((n) => n.id === e.target.value)!.view)}>
            {nav.map((n) => (
              <option key={n.id} value={n.id}>
                {n.id.startsWith('t:') ? n.id.slice(2) : n.id[0].toUpperCase() + n.id.slice(1)}
              </option>
            ))}
          </Select>
          <ul className="dbv-nav-list">
            {nav.map((n) => (
              <li key={n.id}>
                <button type="button" className={`dbv-nav-item ${n.id === viewId ? 'is-active' : ''}`} aria-current={n.id === viewId || undefined} title={n.title} onClick={() => setView(n.view)}>
                  {n.label}
                </button>
              </li>
            ))}
          </ul>
        </nav>
        <div className="dbv-main">
          {view.kind === 'table' && table && table.virtual && (
            <p className="dbv-note" role="status">
              <strong>{table.name}</strong> is a virtual table: not previewable. The drive lists it but never reads it.
            </p>
          )}
          {view.kind === 'table' && table && !table.virtual && (
            <TableView key={table.name} nodeId={node.id} info={info} table={table} editable={canEditRows && editableTable(table)} batch={batch} setBatch={setBatch} />
          )}
          {view.kind === 'query' && <QueryView nodeId={node.id} info={info} />}
          {view.kind === 'statements' && canRun && <StatementsView nodeId={node.id} statements={info.statements} operations={info.operations ?? []} onCommitted={committed} />}
          {view.kind === 'changes' && <ChangesView nodeId={node.id} seq={info.seq} />}
          {view.kind === 'settings' && canManage && <SettingsView nodeId={node.id} info={info} onSaved={committed} />}
        </div>
      </div>
      {pending > 0 && (
        <SaveBar
          nodeId={node.id}
          info={info}
          batch={batch}
          onDiscard={() => setBatch(emptyBatch())}
          onSaved={() => {
            setBatch(emptyBatch())
            committed()
          }}
          onConflict={() => setConflict(true)}
        />
      )}
    </div>
  )
}

function Cell({ v }: { v: DBValue }) {
  const k = cellKind(v)
  const note = cellNote(v)
  return (
    <span className={`dbv-cell is-${k}`} title={note ?? (k === 'text' && (v as string).length > 80 ? (v as string) : undefined)}>
      {cellText(v)}
    </span>
  )
}

function TableView({
  nodeId,
  info,
  table,
  editable,
  batch,
  setBatch,
}: {
  nodeId: string
  info: DBInfo
  table: DBTable
  editable: boolean
  batch: Batch
  setBatch: (f: (b: Batch) => Batch) => void
}) {
  const [order, setOrder] = useState<{ col: string; desc: boolean } | null>(null)
  const [offset, setOffset] = useState(0)
  const [schema, setSchema] = useState(false)
  const [editing, setEditing] = useState<{ row: string; col: string } | null>(null)
  const rows = useQuery({
    queryKey: dbKeys.rows(nodeId, info.version_id, table.name, order?.col ?? '', order?.desc ?? false, offset),
    queryFn: ({ signal }) =>
      dbApi.rows(nodeId, { table: table.name, order_by: order?.col, desc: order?.desc, offset, limit: PAGE, version_id: info.is_head ? undefined : info.version_id }, signal),
    placeholderData: (prev) => prev,
    retry: false,
  })
  const columns = table.columns
  const sortBy = (col: string) => {
    setOffset(0)
    setOrder((o) => (!o || o.col !== col ? { col, desc: false } : !o.desc ? { col, desc: true } : null))
  }
  const inserts = batch.inserts.filter((r) => r.table === table.name)
  const data = rows.data
  const total = data?.total ?? table.rows ?? 0

  return (
    <div className="dbv-table">
      <div className="dbv-toolbar">
        <strong className="dbv-title">{table.name}</strong>
        <span className="muted">
          {table.type === 'view' ? 'View' : 'Table'} · {plural(total, 'row')}
          {!editable && info.can.edit_rows && info.is_head && (table.type === 'view' ? ' · views are read only' : table.key_columns.length === 0 ? ' · no key, read only' : '')}
        </span>
        <span className="dbv-spacer" />
        <Button size="s" variant="ghost" icon="columns" onClick={() => setSchema((s) => !s)} aria-pressed={schema}>
          Columns
        </Button>
        {editable && (
          <Button size="s" icon="plus" onClick={() => setBatch((b) => addRow(b, table.name))}>
            Add row
          </Button>
        )}
      </div>
      {schema && <SchemaPanel table={table} />}
      {rows.isError ? (
        <p className="dbv-error" role="alert">
          {sqlErrorMessage(rows.error)}
        </p>
      ) : (
        <div className="dbv-grid-wrap">
          <table className="dbv-grid">
            <thead>
              <tr>
                {columns.map((c) => (
                  <th key={c.name} scope="col" aria-sort={order?.col === c.name ? (order.desc ? 'descending' : 'ascending') : 'none'}>
                    <button type="button" className="dbv-sort" onClick={() => sortBy(c.name)} title={`${c.name} ${c.type}`.trim()}>
                      {c.pk > 0 && <Icon name="key" size={12} />}
                      <span>{c.name}</span>
                      {order?.col === c.name && <Icon name={order.desc ? 'chevron-down' : 'chevron-up'} size={12} />}
                    </button>
                  </th>
                ))}
                {editable && (
                  <th className="dbv-act">
                    <span className="sr-only">Actions</span>
                  </th>
                )}
              </tr>
            </thead>
            <tbody>
              {inserts.map((r) => (
                <tr key={r.id} className="is-new">
                  {columns.map((c) => (
                    <td key={c.name}>
                      <CellEditor
                        type={c.type}
                        value={c.name in r.values ? r.values[c.name] : undefined}
                        placeholder={c.default !== null ? `default ${c.default}` : c.pk > 0 ? 'auto' : c.not_null ? 'required' : 'NULL'}
                        onChange={(v) => setBatch((b) => setInsertCell(b, r.id, c.name, v))}
                        allowDefault
                        label={`New row ${c.name}`}
                      />
                    </td>
                  ))}
                  <td className="dbv-act">
                    <IconButton icon="x" label="Remove the new row" size={15} onClick={() => setBatch((b) => removeInsert(b, r.id))} />
                  </td>
                </tr>
              ))}
              {data?.rows.map((row, i) => {
                const key = keyOf(data.key_columns, data.keys[i] ?? [])
                const id = rowId(table.name, key)
                const deleted = !!batch.deletes[id]
                const upd = batch.updates[id]
                return (
                  <tr key={id + i} className={deleted ? 'is-deleted' : upd ? 'is-changed' : undefined}>
                    {columns.map((c, ci) => {
                      const original = row[ci]
                      const changed = upd && c.name in upd.values
                      const v = changed ? upd.values[c.name] : original
                      const canEdit = editable && !deleted && !c.generated && editableCell(original)
                      const isEditing = editing?.row === id && editing.col === c.name
                      return (
                        <td key={c.name} className={changed ? 'is-changed' : undefined}>
                          {isEditing ? (
                            <CellEditor
                              type={c.type}
                              value={v}
                              autoFocus
                              label={`${c.name}`}
                              onChange={(nv) => {
                                if (nv !== undefined) setBatch((b) => setCell(b, table.name, key, c.name, nv, original))
                              }}
                              onDone={() => setEditing(null)}
                            />
                          ) : canEdit ? (
                            <button type="button" className="dbv-cell-btn" onClick={() => setEditing({ row: id, col: c.name })} aria-label={`Edit ${c.name}: ${cellText(v)}`}>
                              <Cell v={v} />
                            </button>
                          ) : (
                            <Cell v={v} />
                          )}
                        </td>
                      )
                    })}
                    {editable && (
                      <td className="dbv-act">
                        {deleted ? (
                          <IconButton icon="rotate-ccw" label="Keep this row" size={15} onClick={() => setBatch((b) => undeleteRow(b, table.name, key))} />
                        ) : (
                          <IconButton icon="trash" label="Delete this row" size={15} onClick={() => setBatch((b) => deleteRow(b, table.name, key))} />
                        )}
                      </td>
                    )}
                  </tr>
                )
              })}
            </tbody>
          </table>
          {data && data.rows.length === 0 && inserts.length === 0 && <p className="dbv-empty muted">No rows.</p>}
          {!data && <Spinner label="Loading rows" />}
        </div>
      )}
      {data?.truncated && (
        <p className="dbv-note muted" role="status">
          This page stopped at {plural(data.rows.length, 'row')}: its values reached the size limit for one page.
        </p>
      )}
      {(total > PAGE || data?.truncated) && (
        <div className="dbv-pager">
          <Button size="s" variant="ghost" icon="chevron-left" disabled={offset === 0} onClick={() => setOffset((o) => Math.max(0, o - PAGE))}>
            Previous
          </Button>
          <span className="muted">
            {formatCount(offset + 1)}–{formatCount(Math.min(offset + (data?.truncated ? data.rows.length : PAGE), total))} of {formatCount(total)}
          </span>
          <Button size="s" variant="ghost" disabled={offset + (data?.truncated ? data.rows.length : PAGE) >= total} onClick={() => setOffset((o) => o + (data?.truncated ? Math.max(1, data.rows.length) : PAGE))}>
            Next <Icon name="chevron-right" size={14} />
          </Button>
        </div>
      )}
    </div>
  )
}

function SchemaPanel({ table }: { table: DBTable }) {
  return (
    <div className="dbv-schema">
      <table className="table table-compact">
        <thead>
          <tr>
            <th>Column</th>
            <th>Type</th>
            <th>Key</th>
            <th>Null</th>
            <th>Default</th>
          </tr>
        </thead>
        <tbody>
          {table.columns.map((c) => {
            const fk = table.foreign_keys.find((f) => f.from === c.name)
            return (
              <tr key={c.name}>
                <td>
                  <code>{c.name}</code>
                </td>
                <td>{c.type || <span className="muted">any</span>}</td>
                <td>
                  {c.pk > 0 && <Badge tone="accent">primary{table.columns.filter((x) => x.pk > 0).length > 1 ? ` ${c.pk}` : ''}</Badge>}
                  {fk && (
                    <span className="muted">
                      {' '}
                      → {fk.table}.{fk.to}
                    </span>
                  )}
                </td>
                <td>{c.not_null ? 'not null' : <span className="muted">nullable</span>}</td>
                <td>{c.default !== null ? <code>{c.default}</code> : c.generated ? <span className="muted">generated</span> : ''}</td>
              </tr>
            )
          })}
        </tbody>
      </table>
      <p className="dbv-schema-meta muted">
        Key: {table.key_columns.length ? table.key_columns.join(', ') : 'none'}
        {table.strict && ' · STRICT'}
        {table.without_rowid && ' · WITHOUT ROWID'}
      </p>
    </div>
  )
}

/** A cell being typed in. NULL and (for new rows) the column default are explicit choices. */
function CellEditor({
  type,
  value,
  onChange,
  onDone,
  autoFocus,
  allowDefault,
  placeholder,
  label,
}: {
  type: string
  value: DBValue | undefined
  onChange: (v: DBValue | undefined) => void
  onDone?: () => void
  autoFocus?: boolean
  allowDefault?: boolean
  placeholder?: string
  label: string
}) {
  const [text, setText] = useState(value === null || value === undefined ? '' : String(value))
  const isNull = value === null
  return (
    <span className="dbv-editor">
      <input
        className="dbv-input"
        aria-label={label}
        autoFocus={autoFocus}
        value={isNull ? '' : text}
        placeholder={isNull ? 'NULL' : value === undefined ? placeholder : undefined}
        onChange={(e) => {
          setText(e.target.value)
          onChange(parseInput(e.target.value, type))
        }}
        onKeyDown={(e) => {
          if (e.key === 'Enter' || e.key === 'Escape') {
            e.preventDefault()
            onDone?.()
          }
        }}
        onBlur={(e) => {
          if (!e.currentTarget.parentElement?.contains(e.relatedTarget as Node | null)) onDone?.()
        }}
      />
      <button
        type="button"
        className={`dbv-null ${isNull ? 'is-on' : ''}`}
        aria-pressed={isNull}
        title="Set to NULL"
        onClick={() => onChange(isNull ? (allowDefault ? undefined : parseInput(text, type)) : null)}
      >
        NULL
      </button>
    </span>
  )
}

function SaveBar({ nodeId, info, batch, onDiscard, onSaved, onConflict }: { nodeId: string; info: DBInfo; batch: Batch; onDiscard: () => void; onSaved: () => void; onConflict: () => void }) {
  const [review, setReview] = useState(false)
  const lines = describeBatch(batch)
  const save = useMutation({
    mutationFn: () => dbApi.edits(nodeId, { operation_id: newOperationId('direct'), base_version_id: info.version_id, edits: toEdits(batch) }),
    onSuccess: (c) => {
      setReview(false)
      toast(`Saved ${plural(lines.length, 'change')} as a new version.`)
      void c
      onSaved()
    },
    onError: (e) => {
      setReview(false)
      if (isConflict(e)) onConflict()
      else toast(`Couldn’t save. ${sqlErrorMessage(e)}`, { tone: 'danger' })
    },
  })
  return (
    <div className="dbv-save" role="region" aria-label="Unsaved changes">
      <span>
        <strong>{plural(lines.length, 'unsaved change')}</strong>
      </span>
      <span className="dbv-spacer" />
      <Button size="s" variant="ghost" onClick={onDiscard} disabled={save.isPending}>
        Discard
      </Button>
      <Button size="s" variant="primary" icon="check" onClick={() => setReview(true)} busy={save.isPending}>
        Save…
      </Button>
      <ConfirmDialog open={review} onClose={() => setReview(false)} onConfirm={() => save.mutate()} title={`Save ${plural(lines.length, 'change')}?`} confirmLabel="Save" busy={save.isPending}>
        <p className="muted">They’re saved together as a new version of {info.name}. If someone else saved first, nothing is saved and you can reload.</p>
        <ul className="dbv-review">
          {lines.map((l, i) => (
            <li key={i}>{l}</li>
          ))}
        </ul>
      </ConfirmDialog>
    </div>
  )
}

function ResultTable({ columns, rows }: { columns: string[]; rows: DBValue[][] }) {
  return (
    <div className="dbv-grid-wrap">
      <table className="dbv-grid">
        <thead>
          <tr>
            {columns.map((c, i) => (
              <th key={i} scope="col">
                <span className="dbv-th">{c}</span>
              </th>
            ))}
          </tr>
        </thead>
        <tbody>
          {rows.map((r, i) => (
            <tr key={i}>
              {r.map((v, j) => (
                <td key={j}>
                  <Cell v={v} />
                </td>
              ))}
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  )
}

function QueryView({ nodeId, info }: { nodeId: string; info: DBInfo }) {
  const first = info.tables[0]?.name
  const [sql, setSql] = useState(first ? `SELECT * FROM "${first.replace(/"/g, '""')}" LIMIT 50` : 'SELECT sqlite_version()')
  const [result, setResult] = useState<DBQueryResult | null>(null)
  const run = useMutation({
    mutationFn: () => dbApi.query(nodeId, { sql, version_id: info.is_head ? undefined : info.version_id, limit: 500 }),
    onSuccess: setResult,
  })
  return (
    <div className="dbv-query">
      <form
        className="dbv-query-form"
        onSubmit={(e) => {
          e.preventDefault()
          run.mutate()
        }}
      >
        <textarea
          className="dbv-sql"
          aria-label="SQL query"
          spellCheck={false}
          value={sql}
          rows={4}
          onChange={(e) => setSql(e.target.value)}
          onKeyDown={(e) => {
            if (e.key === 'Enter' && (e.metaKey || e.ctrlKey)) {
              e.preventDefault()
              run.mutate()
            }
          }}
        />
        <div className="dbv-query-bar">
          <span className="muted">Read only: one SELECT, WITH, VALUES, EXPLAIN or PRAGMA. Stops after {Math.round(info.limits.statement_ms / 1000)} s.</span>
          <span className="dbv-spacer" />
          <Button type="submit" size="s" variant="primary" icon="play" busy={run.isPending} disabled={!sql.trim()}>
            Run
          </Button>
        </div>
      </form>
      {run.isError && (
        <p className="dbv-error" role="alert">
          {sqlErrorMessage(run.error)}
        </p>
      )}
      {result && !run.isError && (
        <>
          <p className="muted dbv-result-meta">
            {plural(result.rows.length, 'row')}
            {result.truncated && ` · stopped at ${formatCount(result.limit)}; narrow the query to see the rest`}
          </p>
          {result.columns.length > 0 && <ResultTable columns={result.columns} rows={result.rows} />}
        </>
      )}
    </div>
  )
}

function StatementsView({ nodeId, statements, operations, onCommitted }: { nodeId: string; statements: DBStatement[]; operations: DBRegisteredOperation[]; onCommitted: () => void }) {
  if (!statements.length && !operations.length) return <p className="muted dbv-empty">No named statements are registered on this database.</p>
  return (
    <div className="dbv-statements">
      {operations.length > 0 && <h3 className="dbv-statements-head">Operations</h3>}
      {operations.map((op) => (
        <OperationCard key={op.name} nodeId={nodeId} op={op} statements={statements} onCommitted={onCommitted} />
      ))}
      {operations.length > 0 && statements.length > 0 && <h3 className="dbv-statements-head">Statements</h3>}
      {statements.map((s) => (
        <StatementCard key={s.name} nodeId={nodeId} st={s} onCommitted={onCommitted} />
      ))}
    </div>
  )
}

/** An each param is a JSON array of objects; any other is read like a statement's. */
function operationParam(op: DBRegisteredOperation, p: string, text: string): unknown {
  if (!op.steps.some((s) => s.each === p)) return parseParam(text)
  const v: unknown = JSON.parse(text.trim() || '[]')
  if (!Array.isArray(v)) throw new Error(`${p} is a JSON array of objects`)
  return v
}

function OperationCard({ nodeId, op, statements, onCommitted }: { nodeId: string; op: DBRegisteredOperation; statements: DBStatement[]; onCommitted: () => void }) {
  const [vals, setVals] = useState<Record<string, string>>({})
  const [bad, setBad] = useState('')
  const run = useMutation({
    mutationFn: (params: Record<string, unknown>) => dbApi.transaction(nodeId, { operation_id: newOperationId(`web:${op.name}`), statements: [{ operation: op.name, params }] }),
    onSuccess: (c) => {
      toast(`${op.name} committed (change ${c.seq}).`)
      onCommitted()
    },
  })
  const res = run.data?.statements[0]
  const each = new Set(op.steps.flatMap((s) => (s.each ? [s.each] : [])))
  const who = [op.min_role === 'manager' ? 'managers' : 'editors', op.principals.length ? `${op.principals.length} named` : ''].filter(Boolean).join(' · ')
  return (
    <form
      className="dbv-statement"
      onSubmit={(e) => {
        e.preventDefault()
        try {
          const params = Object.fromEntries(op.params.map((p) => [p, operationParam(op, p, vals[p] ?? '')]))
          setBad('')
          run.mutate(params)
        } catch (err) {
          setBad(err instanceof Error ? err.message : String(err))
        }
      }}
    >
      <div className="dbv-statement-head">
        <code className="dbv-statement-name">{op.name}</code>
        <Badge tone="neutral" title="Who may call it">
          {who}
        </Badge>
        {op.description && <span className="muted">{op.description}</span>}
      </div>
      <ol className="dbv-steps">
        {op.steps.map((s, i) => (
          <li key={i} title={statements.find((st) => st.name === s.statement)?.sql}>
            <code>{s.statement}</code>
            {s.each && <span className="muted"> for each of {s.each}</span>}
          </li>
        ))}
      </ol>
      {op.params.length > 0 && (
        <div className="dbv-params">
          {op.params.map((p) => (
            <label key={p} className="dbv-param">
              <span>{p}</span>
              {each.has(p) ? (
                <textarea className="dbv-input" rows={3} placeholder='[{"…": …}]' value={vals[p] ?? ''} onChange={(e) => setVals((v) => ({ ...v, [p]: e.target.value }))} aria-label={`${op.name} ${p}`} />
              ) : (
                <input className="dbv-input" value={vals[p] ?? ''} onChange={(e) => setVals((v) => ({ ...v, [p]: e.target.value }))} aria-label={`${op.name} ${p}`} />
              )}
            </label>
          ))}
        </div>
      )}
      <div className="dbv-query-bar">
        <span className="muted">{op.may_call ? 'Runs every step, in order, as one change.' : 'You can’t call this operation.'}</span>
        <span className="dbv-spacer" />
        <Button type="submit" size="s" icon="play" busy={run.isPending} disabled={!op.may_call}>
          Run
        </Button>
      </div>
      {(bad || run.isError) && (
        <p className="dbv-error" role="alert">
          {bad || sqlErrorMessage(run.error)}
        </p>
      )}
      {res && (
        <div className="dbv-result">
          <p className="muted dbv-result-meta">{plural(res.changes, 'row')} changed</p>
        </div>
      )}
    </form>
  )
}

function StatementCard({ nodeId, st, onCommitted }: { nodeId: string; st: DBStatement; onCommitted: () => void }) {
  const [vals, setVals] = useState<Record<string, string>>({})
  const run = useMutation({
    mutationFn: () =>
      dbApi.transaction(nodeId, { operation_id: newOperationId(`web:${st.name}`), statements: [{ name: st.name, params: Object.fromEntries(st.params.map((p) => [p, parseParam(vals[p] ?? '')])) }] }),
    onSuccess: (c) => {
      toast(`${st.name} committed (change ${c.seq}).`)
      onCommitted()
    },
  })
  const res = run.data?.statements[0]
  return (
    <form
      className="dbv-statement"
      onSubmit={(e) => {
        e.preventDefault()
        run.mutate()
      }}
    >
      <div className="dbv-statement-head">
        <code className="dbv-statement-name">{st.name}</code>
        {st.description && <span className="muted">{st.description}</span>}
      </div>
      <pre className="dbv-statement-sql">{st.sql}</pre>
      {st.internal ? (
        <p className="muted dbv-result-meta">Internal: runs only as a step of an operation.</p>
      ) : (
        <>
      {st.params.length > 0 && (
        <div className="dbv-params">
          {st.params.map((p) => (
            <label key={p} className="dbv-param">
              <span>:{p}</span>
              <input className="dbv-input" value={vals[p] ?? ''} onChange={(e) => setVals((v) => ({ ...v, [p]: e.target.value }))} aria-label={`${st.name} ${p}`} />
            </label>
          ))}
        </div>
      )}
      <div className="dbv-query-bar">
        <span className="muted">{st.params.length ? 'Numbers, true, false and null are read as such; quote them ("42") for text.' : ''}</span>
        <span className="dbv-spacer" />
        <Button type="submit" size="s" icon="play" busy={run.isPending}>
          Run
        </Button>
      </div>
      {run.isError && (
        <p className="dbv-error" role="alert">
          {sqlErrorMessage(run.error)}
        </p>
      )}
      {res && (
        <div className="dbv-result">
          <p className="muted dbv-result-meta">
            {plural(res.changes, 'row')} changed{run.data?.attempts && run.data.attempts > 1 ? ` · re-run ${run.data.attempts - 1}× on a newer version` : ''}
          </p>
          {res.columns && res.rows && <ResultTable columns={res.columns} rows={res.rows} />}
        </div>
      )}
        </>
      )}
    </form>
  )
}

function ChangesView({ nodeId, seq }: { nodeId: string; seq: number }) {
  const q = useQuery({ queryKey: dbKeys.changes(nodeId), queryFn: ({ signal }) => dbApi.changes(nodeId, Math.max(0, seq - 50), 50, signal) })
  if (q.isPending) return <Spinner label="Loading changes" />
  if (q.isError) return <p className="dbv-error">{sqlErrorMessage(q.error)}</p>
  const items = [...q.data.items].reverse()
  return (
    <div className="dbv-changes">
      {!q.data.head_committed && <p className="dbv-note">The current version was set before this database’s change log started, so it isn’t in this list.</p>}
      <table className="table table-compact">
        <thead>
          <tr>
            <th className="num">#</th>
            <th>What</th>
            <th>Who</th>
            <th>When</th>
          </tr>
        </thead>
        <tbody>
          {items.map((c) => (
            <tr key={c.seq}>
              <td className="num">{c.seq}</td>
              <td>
                {c.kind === 'replaced' ? (
                  <span>File replaced ({c.how === 'webdav' ? 'WebDAV or mount save' : c.how === 'restore' ? 'version restored' : 'uploaded'})</span>
                ) : (
                  <>
                    {(c.operations?.length ? c.operations : c.statements).map((s, i) => (
                      <code key={i} className="dbv-chip">
                        {s}
                      </code>
                    ))}
                    <div className="muted dbv-opid" title="Operation id">
                      {c.operation_id}
                    </div>
                  </>
                )}
              </td>
              <td>{c.actor?.name ?? <span className="muted">Unknown</span>}</td>
              <td title={formatDateTime(c.at)}>{formatRelative(c.at)}</td>
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  )
}

function SettingsView({ nodeId, info, onSaved }: { nodeId: string; info: DBInfo; onSaved: () => void }) {
  const [on, setOn] = useState(info.editors_edit_rows)
  useEffect(() => setOn(info.editors_edit_rows), [info.editors_edit_rows])
  const [prot, setProt] = useState(info.protected)
  useEffect(() => setProt(info.protected), [info.protected])
  const save = useMutation({
    mutationFn: (v: boolean) => dbApi.settings(nodeId, { editors_edit_rows: v }),
    onSuccess: () => onSaved(),
    onError: (e) => {
      setOn(info.editors_edit_rows)
      toast(`Couldn’t change the setting. ${sqlErrorMessage(e)}`, { tone: 'danger' })
    },
  })
  const protect = useMutation({
    mutationFn: (v: boolean) => dbApi.settings(nodeId, { protected: v }),
    onSuccess: () => onSaved(),
    onError: (e) => {
      setProt(info.protected)
      toast(`Couldn’t change protection. ${sqlErrorMessage(e)}`, { tone: 'danger' })
    },
  })
  const implied = info.statements.length > 0
  return (
    <div className="dbv-settings">
      <Switch
        checked={prot}
        disabled={protect.isPending || (implied && prot)}
        onChange={(v) => {
          setProt(v)
          protect.mutate(v)
        }}
        label="Protected"
        description={
          implied
            ? 'Always on while the database has named statements. Only people who manage it can replace the file (upload, WebDAV, restore); editors change it through its statements.'
            : 'Only people who manage it can replace the file (upload, WebDAV, restore). Off: a plain database, which editors may edit and replace.'
        }
      />
      <Switch
        checked={on}
        disabled={save.isPending}
        onChange={(v) => {
          setOn(v)
          save.mutate(v)
        }}
        label="Editors may edit rows directly"
        description={
          info.protected
            ? 'People with edit access can change, add and delete rows in this grid. Off: only people who manage the database can; editors change it through its named statements.'
            : 'A plain database: editors edit rows directly whatever this says. It matters once the database is protected.'
        }
      />
    </div>
  )
}
