import { isApiError } from '../../api/client'
import { dbApi } from '../../api/databases'
import { NotAProjectError, parseProject, type ProjectPage } from './model'
import projectSql from './project.sql?raw'

// Where the project page's data comes from: one read-only query through the
// drive's databases API, as the signed-in person (their read right on the
// file is checked by the server; the read is audited like any database read).
// The SQL is the one file project.sql; the Go test runs the same text.

/** project.sql without its comment lines: what is sent. */
export const PROJECT_SQL = projectSql
  .split('\n')
  .filter((l) => !l.trimStart().startsWith('--'))
  .join('\n')
  .trim()

export async function loadProject(nodeId: string, versionId: string | undefined, signal?: AbortSignal): Promise<ProjectPage> {
  const r = await dbApi.query(nodeId, { sql: PROJECT_SQL, version_id: versionId, limit: 1 }, signal)
  const cell = r.rows[0]?.[0]
  if (typeof cell !== 'string') throw new NotAProjectError('the file didn’t answer with project data')
  let raw: unknown
  try {
    raw = JSON.parse(cell)
  } catch {
    throw new NotAProjectError('the file’s project data isn’t readable')
  }
  return parseProject(raw)
}

/** Busy (429): try again a few times, after the wait the server asks for. Nothing else is retried. */
export function retryProject(failures: number, e: unknown): boolean {
  return isApiError(e) && e.status === 429 && failures < 3
}

export function retryDelay(_failures: number, e: unknown): number {
  const after = isApiError(e) ? e.retryAfter : undefined
  return Math.min(Math.max((after ?? 1) * 1000, 500), 10_000)
}

/** Why the query failed, in words: the SQL error of a file that doesn't have the tables, or the request's. */
export function projectProblem(e: unknown): { unsupported: boolean; message: string } {
  if (e instanceof NotAProjectError) return { unsupported: true, message: e.message }
  if (isApiError(e)) {
    if (e.status === 429) return { unsupported: false, message: 'The drive is busy reading databases. Try again in a moment.' }
    if (e.code === 'not_a_database' || e.code === 'database_too_large') return { unsupported: true, message: e.message }
    // A file that says it's a project but lacks its tables (or their columns): the SQL fails.
    if (e.code === 'sql_error') return { unsupported: true, message: 'it doesn’t have the tables a project file has' }
    if (e.code === 'result_too_large') return { unsupported: true, message: 'it holds more than this page reads at once' }
    if (e.code === 'statement_timeout' || e.code === 'statement_memory') return { unsupported: false, message: 'Reading the project took too long. Try again, or open it as a database.' }
    return { unsupported: false, message: e.message || 'The project didn’t load.' }
  }
  return { unsupported: false, message: e instanceof Error ? e.message : 'The project didn’t load.' }
}
