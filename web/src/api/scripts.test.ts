import { afterEach, describe, expect, it, vi } from 'vitest'
import { fixtures } from '../scripts/__fixtures__'
import { fileTitle, scriptsApi, scriptName } from './scripts'

// The api layer on the server's real answers (src/scripts/__fixtures__):
// each call hands the page what the server sent, with no second shape.

const json = (status: number, body: unknown) => new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } })

afterEach(() => vi.unstubAllGlobals())

describe('scriptsApi on the server’s answers', () => {
  it('a run is the run itself, previewed or real, and its status the same shape', async () => {
    const fetch = vi.fn().mockResolvedValueOnce(json(200, fixtures.runPreview())).mockResolvedValueOnce(json(200, fixtures.run())).mockResolvedValueOnce(json(200, fixtures.runStatus()))
    vi.stubGlobal('fetch', fetch)
    const preview = await scriptsApi.startRun('n1', 'b1', 'create', { input: {}, preview: true })
    expect(preview.dry_run).toBe(true)
    expect(preview.plan?.items[0]?.result).toBe('plan:1')
    const run = await scriptsApi.startRun('n1', 'b1', 'create', { input: {} })
    expect(run.state).toBe('succeeded')
    expect((await scriptsApi.getRun(run.id)).id).toBe(run.id)
  })

  it('geocode reads `results`', async () => {
    vi.stubGlobal('fetch', vi.fn().mockResolvedValue(json(200, fixtures.geocode())))
    const [match] = await scriptsApi.geocode('Avengers Tower')
    expect(match?.label).toContain('Avengers Tower')
    expect(match?.address?.country).toBe('US')
  })

  it('validate, the node’s actions and the admin lists are handed on as sent', async () => {
    vi.stubGlobal('fetch', vi.fn().mockResolvedValue(json(200, fixtures.validateProblems())))
    expect((await scriptsApi.validate('n1', 'b1', 'create', { input: {} })).problems[0]?.field).toBe('name')
    vi.stubGlobal('fetch', vi.fn().mockResolvedValue(json(200, fixtures.nodeActions())))
    const [action] = (await scriptsApi.nodeActions('n1')).actions
    expect(scriptName(action?.script)).toBe('New project')
    expect(action?.steps?.[0]?.fields[0]?.type).toBe('text')
    vi.stubGlobal('fetch', vi.fn().mockResolvedValue(json(200, fixtures.bindings())))
    const [row] = (await scriptsApi.bindings()).bindings
    expect(scriptName(row?.script)).toBe('Watcher')
    expect(row?.schedules).toEqual(['tidy'])
  })

  it('binding where the admin can’t grant a right is a 403 carrying the binder’s problems', async () => {
    vi.stubGlobal('fetch', vi.fn().mockResolvedValue(json(403, fixtures.bindProblems())))
    await expect(scriptsApi.bind('s1', 'f1')).rejects.toMatchObject({ status: 403, code: 'forbidden' })
    expect(fixtures.version().binder_problems?.[0]?.problems[0]?.right).toBe('actions.call')
    expect(fixtures.approve().paused_bindings?.[0]?.problems[0]?.reason).toContain('is not bound here or above')
  })
})

describe('script names', () => {
  it('uses the title, else the file name made readable, never a bare path', () => {
    expect(scriptName({ id: 's', source: 'pock-projects', path: 'scripts/create_project.lua', title: 'Create project' })).toBe('Create project')
    expect(scriptName({ id: 's', source: 'pock-projects', path: 'scripts/inbox_tagger.lua' })).toBe('Inbox tagger')
    expect(fileTitle('scripts/stale-requests.LUA')).toBe('Stale requests')
    expect(fileTitle('')).toBe('')
    expect(scriptName(undefined)).toBe('a script')
  })
})
