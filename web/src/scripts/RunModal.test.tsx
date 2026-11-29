import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { fireEvent, render, screen, within } from '@testing-library/react'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import type { ReactNode } from 'react'
import { MemoryRouter } from 'react-router'
import { ApiError } from '../api/client'
import { scriptsApi, type NodeAction, type ScriptRun } from '../api/scripts'
import { fixtures } from './__fixtures__'
import { POLL, RunModal, resultItems, resultLines, scriptFailureFields } from './RunModal'

// The run dialog on the server's real answers (src/scripts/__fixtures__:
// an action, validate, a preview, a run and its status), each case
// changing only what it is about.

vi.mock('../components/GeoMap', () => ({ default: () => <div data-testid="map" /> }))

function wrap(children: ReactNode) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  return render(
    <QueryClientProvider client={qc}>
      <MemoryRouter>{children}</MemoryRouter>
    </QueryClientProvider>,
  )
}

const script = { id: 's1', title: 'Projects', source: 'pock-projects', path: 'scripts/create_project.lua' }

function run(extra: Partial<ScriptRun> = {}): ScriptRun {
  return { ...fixtures.run(), id: '0190-run', ...extra }
}

const served = fixtures.nodeActions().actions[0]!

const plainForm: NodeAction = {
  ...served,
  steps: null,
  binding_id: 'b1',
  action: 'add_floor',
  label: 'Add floor',
  icon: 'folder-plus',
  placement: ['toolbar'],
  preview: 'none',
  script,
  form: [{ name: 'name', type: 'text', label: 'Floor name', required: true, max_length: 40 }],
}

const wizard: NodeAction = {
  ...served,
  form: null,
  binding_id: 'b1',
  action: 'create_project',
  label: 'Create project',
  placement: ['new_menu'],
  preview: 'available',
  script,
  steps: [
    {
      title: 'The project',
      fields: [
        { name: 'name', type: 'text', label: 'Name', required: true },
        { name: 'kind', type: 'select', label: 'Kind', required: true, options: [{ value: 'tower', label: 'Tower' }, { value: 'house', label: 'House' }] },
      ],
    },
    { title: 'Floors', when: { field: 'kind', is: 'tower' }, fields: [{ name: 'floors', type: 'number', label: 'How many floors', integer: true, min: 1, max: 120 }] },
    { title: 'Notes', fields: [{ name: 'note', type: 'textarea', label: 'Anything else' }] },
  ],
}

const plan = {
  items: [
    { seq: 1, op: 'drive.folders.ensure', summary: 'Create folder “Avengers Tower” in “Projects”', target: { id: 'f1', name: 'Projects', path: '/Projects' }, result: 'plan:1' },
    { seq: 2, op: 'drive.folders.ensure', summary: 'Create folder “Inbox” in plan:1', target: { id: 'plan:1', name: 'Avengers Tower', path: '/Projects/Avengers Tower' }, result: 'plan:2' },
    { seq: 3, op: 'drive.db.create', summary: 'Create database “project.db” in plan:1', target: { id: 'plan:1', name: 'Avengers Tower', path: '/Projects/Avengers Tower' }, result: 'plan:3' },
  ],
  counts: { 'drive.folders.ensure': 2, 'drive.db.create': 1 },
  sentence: 'This will create 2 folders and 1 database.',
}

beforeEach(() => {
  POLL.first = 1
  POLL.max = 2
})
afterEach(() => vi.restoreAllMocks())

const typeIn = (label: string, value: string) => fireEvent.change(screen.getByLabelText(label), { target: { value } })
const click = (name: string | RegExp) => fireEvent.click(screen.getByRole('button', { name }))

describe('RunModal: a plain form', () => {
  it('runs with the typed values and shows what was revealed, opening the new folder', async () => {
    const start = vi.spyOn(scriptsApi, 'startRun').mockResolvedValue(run({ revealed: [{ id: 'f9', name: 'Level 12', uri: '/n/f9', kind: 'folder' }] }))
    vi.spyOn(scriptsApi, 'validate').mockResolvedValue(fixtures.validateOk())
    wrap(<RunModal nodeId="tower" nodeName="Avengers Tower" action={plainForm} onClose={() => {}} />)
    expect(screen.getByText(/From the script “Projects”/)).toBeTruthy()
    typeIn('Floor name', 'Level 12')
    click('Add floor')
    await screen.findByRole('heading', { name: 'Done.' })
    expect(start).toHaveBeenCalledWith('tower', 'b1', 'add_floor', expect.objectContaining({ input: { name: 'Level 12' }, request_id: expect.any(String) }), expect.anything())
    expect(start.mock.calls[0]![3].preview).toBeUndefined()
    expect(screen.getByRole('link', { name: 'Level 12' }).getAttribute('href')).toBe('/n/f9')
    expect(screen.getByRole('button', { name: 'Open “Level 12”' })).toBeTruthy()
  })

  it('says what a required field needs without asking the server', async () => {
    const validate = vi.spyOn(scriptsApi, 'validate')
    const start = vi.spyOn(scriptsApi, 'startRun')
    wrap(<RunModal nodeId="tower" nodeName="Avengers Tower" action={plainForm} onClose={() => {}} />)
    click('Add floor')
    expect(await screen.findByText('This is needed.')).toBeTruthy()
    expect(validate).not.toHaveBeenCalled()
    expect(start).not.toHaveBeenCalled()
    expect(screen.getByLabelText('Floor name').getAttribute('aria-invalid')).toBe('true')
  })

  it('shows the server’s validation problems in place', async () => {
    vi.spyOn(scriptsApi, 'validate').mockResolvedValue({ ...fixtures.validateProblems(), problems: [{ field: 'name', message: 'That name is taken here.' }] })
    const start = vi.spyOn(scriptsApi, 'startRun')
    wrap(<RunModal nodeId="tower" nodeName="Avengers Tower" action={plainForm} onClose={() => {}} />)
    typeIn('Floor name', 'Level 1')
    click('Add floor')
    expect(await screen.findByText('That name is taken here.')).toBeTruthy()
    expect(start).not.toHaveBeenCalled()
  })

  it('shows problems the run itself refuses (400 invalid) beside their fields', async () => {
    vi.spyOn(scriptsApi, 'validate').mockResolvedValue(fixtures.validateOk())
    vi.spyOn(scriptsApi, 'startRun').mockRejectedValue(
      new ApiError(400, 'invalid', 'invalid input', undefined, undefined, { body: { error: 'invalid', message: 'invalid input', problems: [{ field: 'name', message: 'Use letters and numbers.' }] } }),
    )
    wrap(<RunModal nodeId="tower" nodeName="Avengers Tower" action={plainForm} onClose={() => {}} />)
    typeIn('Floor name', '!!')
    click('Add floor')
    expect(await screen.findByText('Use letters and numbers.')).toBeTruthy()
    expect(screen.getByLabelText('Floor name')).toBeTruthy()
  })

  it('answers busy with the fixed words and a retry that runs again', async () => {
    vi.spyOn(scriptsApi, 'validate').mockResolvedValue(fixtures.validateOk())
    const start = vi
      .spyOn(scriptsApi, 'startRun')
      .mockRejectedValueOnce(new ApiError(429, 'busy', 'busy', undefined, undefined, { retryAfter: 5 }))
      .mockResolvedValueOnce(run())
    wrap(<RunModal nodeId="tower" nodeName="Avengers Tower" action={plainForm} onClose={() => {}} />)
    typeIn('Floor name', 'Level 3')
    click('Add floor')
    expect(await screen.findByText('The drive is busy right now. Try again in a few seconds.')).toBeTruthy()
    click('Try again')
    await screen.findByRole('heading', { name: 'Done.' })
    expect(start).toHaveBeenCalledTimes(2)
    // The same request id both times: a retry never makes a second run.
    expect(start.mock.calls[0]![3].request_id).toBe(start.mock.calls[1]![3].request_id)
  })

  it('shows a failure in generic words with the run id for an admin', async () => {
    vi.spyOn(scriptsApi, 'validate').mockResolvedValue(fixtures.validateOk())
    vi.spyOn(scriptsApi, 'startRun').mockResolvedValue(run({ state: 'failed', error: { code: 'failed', message: 'the action failed; an admin can see why' } }))
    wrap(<RunModal nodeId="tower" nodeName="Avengers Tower" action={plainForm} onClose={() => {}} />)
    typeIn('Floor name', 'Level 3')
    click('Add floor')
    expect(await screen.findByText('That didn’t work')).toBeTruthy()
    expect(screen.getByText('The action failed; an admin can see why.')).toBeTruthy()
    expect(screen.getByText('0190-run')).toBeTruthy()
  })

  it('shows a withheld result as “Done.” with the revealed links only', async () => {
    vi.spyOn(scriptsApi, 'validate').mockResolvedValue(fixtures.validateOk())
    vi.spyOn(scriptsApi, 'startRun').mockResolvedValue(
      run({ result: null, result_withheld: true, redacted: true, revealed: [{ id: 'l1', name: 'Upload link', uri: '/n/f2', kind: 'link', url: 'https://drive.example/u/abc' }] }),
    )
    wrap(<RunModal nodeId="tower" nodeName="Avengers Tower" action={plainForm} onClose={() => {}} />)
    typeIn('Floor name', 'Level 3')
    click('Add floor')
    await screen.findByRole('heading', { name: 'Done.' })
    expect(screen.getByText('https://drive.example/u/abc')).toBeTruthy()
    expect(screen.getByRole('button', { name: 'Copy link' })).toBeTruthy()
  })

  it('follows a run that is still going until it ends', async () => {
    vi.spyOn(scriptsApi, 'validate').mockResolvedValue(fixtures.validateOk())
    vi.spyOn(scriptsApi, 'startRun').mockResolvedValue(run({ state: 'running', finished_at: null }))
    const poll = vi.spyOn(scriptsApi, 'getRun').mockResolvedValueOnce(run({ state: 'running' })).mockResolvedValueOnce(run())
    wrap(<RunModal nodeId="tower" nodeName="Avengers Tower" action={plainForm} onClose={() => {}} />)
    typeIn('Floor name', 'Level 3')
    click('Add floor')
    await screen.findByRole('heading', { name: 'Done.' })
    expect(poll).toHaveBeenCalledWith('0190-run', expect.anything())
  })

  it('asks before closing mid-run, and closes when told to', async () => {
    vi.spyOn(scriptsApi, 'validate').mockResolvedValue(fixtures.validateOk())
    vi.spyOn(scriptsApi, 'startRun').mockReturnValue(new Promise(() => {}))
    const onClose = vi.fn()
    wrap(<RunModal nodeId="tower" nodeName="Avengers Tower" action={plainForm} onClose={onClose} />)
    typeIn('Floor name', 'Level 3')
    click('Add floor')
    await screen.findByText('Running “Add floor”…', { selector: 'p' })
    click('Close…')
    expect(screen.getByText(/The action may stop part way/)).toBeTruthy()
    expect(onClose).not.toHaveBeenCalled()
    click('Close anyway')
    expect(onClose).toHaveBeenCalled()
  })
})

describe('RunModal: a wizard', () => {
  beforeEach(() => {
    // The server's validate: the floors step applies only to towers.
    vi.spyOn(scriptsApi, 'validate').mockImplementation(async (_n, _b, _a, body) => ({ ...fixtures.validateOk(), active_steps: body.input.kind === 'tower' ? [0, 1, 2] : [0, 2] }))
  })

  it('moves through the steps, skips a step that does not apply, and goes back', async () => {
    wrap(<RunModal nodeId="projects" nodeName="Projects" action={wizard} onClose={() => {}} />)
    const steps = screen.getByRole('list', { name: 'Steps' })
    expect(within(steps).getByText('The project').closest('li')!.getAttribute('aria-current')).toBe('step')
    typeIn('Name', 'Avengers Tower')
    fireEvent.change(screen.getByLabelText('Kind'), { target: { value: 'tower' } })
    expect(within(steps).queryByText('Floors')).toBeTruthy()
    fireEvent.change(screen.getByLabelText('Kind'), { target: { value: 'house' } })
    expect(within(steps).queryByText('Floors')).toBeNull()
    click('Next')
    expect(await screen.findByRole('heading', { name: 'Notes' })).toBeTruthy()
    click('Back')
    expect(await screen.findByRole('heading', { name: 'The project' })).toBeTruthy()
    expect((screen.getByLabelText('Name') as HTMLInputElement).value).toBe('Avengers Tower')
    fireEvent.change(screen.getByLabelText('Kind'), { target: { value: 'tower' } })
    click('Next')
    expect(await screen.findByRole('heading', { name: 'Floors' })).toBeTruthy()
    // Per-step check: only the steps so far are sent.
    expect(scriptsApi.validate).toHaveBeenLastCalledWith('projects', 'b1', 'create_project', { input: { name: 'Avengers Tower', kind: 'tower' }, step: 0 }, expect.anything())
  })

  it('previews with the sentence and readable groups, then confirms the real run', async () => {
    const start = vi
      .spyOn(scriptsApi, 'startRun')
      .mockResolvedValueOnce({ ...fixtures.runPreview(), plan })
      .mockResolvedValueOnce(run({ revealed: [{ id: 'p1', name: 'Avengers Tower', uri: '/n/p1', kind: 'folder' }] }))
    wrap(<RunModal nodeId="projects" nodeName="Projects" action={wizard} onClose={() => {}} />)
    typeIn('Name', 'Avengers Tower')
    fireEvent.change(screen.getByLabelText('Kind'), { target: { value: 'house' } })
    click('Next')
    await screen.findByRole('heading', { name: 'Notes' })
    typeIn('Anything else', 'Fictional')
    // The wizard's last step says the review is a rehearsal (item 4).
    expect(screen.getByText(/Confirming there runs it again for real, and the result can differ from what you were shown/)).toBeTruthy()
    click('Review')
    expect(await screen.findByRole('heading', { name: 'This will create 2 folders and 1 database.' })).toBeTruthy()
    // The confirm screen says confirming runs it again, and the drive checks again then.
    expect(screen.getByText(/Confirming runs the action again, for real: the drive checks everything again then, so the result can differ from this preview/)).toBeTruthy()
    expect(start.mock.calls[0]![3]).toEqual({ input: { name: 'Avengers Tower', kind: 'house', note: 'Fictional' }, preview: true })
    const folders = screen.getByRole('region', { name: 'Folders' })
    // Placeholders are shown as the names they will get.
    expect(within(folders).getByText('Create folder “Inbox” in “Avengers Tower”')).toBeTruthy()
    expect(screen.getByRole('region', { name: 'Databases' })).toBeTruthy()
    // The steps stay on screen through the review, with the review current.
    const steps = screen.getByRole('list', { name: 'Steps' })
    expect(within(steps).getByText('Review').closest('li')!.getAttribute('aria-current')).toBe('step')
    click('Confirm')
    await screen.findByRole('heading', { name: 'Done.' })
    expect(screen.getByText('“Create project” finished on “Projects”. Here is what it made:')).toBeTruthy()
    expect(start.mock.calls[1]![3].preview).toBeUndefined()
    expect(start.mock.calls[1]![3].request_id).toEqual(expect.any(String))
    expect(screen.getByRole('button', { name: 'Open “Avengers Tower”' })).toBeTruthy()
  })

  it('says a preview is for admins when it is withheld, without running one', async () => {
    const start = vi.spyOn(scriptsApi, 'startRun').mockResolvedValue(run())
    wrap(<RunModal nodeId="projects" nodeName="Projects" action={{ ...wizard, preview: 'withheld', steps: [wizard.steps![0]!] }} onClose={() => {}} />)
    typeIn('Name', 'Avengers Tower')
    fireEvent.change(screen.getByLabelText('Kind'), { target: { value: 'house' } })
    click('Review')
    expect(await screen.findByText(/shown only to admins/)).toBeTruthy()
    expect(start).not.toHaveBeenCalled()
    click('Confirm')
    await screen.findByRole('heading', { name: 'Done.' })
  })

  it('opens an action with no questions straight on its preview', async () => {
    const start = vi.spyOn(scriptsApi, 'startRun').mockResolvedValue(run({ dry_run: true, plan: { items: [], counts: {}, sentence: 'This won’t change anything.' } }))
    wrap(<RunModal nodeId="projects" nodeName="Projects" action={{ ...plainForm, form: [], preview: 'available' }} onClose={() => {}} />)
    expect(await screen.findByRole('heading', { name: 'This won’t change anything.' })).toBeTruthy()
    expect(start).toHaveBeenCalledTimes(1)
  })
})

describe('a result as lines', () => {
  it('reads named lists and values, leaving out empty and nested ones', () => {
    expect(resultLines({ moved: ['Hero'], skipped: {}, trashed: ['2026-09-01 Old survey'], count: 2, empty: [] })).toEqual(['Moved: Hero', 'Trashed: 2026-09-01 Old survey', 'Count: 2'])
    expect(resultLines('Done')).toEqual([])
    expect(resultLines(['a'])).toEqual([])
    expect(resultLines({ files_requested: 'yes' })).toEqual(['Files requested: yes'])
    // A link is a link to copy; a timestamp reads as a date.
    const [link, when] = resultItems({ link: 'https://drive.pock.test/s/abc', expires_at: '2026-12-23T17:46:55Z' })
    expect(link).toEqual({ name: 'Link', text: 'https://drive.pock.test/s/abc', url: 'https://drive.pock.test/s/abc' })
    expect(when!.text).not.toContain('T17')
  })
})

describe('a deliberate failure', () => {
  it('names the answers to change from its field: entries only', () => {
    const r = { ...fixtures.runPreview(), state: 'failed', error: { code: 'script_failed', message: 'The address needs a postcode.', fields: { code: 'address_incomplete', 'field:site': 'add the postcode' } } } as ScriptRun
    expect(scriptFailureFields(r)).toEqual([{ field: 'site', message: 'Add the postcode.' }])
    expect(scriptFailureFields({ ...r, error: { code: 'failed', message: 'x' } })).toEqual([])
  })
})
