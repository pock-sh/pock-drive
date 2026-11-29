import { lazy, Suspense, useEffect, useMemo, useRef, useState, type ReactNode } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Link } from 'react-router'
import { errorMessage, isApiError } from '../../api/client'
import { brokenBindingsOf, rulesUsingTransform, problemsOf, tfApi, tfKeys, type Binding, type Graph, type GraphInput, type GraphNode, type GraphOutput, type Problem, type Transform } from '../../api/transforms'
import { ConfirmDialog, Dialog } from '../../components/Dialog'
import { Icon } from '../../components/Icon'
import { toast } from '../../components/Toast'
import { Badge, Button, Field, IconButton, Segmented, Select, Spinner, TextInput } from '../../components/ui'
import { useDebounced } from '../../lib/debounce'
import { plural } from '../../lib/format'
import type { TransformRuleReference } from '../../api/types'
import { settingKeyOf } from '../../lib/schemaForm'
import type { CanvasNode, PanelTools } from '../../lib/transformCanvas'
import { remapProblems, whereProblem } from '../../lib/transformProblems'
import {
  INPUT_KINDS,
  addInput,
  addNode,
  addOutput,
  changeOp,
  describeProblemPath,
  fieldIdFor,
  graphText,
  inputsOf,
  isSetInput,
  moveNode,
  nodesOf,
  outputsOf,
  parseGraphText,
  parseRefKey,
  problemsAt,
  refKey,
  removeInput,
  removeNode,
  removeOutput,
  renameInput,
  renameNode,
  setInput,
  setNode,
  setOutput,
  sourcesFor,
  stepOutputs,
  templateVariables,
  dedicatedProviders,
  outputMode,
  outputPathProblem,
  plainProblem,
  probeSources,
  upstreamSetPorts,
  withOutputMode,
  type OpInfo,
  type OutputMode,
  type Source,
} from '../../lib/transformGraph'
import type { CanvasMemory, CanvasReveal } from './TransformCanvas'
import { ClassBadge, ProblemText, SettingsFields, useOps } from './TransformsShared'

export const EMPTY_GRAPH: Graph = { inputs: {}, nodes: [], outputs: [] }

// The graph view brings React Flow; it loads when someone opens it.
const TransformCanvas = lazy(() => import('./TransformCanvas'))

type Tab = 'form' | 'graph' | 'json'

/**
 * One transform: a form generated from the operations' schemas, a graph of
 * nodes and wires, and the raw JSON, three views of the same graph object. Checked against the server as you
 * type (POST /transforms/validate), problems placed beside the field they name.
 */
export function TransformEditor({
  transform,
  seed,
  bindings,
  onClose,
  onSaved,
  onDuplicate,
}: {
  /** The saved transform; null for a new one. */
  transform: Transform | null
  /** A new transform's starting point (Duplicate). */
  seed?: { name: string; graph: Graph }
  bindings: readonly Binding[]
  onClose: () => void
  onSaved: (t: Transform) => void
  onDuplicate: (seed: { name: string; graph: Graph }) => void
}) {
  const qc = useQueryClient()
  const { providers, ops } = useOps()
  const start = transform ?? { name: seed?.name ?? '', graph: seed?.graph ?? EMPTY_GRAPH }
  const [name, setName] = useState(start.name)
  const [graph, setGraphState] = useState<Graph>(start.graph)
  const [text, setText] = useState(() => graphText(start.graph))
  const [textError, setTextError] = useState<string | null>(null)
  const [tab, setTab] = useState<Tab>('form')
  const [saveProblems, setSaveProblems] = useState<Problem[] | null>(null)
  const [broken, setBroken] = useState<string[] | null>(null)
  const [saveError, setSaveError] = useState<string | null>(null)
  const [confirmLeave, setConfirmLeave] = useState(false)
  const [deleting, setDeleting] = useState(false)
  const pendingFocus = useRef<string | null>(null)
  const [reveal, setReveal] = useState<CanvasReveal | null>(null)
  const canvasMemory = useRef<CanvasMemory | null>(null)

  const [conflictRules, setConflictRules] = useState<TransformRuleReference[] | null>(null)
  const usedBy = transform ? bindings.filter((b) => b.transform_id === transform.id) : []
  const dirty = !transform || name !== transform.name || graphText(graph) !== graphText(transform.graph)

  /** A form edit: the JSON follows, reformatted. */
  const setGraph = (g: Graph) => {
    setGraphState(g)
    setText(graphText(g))
    setTextError(null)
    setSaveProblems(null)
    setBroken(null)
  }
  /** A JSON edit: the form follows once it parses; the text stays as typed. */
  const onText = (t: string) => {
    setText(t)
    const r = parseGraphText(t)
    if ('error' in r) setTextError(r.error)
    else {
      setTextError(null)
      setGraphState(r.graph)
      setSaveProblems(null)
      setBroken(null)
    }
  }

  // Live validation, debounced; the last answer stays up while the next is asked.
  const checked = useDebounced(graph, 400)
  const checkedText = useMemo(() => JSON.stringify(checked), [checked])
  const validation = useQuery({
    queryKey: ['transforms', 'validate', checkedText],
    queryFn: async ({ signal }) => ({ ...(await tfApi.validate(checked, signal)), graph: checked }),
    placeholderData: (prev) => prev,
    retry: false,
    staleTime: 60_000,
  })
  const checking = validation.isFetching || checked !== graph
  // An answer about an earlier version (the next check is on its way) follows its steps and outputs if they moved.
  const shownAnswer = validation.data
  const problems = useMemo(
    () => saveProblems ?? (shownAnswer ? remapProblems(shownAnswer.problems ?? [], shownAnswer.graph, graph) : []),
    [saveProblems, shownAnswer, graph],
  )

  const save = useMutation({
    mutationFn: () => (transform ? tfApi.update(transform.id, { name: name.trim(), graph }) : tfApi.create({ name: name.trim(), graph })),
    onSuccess: (t) => {
      void qc.invalidateQueries({ queryKey: tfKeys.list })
      setSaveError(null)
      toast(transform ? `Saved “${t.name}”` : `Created “${t.name}”`)
      onSaved(t)
    },
    onError: (e) => {
      const p = problemsOf(e)
      const b = brokenBindingsOf(e)
      setSaveProblems(p)
      setBroken(b)
      setSaveError(
        b
          ? null
          : p
            ? 'Fix the problems below, then save again.'
            : isApiError(e) && e.status === 409
              ? `Another transform is already called “${name.trim()}”.`
              : `Couldn’t save. ${errorMessage(e)}`,
      )
    },
  })

  const remove = useMutation({
    mutationFn: () => tfApi.remove(transform!.id),
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: tfKeys.list })
      toast(`Deleted “${transform!.name}”`)
      onClose()
    },
    onError: (e) => {
      const rules = rulesUsingTransform(e)
      if (rules) setConflictRules(rules)
      else toast(`Couldn’t delete. ${errorMessage(e)}`, { tone: 'danger' })
    },
  })

  // Jump to a problem's field: switch to the form (or, on the graph, select its node), then focus it once it's there.
  const jump = (p: Problem) => {
    const id = fieldIdFor(p.path, settingKeyOf(p.message))
    if (tab === 'graph') {
      const w = whereProblem(p.path, graph)
      if (!w) return
      pendingFocus.current = id
      setReveal((r) => ({ ...w, n: (r?.n ?? 0) + 1 }))
      requestAnimationFrame(focusPending)
      return
    }
    if (!id) return
    pendingFocus.current = id
    if (tab !== 'form') setTab('form')
    else focusPending()
  }
  const focusPending = () => {
    const id = pendingFocus.current
    if (!id) return
    const el = document.getElementById(id)
    if (el) {
      pendingFocus.current = null
      el.scrollIntoView({ block: 'center' })
      el.focus()
    }
  }
  useEffect(focusPending, [tab])

  /** The side panel for a node on the graph: the form's own fields for it. */
  const panel = (n: CanvasNode, tools?: PanelTools) => {
    if (n.kind === 'input') return <InputRow name={n.name} input={n.data as GraphInput} graph={graph} onChange={setGraph} problems={problems} inPanel />
    if (n.kind === 'step')
      return (
        <ol className="tf-steps">
          <StepCard index={n.index} node={n.data as GraphNode} graph={graph} onChange={setGraph} ops={ops} problems={problems} inPanel tools={tools} />
        </ol>
      )
    return <OutputRow index={n.index} output={n.data as GraphOutput} graph={graph} onChange={setGraph} ops={ops} problems={problems} inPanel tools={tools} />
  }

  const canSave = !!name.trim() && !textError && dirty && !save.isPending
  const leave = () => (dirty && transform ? setConfirmLeave(true) : onClose())

  return (
    <div className="tf-editor">
      <div className="tf-editor-bar">
        <Button variant="ghost" icon="chevron-left" onClick={leave}>
          All transforms
        </Button>
        <span className="panel-bar-gap" />
        {transform && (
          <>
            <Button icon="copy" onClick={() => onDuplicate({ name: `${name.trim() || transform.name} copy`, graph })}>
              Duplicate
            </Button>
            <Button variant="danger-ghost" icon="trash" onClick={() => setDeleting(true)}>
              Delete
            </Button>
          </>
        )}
        <Button variant="primary" icon="check" busy={save.isPending} disabled={!canSave} onClick={() => save.mutate()}>
          {transform ? 'Save' : 'Create'}
        </Button>
      </div>

      <div className="tf-editor-head">
        <Field label="Name" htmlFor="tf-name" hint={transform ? <>Used by {plural(usedBy.length, 'rule')}. Renaming it changes no file.</> : 'What it makes, e.g. “Texture previews”.'}>
          <TextInput id="tf-name" value={name} onChange={(e) => setName(e.target.value)} maxLength={120} className="tf-name-input" autoFocus={!transform} />
        </Field>
        {transform && (
          <div className="tf-editor-meta">
            <ClassBadge cls={transform.class} />
          </div>
        )}
      </div>

      {saveError && (
        <p className="form-error" role="alert">
          {saveError}
        </p>
      )}
      {broken && <BrokenRules ids={broken} bindings={bindings} />}

      <ProblemSummary
        problems={problems}
        graph={graph}
        checking={checking}
        failed={validation.isError ? validation.error : null}
        textError={textError}
        onJump={jump}
        canJump={(p) => (tab === 'graph' ? !!whereProblem(p.path, graph) : !!fieldIdFor(p.path, settingKeyOf(p.message)))}
      />

      <div className="tf-tabs">
        <Segmented
          label="Edit as"
          value={tab}
          onChange={setTab}
          options={[
            { value: 'form', label: 'Form', disabled: !!textError, title: textError ? 'Fix the JSON first' : 'Form' },
            { value: 'graph', label: 'Graph', disabled: !!textError, title: textError ? 'Fix the JSON first' : 'Graph: steps as nodes and wires' },
            { value: 'json', label: 'JSON' },
          ]}
        />
      </div>

      {tab === 'form' ? (
        providers.isPending ? (
          <Spinner label="Loading operations" />
        ) : (
          <GraphForm graph={graph} onChange={setGraph} ops={ops} problems={problems} />
        )
      ) : tab === 'graph' ? (
        providers.isPending ? (
          <Spinner label="Loading operations" />
        ) : (
          <Suspense fallback={<Spinner label="Loading the graph view" />}>
            <TransformCanvas
              graph={graph}
              onChange={setGraph}
              ops={ops}
              problems={problems}
              transformId={transform?.id ?? null}
              memory={canvasMemory}
              reveal={reveal}
              onPanel={focusPending}
              renderPanel={panel}
            />
          </Suspense>
        )
      ) : (
        <div className="field">
          <label className="field-label" htmlFor="tf-json">
            Graph
          </label>
          <textarea
            id="tf-json"
            className="input tf-json"
            value={text}
            onChange={(e) => onText(e.target.value)}
            spellCheck={false}
            autoCapitalize="off"
            autoCorrect="off"
            rows={Math.min(40, Math.max(14, text.split('\n').length + 1))}
            aria-invalid={!!textError || undefined}
            aria-describedby="tf-json-hint"
          />
          {textError ? (
            <div className="field-error" role="alert" id="tf-json-hint">
              {textError}
            </div>
          ) : (
            <div className="field-hint" id="tf-json-hint">
              The same graph as the form and the graph view. Fields they don’t show are kept. Reference: <Link to="/docs/api#transforms-management">Transforms (management)</Link>.
            </div>
          )}
        </div>
      )}

      <ConfirmDialog
        open={confirmLeave}
        onClose={() => setConfirmLeave(false)}
        title="Discard your changes?"
        confirmLabel="Discard"
        danger
        onConfirm={() => {
          setConfirmLeave(false)
          onClose()
        }}
      >
        <p>Your changes to “{transform?.name}” haven’t been saved.</p>
      </ConfirmDialog>
      {deleting && transform && (
        <DeleteTransformDialog transform={transform} usedBy={conflictRules ?? usedBy} inUse={conflictRules !== null || usedBy.length > 0} busy={remove.isPending} onClose={() => { setDeleting(false); setConflictRules(null) }} onConfirm={() => remove.mutate()} />
      )}
    </div>
  )
}

function DeleteTransformDialog({ transform, usedBy, inUse, busy, onClose, onConfirm }: { transform: Transform; usedBy: TransformRuleReference[]; inUse: boolean; busy: boolean; onClose: () => void; onConfirm: () => void }) {
  if (inUse)
    return (
      <Dialog open onClose={onClose} title={`“${transform.name}” is in use`} size="s" footer={<Button onClick={onClose}>Close</Button>}>
        <div className="form-stack">
          <p>
            {usedBy.length <= 1 ? 'A rule uses it' : `${usedBy.length} rules use it`}. Delete those rules, or point them at another transform, before deleting
            it.
          </p>
          <ul className="tf-rule-refs">
            {usedBy.map((b) => (
              <li key={b.id}>
                <strong>{b.folder_name}</strong> <span className="muted">on</span> {b.anchor_path}
              </li>
            ))}
          </ul>
        </div>
      </Dialog>
    )
  return (
    <ConfirmDialog open onClose={onClose} title={`Delete “${transform.name}”?`} confirmLabel="Delete transform" danger busy={busy} onConfirm={onConfirm}>
      <p>No rule uses it, so no generated folder changes. This can’t be undone.</p>
    </ConfirmDialog>
  )
}

function BrokenRules({ ids, bindings }: { ids: string[]; bindings: readonly Binding[] }) {
  return (
    <div className="tf-note is-danger" role="alert">
      <p>
        <strong>Not saved: this would break {plural(ids.length, 'rule')}.</strong> They name a step this version removes, or set a setting it no longer allows.
        Change those rules first, or keep the steps they use.
      </p>
      <ul className="tf-rule-refs">
        {ids.map((id) => {
          const b = bindings.find((x) => x.id === id)
          return (
            <li key={id}>
              {b ? (
                <>
                  <strong>{b.folder_name}</strong> <span className="muted">on</span> <span>{b.anchor_path}</span>
                </>
              ) : (
                <code>{id}</code>
              )}
            </li>
          )
        })}
      </ul>
    </div>
  )
}

function ProblemSummary({
  problems,
  graph,
  checking,
  failed,
  textError,
  onJump,
  canJump,
}: {
  problems: readonly Problem[]
  graph: Graph
  checking: boolean
  failed: unknown
  textError: string | null
  onJump: (p: Problem) => void
  canJump: (p: Problem) => boolean
}) {
  if (textError) return null
  if (failed)
    return (
      <p className="tf-check is-warn" role="status">
        <Icon name="alert" size={15} /> Couldn’t check the graph: {errorMessage(failed)}
      </p>
    )
  if (!problems.length)
    return (
      <p className="tf-check" role="status">
        {checking ? <Spinner size={14} /> : <Icon name="check" size={15} />} {checking ? 'Checking…' : 'No problems found.'}
      </p>
    )
  return (
    <div className="tf-check is-bad" role="status" aria-live="polite">
      <p>
        <Icon name="alert" size={15} /> <strong>{plural(problems.length, 'problem')}</strong>
        {checking && <span className="muted"> · checking…</span>}
      </p>
      <ul>
        {problems.map((p, i) => (
          <li key={i}>
            <button type="button" className="tf-link" onClick={() => onJump(p)} disabled={!canJump(p)}>
              {describeProblemPath(p.path, graph)}
            </button>
            : {plainProblem(p.message)}
          </li>
        ))}
      </ul>
    </div>
  )
}

/** The structured form: Made from (inputs), Steps (nodes, in order), Outputs. */
export function GraphForm({ graph, onChange, ops, problems }: { graph: Graph; onChange: (g: Graph) => void; ops: Map<string, OpInfo>; problems: readonly Problem[] }) {
  return (
    <div className="tf-form">
      <InputsSection graph={graph} onChange={onChange} problems={problems} />
      <StepsSection graph={graph} onChange={onChange} ops={ops} problems={problems} />
      <OutputsSection graph={graph} onChange={onChange} ops={ops} problems={problems} />
    </div>
  )
}

function SectionHead({ title, lede, action }: { title: string; lede: ReactNode; action?: ReactNode }) {
  return (
    <div className="panel-bar tf-section-bar">
      <div>
        <h2 className="section-h">{title}</h2>
        <p className="section-lede">{lede}</p>
      </div>
      <span className="panel-bar-gap" />
      {action}
    </div>
  )
}

function InputsSection({ graph, onChange, problems }: { graph: Graph; onChange: (g: Graph) => void; problems: readonly Problem[] }) {
  const inputs = inputsOf(graph)
  return (
    <section className="tf-section" aria-labelledby="tf-sec-inputs">
      <SectionHead
        title="Made from"
        lede={
          <>
            The files of each item it reads, relative to the item. <code>*</code> matches within one folder, <code>**</code> any depth, <code>{'{png,jpg}'}</code>{' '}
            either. Leave “at most” empty for any number of files.
          </>
        }
        action={
          <Button size="s" icon="plus" onClick={() => onChange(addInput(graph).graph)}>
            Add input
          </Button>
        }
      />
      <span id="tf-sec-inputs" className="sr-only">
        Made from
      </span>
      {inputs.length === 0 ? (
        <p className="muted tf-none">Nothing yet. Add the files each item must have.</p>
      ) : (
        <div className="tf-rows">
          {inputs.map(([key, input]) => (
            <InputRow key={key} name={key} input={input} graph={graph} onChange={onChange} problems={problems} />
          ))}
        </div>
      )}
    </section>
  )
}

/** `inPanel`: shown in the graph view's side panel, whose own Delete removes the input (and its wires). */
function InputRow({ name, input, graph, onChange, problems, inPanel }: { name: string; input: GraphInput; graph: Graph; onChange: (g: Graph) => void; problems: readonly Problem[]; inPanel?: boolean }) {
  const [draft, setDraft] = useState(name)
  const [nameError, setNameError] = useState<string | null>(null)
  useEffect(() => setDraft(name), [name])
  const commit = () => {
    const to = draft.trim()
    if (to === name) return setNameError(null)
    if (!/^[A-Za-z_][A-Za-z0-9_-]*$/.test(to)) return setNameError('Letters, digits, - and _; start with a letter.')
    if (graph.inputs && to in graph.inputs) return setNameError('Another input has this name.')
    setNameError(null)
    onChange(renameInput(graph, name, to))
  }
  const set = (patch: Partial<GraphInput>) => {
    const next: GraphInput = { ...input, ...patch }
    for (const k of Object.keys(patch) as (keyof GraphInput)[]) if (patch[k] === undefined) delete next[k]
    onChange(setInput(graph, name, next))
  }
  const base = `tf-in-${name}`
  const rowProblems = problemsAt(problems, `inputs.${name}`).concat(problemsAt(problems, `inputs.${name}.min`), problemsAt(problems, `inputs.${name}.max`))
  return (
    <div className="tf-row tf-input-row" role="group" aria-label={`Input ${name}`}>
      <Field label="Name" htmlFor={`${base}-name`} error={nameError}>
        <TextInput
          id={`${base}-name`}
          value={draft}
          onChange={(e) => setDraft(e.target.value)}
          onBlur={commit}
          onKeyDown={(e) => e.key === 'Enter' && (e.preventDefault(), commit())}
          className="tf-mono"
        />
      </Field>
      <Field label="Files" htmlFor={`${base}-match`} error={problemsAt(problems, `inputs.${name}.match`).map((p) => p.message).join(' ') || null}>
        <TextInput id={`${base}-match`} value={input.match ?? ''} onChange={(e) => set({ match: e.target.value })} placeholder="source/*.png" className="tf-mono" />
      </Field>
      <Field label="At least" htmlFor={`${base}-min`}>
        <TextInput id={`${base}-min`} type="number" min={0} step={1} value={input.min ?? ''} onChange={(e) => set({ min: e.target.value === '' ? undefined : Number(e.target.value) })} placeholder="0" />
      </Field>
      <Field label="At most" htmlFor={`${base}-max`}>
        <TextInput id={`${base}-max`} type="number" min={1} step={1} value={input.max ?? ''} onChange={(e) => set({ max: e.target.value === '' ? undefined : Number(e.target.value) })} placeholder="Any" />
      </Field>
      <Field label="Kind" htmlFor={`${base}-kind`} error={problemsAt(problems, `inputs.${name}.kind`).map((p) => p.message).join(' ') || null}>
        <Select id={`${base}-kind`} value={input.kind || 'any'} onChange={(e) => set({ kind: e.target.value === 'any' ? undefined : e.target.value })}>
          {INPUT_KINDS.map((k) => (
            <option key={k} value={k}>
              {k}
            </option>
          ))}
          {input.kind && !(INPUT_KINDS as readonly string[]).includes(input.kind) && <option value={input.kind}>{input.kind}</option>}
        </Select>
      </Field>
      {!inPanel && (
        <div className="tf-row-act">
          <IconButton icon="trash" label={`Remove input ${name}`} size={16} onClick={() => onChange(removeInput(graph, name))} />
        </div>
      )}
      <div className="tf-row-foot">
        <span className="muted">{isSetInput(input) ? 'Many files: a step can run once per file.' : 'One file.'}</span>
        <ProblemText problems={rowProblems} />
      </div>
    </div>
  )
}

function StepsSection({ graph, onChange, ops, problems }: { graph: Graph; onChange: (g: Graph) => void; ops: Map<string, OpInfo>; problems: readonly Problem[] }) {
  const nodes = nodesOf(graph)
  const first = [...ops.values()].find((o) => o.available) ?? [...ops.values()][0]
  const dedicated = dedicatedProviders(graph, ops)
  const sectionProblems = problemsAt(problems, 'nodes')
  const tooMany = dedicated.length > 1 && !sectionProblems.some((p) => /dedicated/.test(p.message))
  return (
    <section className="tf-section">
      <SectionHead
        title="Steps"
        lede="What it does to those files, in order. A step reads inputs or the results of steps above it."
        action={
          <Button size="s" icon="plus" onClick={() => onChange(addNode(graph, first, ops))} disabled={!ops.size} title={ops.size ? undefined : 'No provider is registered'}>
            Add step
          </Button>
        }
      />
      {(tooMany || sectionProblems.length > 0) && (
        <div className="field-error tf-section-problem" role="alert">
          {sectionProblems.map((p, i) => (
            <span key={i} className="tf-problem-line">
              {plainProblem(p.message)}
              {/dedicated/.test(p.message) && dedicated.length > 1 && ` These steps use ${dedicated.join(' and ')}.`}
            </span>
          ))}
          {tooMany && (
            <span className="tf-problem-line">
              {plainProblem('a graph can use only one dedicated provider')} These steps use {dedicated.join(' and ')}.
            </span>
          )}
        </div>
      )}
      {nodes.length === 0 ? (
        <p className="muted tf-none">No steps yet.</p>
      ) : (
        <ol className="tf-steps">
          {nodes.map((n, i) => (
            <StepCard key={i} index={i} node={n} graph={graph} onChange={onChange} ops={ops} problems={problems} />
          ))}
        </ol>
      )}
    </section>
  )
}

function OpOptions({ ops }: { ops: Map<string, OpInfo> }) {
  const byProvider = new Map<string, OpInfo[]>()
  for (const op of ops.values()) byProvider.set(op.provider, [...(byProvider.get(op.provider) ?? []), op])
  return (
    <>
      {[...byProvider].map(([p, list]) => (
        <optgroup key={p} label={p}>
          {list.map((op) => (
            <option key={op.id} value={op.id}>
              {op.id}
              {op.available ? '' : ' (unavailable)'}
            </option>
          ))}
        </optgroup>
      ))}
    </>
  )
}

/**
 * `inPanel`: shown in the graph view's side panel, where the canvas orders steps and its Delete removes one (and its wires).
 * `tools`: the canvas's own wiring, `each` and rename, which refuse what the canvas would; refused choices are disabled.
 */
function StepCard({ index, node, graph, onChange, ops, problems, inPanel, tools }: { index: number; node: GraphNode; graph: Graph; onChange: (g: Graph) => void; ops: Map<string, OpInfo>; problems: readonly Problem[]; inPanel?: boolean; tools?: PanelTools }) {
  const op = ops.get(node.op)
  const base = `tf-node-${index}`
  const at = (p: string) => problemsAt(problems, `nodes[${index}]${p}`)
  const [draft, setDraft] = useState(node.id)
  const [idError, setIdError] = useState<string | null>(null)
  useEffect(() => setDraft(node.id), [node.id])
  const commitId = () => {
    const to = draft.trim()
    if (to === node.id) return setIdError(null)
    if (!to) return setIdError('A step needs a name.')
    if (nodesOf(graph).some((n) => n.id === to)) return setIdError('Another step has this name.')
    setIdError(null)
    if (tools) tools.rename(to)
    else onChange(renameNode(graph, node.id, to))
  }
  const set = (next: GraphNode) => onChange(setNode(graph, index, next))
  const sources = sourcesFor(graph, index, ops)
  const sets = inputsOf(graph).filter(([, i]) => isSetInput(i))
  const upstream = upstreamSetPorts(graph, index, ops)
  const count = nodesOf(graph).length
  const ports = op?.inputs ?? []
  const unknownPorts = Object.keys(node.in ?? {}).filter((k) => !ports.some((p) => p.name === k))
  /** In the graph view's panel: a Runs choice the canvas would refuse is disabled, with the reason. */
  const refused = (each: string) => {
    if (!tools || each === (node.each ?? '')) return {}
    const why = tools.eachRefusal(each || undefined)
    return why ? { disabled: true, title: why } : {}
  }
  return (
    <li className="tf-step" aria-label={`Step ${index + 1}: ${node.id}`}>
      <div className="tf-step-head">
        {!inPanel && (
          <span className="tf-step-num" aria-hidden="true">
            {index + 1}
          </span>
        )}
        <Field label="Step name" htmlFor={`${base}-id`} error={idError || at('.id').map((p) => p.message).join(' ') || null}>
          <TextInput
            id={`${base}-id`}
            value={draft}
            onChange={(e) => setDraft(e.target.value)}
            onBlur={commitId}
            onKeyDown={(e) => e.key === 'Enter' && (e.preventDefault(), commitId())}
            className="tf-mono"
          />
        </Field>
        <Field label="Operation" htmlFor={`${base}-op`} error={at('.op').concat(at('')).map((p) => p.message).join(' ') || null}>
          <Select id={`${base}-op`} value={node.op} onChange={(e) => set(changeOp(node, ops.get(e.target.value)))}>
            {!op && <option value={node.op}>{node.op ? `${node.op} (unknown)` : 'Choose…'}</option>}
            <OpOptions ops={ops} />
          </Select>
        </Field>
        {!inPanel && (
          <div className="tf-step-act">
            <IconButton icon="chevron-up" label={`Move step ${index + 1} up`} size={16} disabled={index === 0} onClick={() => onChange(moveNode(graph, index, -1))} />
            <IconButton icon="chevron-down" label={`Move step ${index + 1} down`} size={16} disabled={index === count - 1} onClick={() => onChange(moveNode(graph, index, 1))} />
            <IconButton icon="trash" label={`Remove step ${index + 1}`} size={16} onClick={() => onChange(removeNode(graph, index))} />
          </div>
        )}
      </div>
      {op && (
        <p className="tf-step-meta">
          <ClassBadge cls={op.class} /> {op.provider} · up to {op.timeout_seconds} s{!op.available && <Badge tone="danger">Provider unavailable</Badge>}
        </p>
      )}
      <div className="tf-step-body">
        <div className="tf-step-col">
          <h3 className="tf-sub">Reads</h3>
          {ports.map((port) => (
            <Field
              key={port.name}
              label={`${port.name} (${port.set ? `${port.kind || 'any'} files` : port.kind || 'any'})`}
              htmlFor={`${base}-in-${port.name}`}
              error={at(`.in.${port.name}`).map((p) => p.message).join(' ') || null}
            >
              <WireSelect
                id={`${base}-in-${port.name}`}
                sources={sources}
                value={refKey(node.in?.[port.name])}
                refusal={tools && ((ref) => tools.refusal(`in:${port.name}`, ref ?? null))}
                onChange={(ref) => {
                  if (tools) return tools.wire(`in:${port.name}`, ref ?? null)
                  const ins = { ...(node.in ?? {}) }
                  if (ref) ins[port.name] = ref
                  else delete ins[port.name]
                  set({ ...node, in: ins })
                }}
              />
            </Field>
          ))}
          {unknownPorts.map((k) => (
            <p key={k} className="tf-extra">
              <span>
                <code>{k}</code> <span className="muted">isn’t a port of this operation</span>
              </span>
              <IconButton
                icon="x"
                label={`Remove ${k}`}
                size={15}
                onClick={() => {
                  const ins = { ...(node.in ?? {}) }
                  delete ins[k]
                  set({ ...node, in: ins })
                }}
              />
            </p>
          ))}
          <Field
            label="Runs"
            htmlFor={`${base}-each`}
            hint="Once per file gives each file its own result, so changing one file rebuilds only its outputs."
            error={at('.each').map((p) => p.message).join(' ') || null}
          >
            <Select id={`${base}-each`} value={node.each ?? ''} onChange={(e) => {
              if (tools) return tools.setEach(e.target.value || undefined)
              const next = { ...node }
              if (e.target.value) next.each = e.target.value
              else delete next.each
              set(next)
            }}>
              <option value="" {...refused('')}>Once, with all files together</option>
              {sets.length > 0 && (
                <optgroup label="Made from">
                  {sets.map(([k]) => (
                    <option key={k} value={k} {...refused(k)}>
                      Once per file of {k}
                    </option>
                  ))}
                </optgroup>
              )}
              {upstream.length > 0 && (
                <optgroup label="Earlier steps">
                  {upstream.map((u) => (
                    <option key={u.value} value={u.value} {...refused(u.value)}>
                      {u.label}
                    </option>
                  ))}
                </optgroup>
              )}
              {node.each && !sets.some(([k]) => k === node.each) && !upstream.some((u) => u.value === node.each) && (
                <option value={node.each}>Once per {node.each} (not a set here)</option>
              )}
            </Select>
          </Field>
        </div>
        <div className="tf-step-col">
          <h3 className="tf-sub">Settings</h3>
          <SettingsFields schema={op?.settings} values={node.settings} onChange={(s) => set({ ...node, settings: s })} idPrefix={`${base}-set`} problems={problems.filter((p) => p.path === `nodes[${index}].settings` || p.path.startsWith(`nodes[${index}].settings.`))} />
        </div>
      </div>
    </li>
  )
}

/** `refusal`: why a source can't be chosen (the graph view's panel); such options are disabled, the reason as their title. */
function WireSelect({ id, sources, value, onChange, refusal }: { id: string; sources: Source[]; value: string; onChange: (ref: ReturnType<typeof parseRefKey>) => void; refusal?: (ref: ReturnType<typeof parseRefKey>) => string | null }) {
  const groups = ['Made from', 'Earlier steps'] as const
  const known = sources.some((s) => s.key === value)
  const why = (key: string) => {
    const r = refusal && key !== value ? refusal(parseRefKey(key)) : null
    return r ? { disabled: true, title: r } : {}
  }
  return (
    <Select id={id} value={value} onChange={(e) => onChange(parseRefKey(e.target.value))}>
      <option value="">Not connected</option>
      {groups.map((g) => {
        const list = sources.filter((s) => s.group === g)
        return list.length ? (
          <optgroup key={g} label={g}>
            {list.map((s) => (
              <option key={s.key} value={s.key} {...why(s.key)}>
                {s.label}
              </option>
            ))}
          </optgroup>
        ) : null
      })}
      {value && !known && <option value={value}>{value.replace(/^(input|node):/, '')} (not available here)</option>}
    </Select>
  )
}

const OUTPUT_MODE_NOTE: Record<OutputMode, string> = {
  declared: 'Listed before anything runs.',
  open: 'Listed once the step has run.',
  probed: 'Names come first from a quick step; files are made when opened.',
}

function OutputsSection({ graph, onChange, ops, problems }: { graph: Graph; onChange: (g: Graph) => void; ops: Map<string, OpInfo>; problems: readonly Problem[] }) {
  const outputs = outputsOf(graph)
  return (
    <section className="tf-section">
      <SectionHead
        title="Outputs"
        lede="The files the generated folder lists. Name them here, list whatever a step made, or let a quick step name them. A step that runs once per file needs a name made from that file."
        action={
          <Button size="s" icon="plus" onClick={() => onChange(addOutput(graph, ops))}>
            Add output
          </Button>
        }
      />
      {outputs.length === 0 ? (
        <p className="muted tf-none">No outputs yet: the folder would be empty.</p>
      ) : (
        <div className="tf-rows">
          {outputs.map((o, i) => (
            <OutputRow key={i} index={i} output={o} graph={graph} onChange={onChange} ops={ops} problems={problems} />
          ))}
        </div>
      )}
    </section>
  )
}

/** One output: how its files are named, its path, the step that makes it, and the probe that names them. */
/** `inPanel`: shown in the graph view's side panel, whose own Delete removes the output; `tools`: its wiring, as in StepCard. */
function OutputRow({ index: i, output: o, graph, onChange, ops, problems, inPanel, tools }: { index: number; output: GraphOutput; graph: Graph; onChange: (g: Graph) => void; ops: Map<string, OpInfo>; problems: readonly Problem[]; inPanel?: boolean; tools?: PanelTools }) {
  const from = stepOutputs(graph, ops)
  const probes = probeSources(graph, ops)
  const vars = templateVariables(graph, o)
  const pathId = `tf-out-${i}-path`
  const insert = (token: string) => {
    const el = document.getElementById(pathId) as HTMLInputElement | null
    const s = el?.selectionStart ?? o.path.length
    const e = el?.selectionEnd ?? o.path.length
    onChange(setOutput(graph, i, { ...o, path: o.path.slice(0, s) + token + o.path.slice(e) }))
    requestAnimationFrame(() => {
      el?.focus()
      el?.setSelectionRange(s + token.length, s + token.length)
    })
  }
  const mode = outputMode(o)
  // The local check says the same as the server's path problems, naming this transform's input.
  const local = outputPathProblem(graph, o)
  const pathProblems = local ? [local] : problemsAt(problems, `outputs[${i}].path`).map((p) => plainProblem(p.message))
  const fromProblems = problemsAt(problems, `outputs[${i}].from`).concat(problemsAt(problems, `outputs[${i}]`)).map((p) => plainProblem(p.message))
  const probeProblems = problemsAt(problems, `outputs[${i}].probe`).map((p) => plainProblem(p.message))
  const refused = (handle: 'from' | 'probe', key: string, current: string) => {
    const r = parseRefKey(key)
    const why = tools && key !== current && r && 'node' in r ? tools.refusal(handle, r) : null
    return why ? { disabled: true, title: why } : {}
  }
  const fromKey = o.from ? refKey(o.from) : ''
  const probeKey = o.probe?.node ? refKey(o.probe as { node: string; port: string }) : ''
  return (
    <div className="tf-row tf-output-row" role="group" aria-label={`Output ${i + 1}`}>
      <div className="tf-row-head">
        <Segmented<OutputMode>
          label={`Output ${i + 1} names`}
          value={mode}
          onChange={(m) => onChange(setOutput(graph, i, withOutputMode(graph, o, m, ops)))}
          options={[
            { value: 'declared', label: 'Named here' },
            { value: 'open', label: 'Whatever it makes' },
            { value: 'probed', label: 'Named by a step' },
          ]}
        />
        <span className="muted tf-mode-note">{OUTPUT_MODE_NOTE[mode]}</span>
      </div>
      <Field
        label={mode === 'declared' ? 'Path' : 'Folder'}
        htmlFor={pathId}
        hint={mode === 'probed' && !vars.input ? 'Empty lists the files at the top of the generated folder.' : undefined}
        error={pathProblems.join(' ') || null}
      >
        <TextInput
          id={pathId}
          value={o.path ?? ''}
          onChange={(e) => onChange(setOutput(graph, i, { ...o, path: e.target.value }))}
          placeholder={mode === 'declared' ? '{images.stem}.jpg' : vars.input ? `{${vars.input}.stem}/` : mode === 'open' ? '*' : ''}
          className="tf-mono"
        />
      </Field>
      <Field label="Made by" htmlFor={`tf-out-${i}-from`} error={fromProblems.join(' ') || null}>
        <Select
          id={`tf-out-${i}-from`}
          value={o.from ? refKey(o.from) : ''}
          onChange={(e) => {
            const r = parseRefKey(e.target.value)
            if (tools && r && 'node' in r) return tools.wire('from', r)
            const next = { ...o }
            if (r && 'node' in r) next.from = { ...(o.from ?? {}), node: r.node, port: r.port }
            else delete next.from
            onChange(setOutput(graph, i, next))
          }}
        >
          <option value="">Choose a step…</option>
          {from.map((s) => (
            <option key={s.key} value={s.key} {...refused('from', s.key, fromKey)}>
              {s.label}
            </option>
          ))}
          {o.from && !from.some((s) => s.key === refKey(o.from)) && <option value={refKey(o.from)}>{`${o.from.node} → ${o.from.port} (not available)`}</option>}
        </Select>
      </Field>
      {!inPanel && (
        <div className="tf-row-act">
          <IconButton icon="trash" label={`Remove output ${i + 1}`} size={16} onClick={() => onChange(removeOutput(graph, i))} />
        </div>
      )}
      {mode === 'probed' && (
        <div className="tf-row-wide">
        <Field
          label="Names from"
          htmlFor={`tf-out-${i}-probe`}
          hint="A step that runs while you wait, reads only the item’s files, and gives a JSON list of names."
          error={probeProblems.join(' ') || null}
        >
          <Select
            id={`tf-out-${i}-probe`}
            value={o.probe?.node ? refKey(o.probe as { node: string; port: string }) : ''}
            onChange={(e) => {
              const r = parseRefKey(e.target.value)
              if (tools && r && 'node' in r) return tools.wire('probe', r)
              const next = { ...o }
              next.probe = r && 'node' in r ? r : { node: '', port: 'list' }
              onChange(setOutput(graph, i, next))
            }}
          >
            <option value="">Choose a step…</option>
            {probes.map((s) => (
              <option key={s.key} value={s.key} {...refused('probe', s.key, probeKey)}>
                {s.label}
              </option>
            ))}
            {o.probe?.node && !probes.some((s) => s.key === refKey(o.probe as { node: string; port: string })) && (
              <option value={refKey(o.probe as { node: string; port: string })}>{`${o.probe.node} → ${o.probe.port} (can’t name files)`}</option>
            )}
          </Select>
        </Field>
        </div>
      )}
      <div className="tf-row-foot tf-vars">
        {vars.input ? (
          <>
            <span className="muted">{mode === 'declared' ? `One per file of ${vars.input}.` : `A folder per file of ${vars.input}.`} Insert:</span>
            {vars.vars.map((v) => (
              <button key={v.token} type="button" className="chip-btn tf-var" title={v.means} onClick={() => insert(v.token)}>
                <code>{v.token}</code>
              </button>
            ))}
          </>
        ) : mode === 'declared' ? (
          <span className="muted">
            Made once per item: use a fixed name, like <code>preview.jpg</code>.
          </span>
        ) : mode === 'open' ? (
          <span className="muted">
            Made once per item: <code>*</code> lists whatever the step made.
          </span>
        ) : null}
      </div>
    </div>
  )
}
