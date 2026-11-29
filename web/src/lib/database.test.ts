import { describe, expect, it } from 'vitest'
import { ApiError } from '../api/client'
import {
  addRow,
  batchSize,
  cellText,
  deleteRow,
  describeBatch,
  editableCell,
  editableTable,
  emptyBatch,
  isConflict,
  isDatabaseFile,
  parseInput,
  parseParam,
  removeInsert,
  setCell,
  setInsertCell,
  toEdits,
  undeleteRow,
} from './database'

describe('database cells', () => {
  it('reads NULL, long text and BLOBs plainly', () => {
    expect(cellText(null)).toBe('NULL')
    expect(cellText(42)).toBe('42')
    expect(cellText({ $text: 'abc', $length: 5000 })).toBe('abc…')
    expect(cellText({ $blob_size: 2048 })).toMatch(/^BLOB · 2/)
    expect(editableCell({ $blob_size: 1 })).toBe(false)
    expect(editableCell({ $text: 'a', $length: 2000 })).toBe(false)
    expect(editableCell('x')).toBe(true)
    expect(editableCell(null)).toBe(true)
  })

  it('types what was typed by the column', () => {
    expect(parseInput('12', 'INTEGER')).toBe(12)
    expect(parseInput('1.5', 'REAL')).toBe(1.5)
    expect(parseInput('12', 'TEXT')).toBe('12')
    expect(parseInput('twelve', 'INTEGER')).toBe('twelve')
    expect(parseInput('', 'INTEGER')).toBe('')
    expect(parseInput('99999999999999999999', 'INTEGER')).toBe('99999999999999999999')
    expect(parseParam('42')).toBe(42)
    expect(parseParam('null')).toBeNull()
    expect(parseParam('"42"')).toBe('42')
    expect(parseParam('floor 3')).toBe('floor 3')
  })

  it('knows which files and tables it can open and edit', () => {
    expect(isDatabaseFile('Project.SQLite')).toBe(true)
    expect(isDatabaseFile('x.db3')).toBe(true)
    expect(isDatabaseFile('blob.bin', 'application/vnd.sqlite3')).toBe(true)
    expect(isDatabaseFile('notes.txt', 'text/plain')).toBe(false)
    const t = { name: 't', type: 'table' as const, sql: '', rows: 0, columns: [], key_columns: ['id'], foreign_keys: [] }
    expect(editableTable(t)).toBe(true)
    expect(editableTable({ ...t, key_columns: [] })).toBe(false)
    expect(editableTable({ ...t, type: 'view' })).toBe(false)
  })
})

describe('the edit batch', () => {
  const k1 = { id: 1 }
  it('collects cell changes per row and drops a change set back to its original', () => {
    let b = setCell(emptyBatch(), 'todo', k1, 'title', 'new', 'old')
    b = setCell(b, 'todo', k1, 'done', 1, 0)
    expect(batchSize(b)).toBe(1)
    expect(toEdits(b)).toEqual([{ op: 'update', table: 'todo', key: k1, values: { title: 'new', done: 1 } }])
    b = setCell(b, 'todo', k1, 'title', 'newer', 'old')
    expect(describeBatch(b)[0]).toContain('title “old” → “newer”')
    b = setCell(b, 'todo', k1, 'title', 'old', 'old')
    b = setCell(b, 'todo', k1, 'done', 0, 0)
    expect(batchSize(b)).toBe(0)
  })

  it('deleting a row drops its pending changes, and undo brings the row back', () => {
    let b = setCell(emptyBatch(), 'todo', k1, 'title', 'new', 'old')
    b = deleteRow(b, 'todo', k1)
    expect(toEdits(b)).toEqual([{ op: 'delete', table: 'todo', key: k1 }])
    // A deleted row's cells can't be changed.
    expect(setCell(b, 'todo', k1, 'title', 'x', 'old')).toBe(b)
    b = undeleteRow(b, 'todo', k1)
    expect(batchSize(b)).toBe(0)
  })

  it('sends deletes, then updates, then new rows', () => {
    let b = addRow(emptyBatch(), 'todo')
    const id = b.inserts[0].id
    b = setInsertCell(b, id, 'title', 'milk')
    b = setInsertCell(b, id, 'done', null)
    b = setInsertCell(b, id, 'done', undefined)
    b = setCell(b, 'todo', { id: 2 }, 'title', 'b', 'a')
    b = deleteRow(b, 'todo', { id: 3 })
    expect(toEdits(b).map((e) => e.op)).toEqual(['delete', 'update', 'insert'])
    expect(toEdits(b)[2]).toEqual({ op: 'insert', table: 'todo', values: { title: 'milk' } })
    expect(describeBatch(b)).toHaveLength(3)
    expect(batchSize(removeInsert(b, id))).toBe(2)
  })

  it('tells a conflict from other failures', () => {
    expect(isConflict(new ApiError(409, 'version_conflict', 'changed'))).toBe(true)
    expect(isConflict(new ApiError(409, 'operation_id_reused', 'reused'))).toBe(false)
    expect(isConflict(new ApiError(422, 'sql_error', 'bad'))).toBe(false)
  })
})
