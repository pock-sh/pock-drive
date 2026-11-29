import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import type { ReactNode } from 'react'
import { MemoryRouter } from 'react-router'
import { tfApi, type Provider, type Transform } from '../../api/transforms'
import type { Me } from '../../api/types'
import { positionsKey } from '../../lib/transformCanvas'
import { SessionProvider, type Session } from '../../lib/session'
import { TransformsTab } from './TransformsTab'

// The graph view of the transform editor, driven through the editor as an admin uses it.

const session = {
  me: { root_id: 'root', user: { id: 'u1', name: 'Harrison', base_role: 'admin' } } as unknown as Me,
  config: {},
  signOut: async () => {},
} as unknown as Session

function wrap(children: ReactNode, path = '/') {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  return render(
    <SessionProvider value={session}>
      <QueryClientProvider client={qc}>
        <MemoryRouter initialEntries={[path]}>{children}</MemoryRouter>
      </QueryClientProvider>
    </SessionProvider>,
  )
}

const providers: Provider[] = [
  {
    id: 'magick',
    available: true,
    digest: 'ac4347774060deadbeef',
    operations: [
      {
        id: 'magick.resize',
        inputs: [{ name: 'in', kind: 'image' }],
        outputs: [{ name: 'out', kind: 'image' }],
        settings: {
          type: 'object',
          properties: { format: { type: 'string', enum: ['jpg', 'png'] }, max_px: { type: 'integer', minimum: 16, maximum: 8192 }, quality: { type: 'integer', default: 85 } },
          required: ['format', 'max_px'],
          additionalProperties: false,
        },
        class: 'inline',
        timeout_seconds: 30,
        memory_mb: 4096,
        deterministic: true,
      },
    ],
  },
]

const previews: Transform = {
  id: 't1',
  binding_count: 0,
  name: 'Texture previews',
  class: 'inline',
  created_at: '2026-11-18T00:00:00Z',
  updated_at: '2026-11-18T00:00:00Z',
  graph: {
    inputs: { images: { match: 'source/maps/*.png', min: 1, kind: 'image' } },
    nodes: [{ id: 'resize', op: 'magick.resize', settings: { format: 'jpg', max_px: 512 }, in: { in: { input: 'images' } }, each: 'images', x_custom: { keep: true } }],
    outputs: [{ path: '{images.stem}.jpg', from: { node: 'resize', port: 'out' } }],
    layout: { zoom: 2 },
  },
}

/** The reviewer's case: resize per file of images, second reads resize's result, the output is second's. */
const twoSteps: Transform = {
  ...previews,
  graph: {
    inputs: { images: { match: 'source/maps/*.png', min: 1, kind: 'image' } },
    nodes: [
      { id: 'resize', op: 'magick.resize', settings: { format: 'jpg', max_px: 512 }, in: { in: { input: 'images' } }, each: 'images' },
      { id: 'second', op: 'magick.resize', settings: { format: 'png', max_px: 64 }, in: { in: { node: 'resize', port: 'out' } } },
    ],
    outputs: [{ path: '{images.stem}.jpg', from: { node: 'second', port: 'out' } }],
  },
}

function openEditor(t: Transform = previews) {
  vi.spyOn(tfApi, 'list').mockResolvedValue({ items: [t] })
  vi.spyOn(tfApi, 'bindings').mockResolvedValue({ items: [] })
  vi.spyOn(tfApi, 'providers').mockResolvedValue({ items: providers })
  return wrap(<TransformsTab />, `/admin/transforms?t=${t.id}`)
}

const flowNode = (id: string) => document.querySelector(`.react-flow__node[data-id="${id}"]`) as HTMLElement | null
const json = () => JSON.parse((screen.getByLabelText('Graph') as HTMLTextAreaElement).value)

async function openGraph() {
  fireEvent.click(await screen.findByRole('radio', { name: 'Graph' }))
  await waitFor(() => expect(flowNode('step:resize')).toBeTruthy(), { timeout: 4000 })
}

beforeEach(() => localStorage.clear())
afterEach(() => vi.restoreAllMocks())

describe('Transform editor › Graph', () => {
  it('is a view beside the form, which stays the default', async () => {
    vi.spyOn(tfApi, 'validate').mockResolvedValue({ problems: [] })
    openEditor()
    const form = await screen.findByRole('radio', { name: 'Form' })
    expect(form.getAttribute('aria-checked')).toBe('true')
    expect(screen.getByRole('radio', { name: 'Graph' }).getAttribute('aria-checked')).toBe('false')
    await openGraph()
    // A node per input, step and output, with the step's typed ports.
    expect(flowNode('in:images')).toBeTruthy()
    expect(flowNode('out:0')).toBeTruthy()
    const step = flowNode('step:resize')!
    expect(step.textContent).toContain('magick.resize')
    expect(step.textContent).toContain('per file of images')
    expect(step.querySelector('[data-handleid="in:in"]')).toBeTruthy()
    expect(step.querySelector('[data-handleid="out:out"]')).toBeTruthy()
    // The palette offers the operations, grouped by provider.
    const palette = screen.getByRole('complementary', { name: 'Add to the graph' })
    expect(within(within(palette).getByRole('region', { name: 'magick' })).getByRole('button', { name: /resize/ })).toBeTruthy()
  })

  it('keeps edits across Form, Graph and JSON, and saves no canvas fields', async () => {
    vi.spyOn(tfApi, 'validate').mockResolvedValue({ problems: [] })
    const update = vi.spyOn(tfApi, 'update').mockImplementation(async (_id, body) => ({ ...previews, ...body }))
    openEditor()
    fireEvent.change(await screen.findByLabelText(/^Max px/), { target: { value: '1024' } })

    await openGraph()
    fireEvent.click(flowNode('step:resize')!)
    const panel = await screen.findByRole('complementary', { name: 'Step resize' })
    const maxPx = within(panel).getByLabelText(/^Max px/) as HTMLInputElement
    expect(maxPx.value).toBe('1024')
    fireEvent.change(maxPx, { target: { value: '2048' } })

    // A step added from the palette shows on the canvas and in the panel.
    fireEvent.click(within(screen.getByRole('region', { name: 'magick' })).getByRole('button', { name: /resize/ }))
    await waitFor(() => expect(flowNode('step:resize2')).toBeTruthy())
    expect(screen.getByRole('complementary', { name: 'Step resize2' })).toBeTruthy()

    fireEvent.click(screen.getByRole('radio', { name: 'JSON' }))
    const shown = json()
    expect(shown.nodes[0].settings.max_px).toBe(2048)
    expect(shown.nodes[1]).toEqual({ id: 'resize2', op: 'magick.resize', settings: {}, in: {} })
    expect(shown.nodes[0].x_custom).toEqual({ keep: true })
    expect(shown.layout).toEqual({ zoom: 2 })

    fireEvent.click(screen.getByRole('radio', { name: 'Form' }))
    expect(((await screen.findAllByLabelText(/^Max px/))[0] as HTMLInputElement).value).toBe('2048')
    await openGraph()
    expect(flowNode('step:resize2')).toBeTruthy()

    fireEvent.click(screen.getByRole('button', { name: 'Save' }))
    await waitFor(() => expect(update).toHaveBeenCalled())
    const saved = update.mock.calls[0]![1].graph
    expect(Object.keys(saved).sort()).toEqual(['inputs', 'layout', 'nodes', 'outputs'])
    expect(saved.nodes!.map((n) => Object.keys(n).sort())).toEqual([
      ['each', 'id', 'in', 'op', 'settings', 'x_custom'],
      ['id', 'in', 'op', 'settings'],
    ])
  })

  it('shows the server’s problems on the node and port they name, and jumps to them', async () => {
    vi.spyOn(tfApi, 'validate').mockResolvedValue({
      problems: [
        { path: 'nodes[0].in.in', message: 'kind mismatch: video to image' },
        { path: 'nodes[0].settings', message: 'settings.max_px violates maximum 8192' },
      ],
    })
    openEditor()
    await screen.findByText('2 problems', {}, { timeout: 2000 })
    await openGraph()
    const step = flowNode('step:resize')!
    await waitFor(() => expect(step.querySelector('.tfc-node')!.className).toContain('has-problem'))
    const port = step.querySelector('[data-handleid="in:in"]')!.closest('.tfc-port')!
    expect(port.className).toContain('has-problem')
    expect(port.getAttribute('title')).toBe('kind mismatch: video to image')
    expect(step.textContent).toContain('2 problems')
    // The summary's link selects the node and focuses the field in its panel.
    fireEvent.click(screen.getByRole('button', { name: 'Step 1 (resize) › Settings' }))
    const panel = await screen.findByRole('complementary', { name: 'Step resize' })
    await waitFor(() => expect(document.activeElement).toBe(within(panel).getByLabelText(/^Max px/)))
  })

  it('deletes the selected node with the Delete key; the output it made stays, flagged', async () => {
    vi.spyOn(tfApi, 'validate').mockResolvedValue({ problems: [] })
    openEditor()
    await openGraph()
    fireEvent.click(flowNode('step:resize')!)
    await screen.findByRole('complementary', { name: 'Step resize' })
    act(() => {
      ;(document.activeElement as HTMLElement | null)?.blur()
      fireEvent.keyDown(document.body, { key: 'Delete', code: 'Delete' })
    })
    await waitFor(() => expect(flowNode('step:resize')).toBeNull())
    const out = flowNode('out:0')!
    expect(out.querySelector('.tfc-node')!.className).toContain('has-problem')
    expect(out.querySelector('[data-handleid="from"]')!.closest('.tfc-port')!.getAttribute('title')).toMatch(/Nothing makes this output/)
    fireEvent.click(screen.getByRole('radio', { name: 'JSON' }))
    expect(json().nodes).toEqual([])
    expect(json().outputs).toEqual([{ path: '{images.stem}.jpg' }])
  })

  it('remembers where nodes were put for a saved transform, outside the graph', async () => {
    vi.spyOn(tfApi, 'validate').mockResolvedValue({ problems: [] })
    localStorage.setItem(positionsKey('t1'), JSON.stringify({ 'step:resize': { x: 900, y: 40 } }))
    openEditor()
    await openGraph()
    expect(flowNode('step:resize')!.style.transform).toMatch(/translate\(900px, ?40px\)/)
    fireEvent.click(screen.getByRole('button', { name: /Tidy up/ }))
    expect(localStorage.getItem(positionsKey('t1'))).toBeNull()
    await waitFor(() => expect(flowNode('step:resize')!.style.transform).not.toContain('900px'))
  })

  it('opened and looked at, changes nothing: Save stays off and the JSON is byte for byte the same', async () => {
    vi.spyOn(tfApi, 'validate').mockResolvedValue({ problems: [] })
    openEditor(twoSteps)
    fireEvent.click(await screen.findByRole('radio', { name: 'JSON' }))
    const before = (screen.getByLabelText('Graph') as HTMLTextAreaElement).value
    await openGraph()
    fireEvent.click(flowNode('step:second')!)
    await screen.findByRole('complementary', { name: 'Step second' })
    fireEvent.click(flowNode('out:0')!)
    await screen.findByRole('complementary', { name: 'Output {images.stem}.jpg' })
    fireEvent.click(within(screen.getByRole('complementary', { name: 'Output {images.stem}.jpg' })).getByRole('button', { name: 'Close' }))
    expect((screen.getByRole('button', { name: 'Save' }) as HTMLButtonElement).disabled).toBe(true)
    fireEvent.click(screen.getByRole('radio', { name: 'JSON' }))
    expect((screen.getByLabelText('Graph') as HTMLTextAreaElement).value).toBe(before)
  })

  it('leaves the selection alone when Delete or Backspace is pressed on a button outside the canvas', async () => {
    vi.spyOn(tfApi, 'validate').mockResolvedValue({ problems: [] })
    openEditor(twoSteps)
    await openGraph()
    fireEvent.click(flowNode('step:resize')!)
    const panel = await screen.findByRole('complementary', { name: 'Step resize' })
    const buttons = [
      within(panel).getByRole('button', { name: 'Close' }),
      within(panel).getByRole('button', { name: 'Delete' }),
      within(screen.getByRole('region', { name: 'magick' })).getByRole('button', { name: /resize/ }),
      screen.getByRole('button', { name: /Tidy up/ }),
      screen.getByRole('button', { name: 'Save' }),
      screen.getByRole('button', { name: 'All transforms' }),
    ]
    for (const b of buttons) {
      for (const key of ['Backspace', 'Delete']) {
        act(() => {
          b.focus()
          fireEvent.keyDown(b, { key, code: key })
        })
      }
    }
    await new Promise((r) => setTimeout(r, 50))
    expect(flowNode('step:resize')).toBeTruthy()
    expect(screen.getByRole('complementary', { name: 'Step resize' })).toBeTruthy()
  })

  it('in the panel, has one way to delete, which takes the wires with it, and no Move buttons', async () => {
    vi.spyOn(tfApi, 'validate').mockResolvedValue({ problems: [] })
    openEditor(twoSteps)
    await openGraph()
    fireEvent.click(flowNode('step:resize')!)
    const panel = await screen.findByRole('complementary', { name: 'Step resize' })
    expect(within(panel).queryByRole('button', { name: /Move step/ })).toBeNull()
    expect(within(panel).queryByRole('button', { name: /Remove step/ })).toBeNull()
    fireEvent.click(flowNode('in:images')!)
    const inPanel = await screen.findByRole('complementary', { name: 'Input images' })
    expect(within(inPanel).queryByRole('button', { name: /Remove input/ })).toBeNull()
    fireEvent.click(flowNode('out:0')!)
    const outPanel = await screen.findByRole('complementary', { name: 'Output {images.stem}.jpg' })
    expect(within(outPanel).queryByRole('button', { name: /Remove output/ })).toBeNull()

    fireEvent.click(flowNode('step:resize')!)
    fireEvent.click(within(await screen.findByRole('complementary', { name: 'Step resize' })).getByRole('button', { name: 'Delete' }))
    await waitFor(() => expect(flowNode('step:resize')).toBeNull())
    fireEvent.click(screen.getByRole('radio', { name: 'JSON' }))
    expect(json().nodes).toEqual([{ id: 'second', op: 'magick.resize', settings: { format: 'png', max_px: 64 }, in: {} }])
    // The form keeps its own buttons.
    fireEvent.click(screen.getByRole('radio', { name: 'Form' }))
    expect(await screen.findByRole('button', { name: 'Remove step 1' })).toBeTruthy()
  })

  it('keeps the same step selected when steps are reordered or it is renamed', async () => {
    vi.spyOn(tfApi, 'validate').mockResolvedValue({ problems: [] })
    openEditor(twoSteps)
    await openGraph()
    fireEvent.click(flowNode('step:second')!)
    await screen.findByRole('complementary', { name: 'Step second' })
    fireEvent.click(screen.getByRole('radio', { name: 'Form' }))
    fireEvent.click(await screen.findByRole('button', { name: 'Move step 2 up' }))
    await openGraph()
    let panel = await screen.findByRole('complementary', { name: 'Step second' })
    const name = within(panel).getByLabelText('Step name')
    fireEvent.change(name, { target: { value: 'renamed' } })
    fireEvent.blur(name)
    panel = await screen.findByRole('complementary', { name: 'Step renamed' })
    expect(flowNode('step:renamed')!.className).toContain('selected')
    fireEvent.click(screen.getByRole('radio', { name: 'JSON' }))
    expect(json().nodes.map((n: { id: string }) => n.id)).toEqual(['renamed', 'resize'])
  })

  it('says when the JSON has wiring it can’t show, and keeps it', async () => {
    vi.spyOn(tfApi, 'validate').mockResolvedValue({ problems: [] })
    const odd: Transform = { ...previews, graph: { ...previews.graph, nodes: [{ ...previews.graph.nodes![0]!, in: { in: 'images' } as never }] } }
    openEditor(odd)
    fireEvent.click(await screen.findByRole('radio', { name: 'JSON' }))
    const before = (screen.getByLabelText('Graph') as HTMLTextAreaElement).value
    await openGraph()
    expect(screen.getByRole('note').textContent).toMatch(/wiring the graph can’t show \(nodes\[0\]\.in\.in\)/)
    expect((screen.getByRole('button', { name: 'Save' }) as HTMLButtonElement).disabled).toBe(true)
    fireEvent.click(screen.getByRole('radio', { name: 'JSON' }))
    expect((screen.getByLabelText('Graph') as HTMLTextAreaElement).value).toBe(before)
  })

  describe('one gate for the canvas and its panel', () => {
    const sets: Transform = {
      ...previews,
      graph: {
        inputs: {
          images: { match: 'source/maps/*.png', min: 1, kind: 'image' },
          masks: { match: 'source/masks/*.png', min: 1, kind: 'image' },
          logo: { match: 'logo.png', min: 1, max: 1, kind: 'image' },
        },
        nodes: [{ id: 'resize', op: 'magick.resize', settings: { format: 'jpg', max_px: 512 }, in: { in: { input: 'images' } }, each: 'images' }],
        outputs: [{ path: '{images.stem}.jpg', from: { node: 'resize', port: 'out' } }],
      },
    }

    it('disables what the server would refuse in the panel’s selects, and says why', async () => {
      vi.spyOn(tfApi, 'validate').mockResolvedValue({ problems: [] })
      openEditor(sets)
      await openGraph()
      fireEvent.click(flowNode('step:resize')!)
      const panel = await screen.findByRole('complementary', { name: 'Step resize' })
      const runs = within(panel).getByLabelText('Runs') as HTMLSelectElement
      const opt = (sel: HTMLSelectElement, text: RegExp) => [...sel.options].find((o) => text.test(o.textContent ?? ''))!
      expect(opt(runs, /per file of masks/).disabled).toBe(true)
      expect(opt(runs, /per file of masks/).title).toBe('resize › in: input set requires a set port or each')
      expect(opt(runs, /Once, with all files/).disabled).toBe(true)
      expect(opt(runs, /per file of images/).disabled).toBe(false)
      const reads = within(panel).getByLabelText(/^in \(image\)/) as HTMLSelectElement
      expect([...reads.options].filter((o) => o.disabled)).toEqual([])
      // The Form tab's selects are as they were: nothing disabled.
      fireEvent.click(screen.getByRole('radio', { name: 'Form' }))
      const formRuns = (await screen.findByLabelText('Runs')) as HTMLSelectElement
      expect([...formRuns.options].filter((o) => o.disabled)).toEqual([])
    })

    it('says when an edit changes how a step runs, and Undo puts the graph back', async () => {
      vi.spyOn(tfApi, 'validate').mockResolvedValue({ problems: [] })
      openEditor(sets)
      fireEvent.click(await screen.findByRole('radio', { name: 'JSON' }))
      const before = json()
      await openGraph()
      fireEvent.click(flowNode('step:resize')!)
      const panel = await screen.findByRole('complementary', { name: 'Step resize' })
      const reads = within(panel).getByLabelText(/^in \(image\)/) as HTMLSelectElement
      const logo = [...reads.options].find((o) => /logo/.test(o.textContent ?? ''))!
      fireEvent.change(reads, { target: { value: logo.value } })
      const note = (await screen.findByText('resize now runs once, not per file of images.')).closest('[role="status"]') as HTMLElement
      expect(note).toBeTruthy()
      fireEvent.click(screen.getByRole('radio', { name: 'JSON' }))
      expect(json().nodes[0]).toEqual({ id: 'resize', op: 'magick.resize', settings: { format: 'jpg', max_px: 512 }, in: { in: { input: 'logo' } } })
      await openGraph()
      fireEvent.click(within((screen.getByText(/now runs once/).closest('[role="status"]') as HTMLElement)).getByRole('button', { name: 'Undo' }))
      await waitFor(() => expect(screen.queryByText(/now runs once/)).toBeNull())
      fireEvent.click(screen.getByRole('radio', { name: 'JSON' }))
      expect(json()).toEqual(before)
    })

    it('never offers a result the operation doesn’t have as somewhere to drag from', async () => {
      vi.spyOn(tfApi, 'validate').mockResolvedValue({ problems: [] })
      const odd: Transform = {
        ...sets,
        graph: { ...sets.graph, outputs: [{ path: '{images.stem}.jpg', from: { node: 'resize', port: 'mystery' } }] },
      }
      openEditor(odd)
      await openGraph()
      const handle = flowNode('step:resize')!.querySelector('[data-handleid="out:mystery"]')!
      expect(handle.className).not.toContain('connectable ')
      expect(handle.className).not.toContain('connectablestart')
      expect(flowNode('step:resize')!.querySelector('[data-handleid="out:out"]')!.className).toContain('connectablestart')
    })
  })
})
