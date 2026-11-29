import { useEffect, useId, useMemo, useRef, useState, type FormEvent } from 'react'
import { Link, useNavigate } from 'react-router'
import { isApiError } from '../api/client'
import { scriptName, scriptsApi, type NodeAction, type RevealedItem, type RunPlan, type RunRequest, type ScriptRun } from '../api/scripts'
import { Dialog } from '../components/Dialog'
import { Icon } from '../components/Icon'
import { toast } from '../components/Toast'
import { Button, Spinner } from '../components/ui'
import { formatDateTime } from '../lib/format'
import { copyText } from '../lib/keys'
import { ScriptFieldInput } from './fields'
import {
  initialValues,
  isTerminal,
  newRequestId,
  planGroups,
  problemsOf,
  refusalOf,
  stepHints,
  stepsOf,
  toWire,
  type Refusal,
  type UiValue,
  type UiValues,
} from './runFlow'
import { activeSteps } from './when'
import './scripts.css'

// The run dialog (spec §8 F4): one component for every action. A plain form
// or a wizard (steps, Back and Next, each step checked by the server's
// validate route, steps that apply only for some answers), then, for actions
// that change things, the preview ("This will create 6 folders and 1
// database."), Confirm, progress while it runs, and the result: links to what
// the run made and showed this person, or a plain failure with the run's id to
// give an admin. The server checks everything; the browser's checks are hints.

type Phase =
  | { kind: 'form' }
  | { kind: 'checking' }
  | { kind: 'previewing' }
  | { kind: 'preview'; plan: RunPlan | null; withheld: boolean }
  | { kind: 'running' }
  | { kind: 'done'; run: ScriptRun }
  | { kind: 'failed'; run: ScriptRun; preview: boolean }
  | { kind: 'refused'; refusal: Refusal; retry: (() => void) | null }

/** How often a run is asked about while it runs (exported for tests). */
export const POLL = { first: 400, max: 2000 }

function sleep(ms: number, signal: AbortSignal) {
  return new Promise<void>((resolve, reject) => {
    const t = setTimeout(resolve, ms)
    signal.addEventListener('abort', () => {
      clearTimeout(t)
      reject(new DOMException('Aborted', 'AbortError'))
    })
  })
}

async function waitForRun(run: ScriptRun, signal: AbortSignal): Promise<ScriptRun> {
  let r = run
  let delay = POLL.first
  while (!isTerminal(r.state)) {
    await sleep(delay, signal)
    r = await scriptsApi.getRun(r.id, signal)
    delay = Math.min(POLL.max, delay * 1.5)
  }
  return r
}

const ERROR_FOCUS = '.has-error input, .has-error select, .has-error textarea, .has-error button'

export function RunModal({ nodeId, nodeName, action, onClose }: { nodeId: string; nodeName: string; action: NodeAction; onClose: () => void }) {
  const uid = useId()
  const formId = `${uid}-form`
  const navigate = useNavigate()
  const steps = useMemo(() => stepsOf(action), [action])
  const wizard = steps.length > 1 || !!steps[0]?.title
  const hasFields = steps.some((s) => s.fields.length > 0)
  const preview = action.preview ?? 'none'
  const [values, setValues] = useState<UiValues>(() => initialValues(steps))
  const [serverActive, setServerActive] = useState<number[] | null>(null)
  const wire = toWire(steps, values)
  const active = serverActive ?? activeSteps(steps, wire)
  const [stepIdx, setStepIdx] = useState(() => active[0] ?? 0)
  const [problems, setProblems] = useState<Record<string, string>>({})
  const [formError, setFormError] = useState<string | null>(null)
  const [phase, setPhase] = useState<Phase>({ kind: 'form' })
  const [closing, setClosing] = useState(false)
  const [focusTick, setFocusTick] = useState(0)
  const abort = useRef<AbortController | null>(null)
  const requestId = useRef<string | null>(null)
  const bodyRef = useRef<HTMLDivElement>(null)
  const title = scriptName(action.script, action.title ?? 'a script')

  useEffect(() => () => abort.current?.abort(), [])

  // Focus: the first problem, else the step's first field, else the screen's heading.
  useEffect(() => {
    const root = bodyRef.current
    if (!root || phase.kind === 'checking') return
    const target =
      (phase.kind === 'form' ? (root.querySelector<HTMLElement>(ERROR_FOCUS) ?? root.querySelector<HTMLElement>('[data-autofocus]')) : null) ??
      root.querySelector<HTMLElement>('[data-autofocus]') ??
      root.querySelector<HTMLElement>('[data-heading]')
    target?.focus()
  }, [stepIdx, phase.kind, focusTick])

  const fresh = () => {
    abort.current?.abort()
    const ac = new AbortController()
    abort.current = ac
    return ac
  }

  const showProblems = (list: { field: string; message: string }[]) => {
    const byField: Record<string, string> = {}
    const general: string[] = []
    const known = new Set(steps.flatMap((s) => s.fields.map((f) => f.name)))
    for (const p of list) {
      if (p.field && known.has(p.field)) byField[p.field] ??= p.message
      else general.push(p.message)
    }
    setProblems(byField)
    setFormError(general.length ? general.join(' ') : null)
    // Go to the first step that holds a problem.
    const first = steps.findIndex((s) => s.fields.some((f) => f.name in byField))
    if (first >= 0) setStepIdx(first)
    setPhase({ kind: 'form' })
    setFocusTick((n) => n + 1)
  }

  // A script that stopped on purpose and named the answers to change
  // (std.fail with fields) sends the person back to those answers, with its
  // words beside them, instead of a dead end.
  const backToAnswers = (r: ScriptRun): boolean => {
    const named = scriptFailureFields(r)
    if (named.length === 0) return false
    const known = new Set(steps.flatMap((s) => s.fields.map((f) => f.name)))
    const mine = named.filter((p) => known.has(p.field))
    if (mine.length === 0) return false
    showProblems([...mine, { field: '', message: sentence(r.error!.message) }])
    return true
  }

  const run = async (asPreview: boolean) => {
    const ac = fresh()
    setClosing(false)
    setPhase({ kind: asPreview ? 'previewing' : 'running' })
    const body: RunRequest = { input: toWire(steps, values) }
    if (asPreview) body.preview = true
    else body.request_id = requestId.current ??= newRequestId()
    try {
      let r = await scriptsApi.startRun(nodeId, action.binding_id, action.action, body, ac.signal)
      r = await waitForRun(r, ac.signal)
      if (ac.signal.aborted) return
      if (asPreview) {
        if (r.state === 'succeeded') setPhase({ kind: 'preview', plan: r.plan ?? null, withheld: !!r.plan_withheld || !r.plan })
        else if (!backToAnswers(r)) setPhase({ kind: 'failed', run: r, preview: true })
        return
      }
      requestId.current = null
      if (r.state !== 'succeeded' && backToAnswers(r)) return
      setPhase(r.state === 'succeeded' ? { kind: 'done', run: r } : { kind: 'failed', run: r, preview: false })
    } catch (e) {
      if (ac.signal.aborted || (e as Error)?.name === 'AbortError') return
      const ps = problemsOf(e)
      if (ps) return showProblems(ps)
      const refusal = refusalOf(e)
      setPhase({ kind: 'refused', refusal, retry: refusal.retry ? () => void run(asPreview) : null })
    }
  }

  // An action with nothing to ask and a preview to show opens on its preview.
  const started = useRef(false)
  useEffect(() => {
    if (started.current || hasFields || preview !== 'available') return
    started.current = true
    void run(true)
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [])

  const finishSteps = () => {
    if (preview === 'available') return void run(true)
    if (preview === 'withheld') return setPhase({ kind: 'preview', plan: null, withheld: true })
    return void run(false)
  }

  const next = async (e?: FormEvent) => {
    e?.preventDefault()
    if (phase.kind !== 'form') return
    const step = steps[stepIdx]!
    const hints = stepHints(step, values)
    if (Object.keys(hints).length > 0) {
      setProblems(hints)
      setFormError(null)
      setFocusTick((n) => n + 1)
      return
    }
    setProblems({})
    setFormError(null)
    let now = active
    if (step.fields.length > 0) {
      const ac = fresh()
      setPhase({ kind: 'checking' })
      try {
        const r = await scriptsApi.validate(nodeId, action.binding_id, action.action, { input: toWire(steps, values, stepIdx), step: stepIdx }, ac.signal)
        if (ac.signal.aborted) return
        if (!r.ok || r.problems?.length) {
          if (r.problems?.length) return showProblems(r.problems)
        }
        if (Array.isArray(r.active_steps)) {
          // The server decides which steps apply; indexes it can't mean are ignored.
          const valid = r.active_steps.filter((i) => Number.isInteger(i) && i >= 0 && i < steps.length)
          if (valid.includes(stepIdx)) {
            setServerActive(valid)
            now = valid
          }
        }
      } catch (err) {
        if (ac.signal.aborted || (err as Error)?.name === 'AbortError') return
        const ps = problemsOf(err)
        if (ps) return showProblems(ps)
        if (isApiError(err) && (err.status === 403 || err.status === 503)) {
          setPhase({ kind: 'refused', refusal: refusalOf(err), retry: null })
          return
        }
        // Anything else (the check didn't answer): the run checks everything again.
      }
      setPhase({ kind: 'form' })
    }
    const after = now.find((i) => i > stepIdx)
    if (after !== undefined) {
      setStepIdx(after)
      return
    }
    finishSteps()
  }

  const back = () => {
    abort.current?.abort()
    const before = [...active].reverse().find((i) => i < stepIdx)
    if (phase.kind !== 'form' && phase.kind !== 'checking') {
      // From the preview or a result: back to the last step.
      setPhase({ kind: 'form' })
      return
    }
    if (before !== undefined) setStepIdx(before)
  }

  const setValue = (name: string, v: UiValue) => {
    setValues((cur) => ({ ...cur, [name]: v }))
    setServerActive(null)
    if (problems[name])
      setProblems((cur) => {
        const rest = { ...cur }
        delete rest[name]
        return rest
      })
  }

  const requestClose = () => {
    if (phase.kind === 'running') {
      setClosing(true)
      return
    }
    abort.current?.abort()
    onClose()
  }

  const step = steps[stepIdx]!
  const position = active.indexOf(stepIdx)
  const isLastStep = active.every((i) => i <= stepIdx)
  const showReview = preview !== 'none'
  const primaryLabel = !isLastStep ? 'Next' : showReview ? 'Review' : action.label
  const statusText =
    phase.kind === 'checking'
      ? 'Checking…'
      : phase.kind === 'previewing'
        ? 'Working out what this will do…'
        : phase.kind === 'running'
          ? `Running “${action.label}”…`
          : phase.kind === 'done'
            ? 'Done.'
            : phase.kind === 'failed'
              ? 'That didn’t work.'
              : wizard && phase.kind === 'form'
                ? `Step ${position + 1} of ${active.length + (showReview ? 1 : 0)}${step.title ? `: ${step.title}` : ''}`
                : ''

  const inForm = phase.kind === 'form' || phase.kind === 'checking'
  const canGoBack = inForm ? active.some((i) => i < stepIdx) : (phase.kind === 'preview' || phase.kind === 'failed' || phase.kind === 'refused') && hasFields

  return (
    <Dialog
      open
      onClose={requestClose}
      size={wizard || steps.some((s) => s.fields.some((f) => f.type === 'address')) ? 'l' : 'm'}
      className="sv-run"
      title={action.label}
      description={
        <span className="sv-from" title={action.script ? `${action.script.source}/${action.script.path}` : undefined}>
          <Icon name="code" size={13} />
          <span>
            From the script “{title}” · on “{nodeName}”
          </span>
        </span>
      }
      footer={
        <Footer
          phase={phase}
          formId={formId}
          primaryLabel={primaryLabel}
          canGoBack={canGoBack}
          onBack={back}
          onClose={requestClose}
          onConfirm={() => void run(false)}
          onOpen={(id) => {
            onClose()
            navigate(`/n/${encodeURIComponent(id)}`)
          }}
          hasFields={hasFields}
        />
      }
    >
      <div ref={bodyRef} className="sv-body">
        <div className="sr-only" aria-live="polite">
          {statusText}
        </div>
        {closing && (
          <div className="sv-closing" role="alertdialog" aria-labelledby={`${uid}-closing`}>
            <p id={`${uid}-closing`}>Close now? The action may stop part way: a change it was making is finished first, and what it already made stays.</p>
            <div className="sv-closing-actions">
              <Button size="s" onClick={() => setClosing(false)} data-autofocus>
                Keep waiting
              </Button>
              <Button
                size="s"
                variant="danger-ghost"
                onClick={() => {
                  abort.current?.abort()
                  onClose()
                }}
              >
                Close anyway
              </Button>
            </div>
          </div>
        )}
        {inForm && (
          <>
            {wizard && <Progress steps={steps} active={active} current={stepIdx} review={showReview} />}
            <form id={formId} onSubmit={next} noValidate className="sv-form" aria-label={step.title || action.label}>
              {(step.title || step.description) && (
                <div className="sv-step-head">
                  {step.title && (
                    <h3 className="sv-step-title" tabIndex={-1} data-heading>
                      {step.title}
                    </h3>
                  )}
                  {step.description && <p className="muted">{step.description}</p>}
                </div>
              )}
              {!hasFields && <p>Run “{action.label}” on “{nodeName}”?</p>}
              {step.fields.map((f, i) => (
                <ScriptFieldInput
                  key={`${stepIdx}-${f.name}`}
                  field={f}
                  value={values[f.name]}
                  onChange={(v) => setValue(f.name, v)}
                  error={problems[f.name] ?? null}
                  id={`${uid}-${f.name}`}
                  ctx={{ nodeId, nodeName }}
                  autoFocus={i === 0}
                />
              ))}
              {isLastStep && action.confirm && !showReview && <p className="sv-confirm-text">{action.confirm}</p>}
              {isLastStep && preview === 'available' && <p className="field-hint">{REVIEW_FIRST}</p>}
              {formError && (
                <p className="form-error" role="alert">
                  {formError}
                </p>
              )}
            </form>
          </>
        )}
        {(phase.kind === 'previewing' || phase.kind === 'running') && (
          <div className="sv-working">
            <Spinner size={22} />
            <p tabIndex={-1} data-heading>
              {phase.kind === 'previewing' ? 'Working out what this will do…' : `Running “${action.label}”…`}
            </p>
            {phase.kind === 'running' && <p className="muted">You can keep this open; it usually takes a few seconds.</p>}
          </div>
        )}
        {phase.kind === 'preview' && wizard && <Progress steps={steps} active={active} current={-1} review />}
        {phase.kind === 'preview' && <PreviewScreen plan={phase.plan} withheld={phase.withheld} confirm={action.confirm} label={action.label} />}
        {phase.kind === 'done' && <DoneScreen run={phase.run} onOpen={onClose} label={action.label} nodeName={nodeName} />}
        {phase.kind === 'failed' && <FailedScreen run={phase.run} preview={phase.preview} />}
        {phase.kind === 'refused' && (
          <div className="sv-result is-refused" role="alert">
            <Icon name={phase.refusal.kind === 'busy' || phase.refusal.kind === 'in_flight' ? 'clock' : 'alert'} size={22} />
            <div>
              <h3 className="sv-result-title" tabIndex={-1} data-heading>
                {phase.refusal.kind === 'busy' ? 'Busy' : phase.refusal.kind === 'in_flight' ? 'Already running' : 'Can’t run this'}
              </h3>
              <p>{phase.refusal.message}</p>
              {phase.retry && (
                <Button icon="refresh" onClick={phase.retry} data-autofocus>
                  Try again
                </Button>
              )}
            </div>
          </div>
        )}
      </div>
    </Dialog>
  )
}

function Progress({ steps, active, current, review }: { steps: ReturnType<typeof stepsOf>; active: number[]; current: number; review: boolean }) {
  // current -1: the review, after every step.
  const at = current < 0 ? active.length : active.indexOf(current)
  return (
    <ol className="sv-steps" aria-label="Steps">
      {active.map((i, n) => (
        <li key={i} className={n < at ? 'is-done' : n === at ? 'is-on' : ''} aria-current={n === at ? 'step' : undefined}>
          <span className="sv-step-dot" aria-hidden="true">
            {n < at ? <Icon name="check" size={12} strokeWidth={2.2} /> : n + 1}
          </span>
          <span className="sv-step-name">{steps[i]!.title || `Step ${n + 1}`}</span>
        </li>
      ))}
      {review && (
        <li className={at === active.length ? 'is-on' : ''} aria-current={at === active.length ? 'step' : undefined}>
          <span className="sv-step-dot" aria-hidden="true">
            {active.length + 1}
          </span>
          <span className="sv-step-name">Review</span>
        </li>
      )}
    </ol>
  )
}

// Item 4 (external review 2026-11): a preview is a rehearsal, not a promise.
// Confirming runs the action again, for real, and the drive checks
// everything again then; that run is what counts. No new mechanism.
const CONFIRM_RERUNS =
  'Nothing has changed yet. Confirming runs the action again, for real: the drive checks everything again then, so the result can differ from this preview if anything changed meanwhile.'
const REVIEW_FIRST = 'Next you’ll see what it would do, before anything changes. Confirming there runs it again for real, and the result can differ from what you were shown.'

function PreviewScreen({ plan, withheld, confirm, label }: { plan: RunPlan | null; withheld: boolean; confirm?: string; label: string }) {
  if (withheld || !plan) {
    return (
      <div className="sv-preview">
        <h3 className="sv-preview-sentence" tabIndex={-1} data-heading>
          Ready to run “{label}”.
        </h3>
        <p className="muted">
          This action can read things you can’t see, so what it will do is shown only to admins. When you confirm, it runs and tells you when it’s done.
        </p>
        {confirm && <p className="sv-confirm-text">{confirm}</p>}
      </div>
    )
  }
  const groups = planGroups(plan)
  return (
    <div className="sv-preview">
      <h3 className="sv-preview-sentence" tabIndex={-1} data-heading>
        {plan.sentence || (plan.items.length === 0 ? 'This won’t change anything.' : 'Here is what this will do.')}
      </h3>
      {groups.map((g) => (
        <section key={g.title} className={`sv-plan-group ${g.tone === 'warn' ? 'is-warn' : ''}`} aria-label={g.title}>
          <h4>
            {g.title} <span className="sv-plan-count">{g.items.length}</span>
          </h4>
          <ul>
            {g.items.map((it) => (
              <li key={it.seq}>
                <span>{it.text}</span>
                {it.via && <span className="sv-via"> · through {it.via.split('#')[1] ?? it.via}</span>}
              </li>
            ))}
          </ul>
        </section>
      ))}
      {confirm && <p className="sv-confirm-text">{confirm}</p>}
      <p className="field-hint">{CONFIRM_RERUNS}</p>
    </div>
  )
}

function RevealedList({ items, onOpen }: { items: RevealedItem[]; onOpen: () => void }) {
  if (items.length === 0) return null
  return (
    <ul className="sv-revealed" aria-label="What it made">
      {items.map((r) =>
        r.kind === 'link' || r.url ? (
          <li key={r.id} className="sv-revealed-link">
            <Icon name="link" size={16} />
            <span className="sv-revealed-name">{r.name}</span>
            {r.url && (
              <>
                <code className="sv-url">{r.url}</code>
                <Button size="s" icon="copy" onClick={() => void copyText(r.url!).then((ok) => toast(ok ? 'Link copied' : 'Couldn’t copy the link', { tone: ok ? 'neutral' : 'danger' }))}>
                  Copy link
                </Button>
              </>
            )}
          </li>
        ) : (
          <li key={r.id}>
            <Icon name={r.kind === 'file' ? 'file' : r.kind === 'database' ? 'sheet' : 'folder'} size={16} />
            <Link to={`/n/${encodeURIComponent(r.id)}`} onClick={onOpen} className="sv-revealed-name">
              {r.name}
            </Link>
          </li>
        ),
      )}
    </ul>
  )
}

/** The answers a deliberate failure (std.fail) names: its "field:<name>" entries. */
export function scriptFailureFields(r: ScriptRun): { field: string; message: string }[] {
  if (r.error?.code !== 'script_failed' || !r.error.fields) return []
  return Object.entries(r.error.fields)
    .filter(([k, v]) => k.startsWith('field:') && typeof v === 'string' && v.trim())
    .map(([k, v]) => ({ field: k.slice('field:'.length), message: sentence(v) }))
}

function sentence(words: string): string {
  const w = words.trim()
  return w.charAt(0).toUpperCase() + w.slice(1) + (/[.!?]$/.test(w) ? '' : '.')
}

/** One line of a structured result: a name and its value, a link when the value is one. */
export interface ResultItem {
  name: string
  text: string
  url?: string
}

const ISO_TIME = /^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}(:\d{2}(\.\d+)?)?(Z|[+-]\d{2}:?\d{2})$/

/**
 * A result made of named lists or values ({ moved = {...}, trashed = {...} })
 * read as lines: "Moved: Hero". A web address becomes a link to copy, a
 * timestamp a date; empty lists and anything nested deeper are left out.
 */
export function resultItems(result: unknown): ResultItem[] {
  if (!result || typeof result !== 'object' || Array.isArray(result)) return []
  const out: ResultItem[] = []
  for (const [k, v] of Object.entries(result as Record<string, unknown>)) {
    const key = k.replace(/[_-]+/g, ' ').trim()
    const name = key ? key[0]!.toUpperCase() + key.slice(1) : k
    if (typeof v === 'string' && /^https?:\/\/\S+$/.test(v.trim())) out.push({ name, text: v.trim(), url: v.trim() })
    else if (typeof v === 'string' && ISO_TIME.test(v.trim())) out.push({ name, text: formatDateTime(v.trim()) })
    else if (typeof v === 'string' || typeof v === 'number' || typeof v === 'boolean') {
      if (String(v).trim()) out.push({ name, text: String(v) })
    } else if (Array.isArray(v) && v.length > 0 && v.every((x) => typeof x === 'string' || typeof x === 'number')) {
      out.push({ name, text: v.join(', ') })
    }
    if (out.length >= 8) break
  }
  return out
}

export function resultLines(result: unknown): string[] {
  return resultItems(result).map((i) => `${i.name}: ${i.text}`)
}

function DoneScreen({ run, onOpen, label, nodeName }: { run: ScriptRun; onOpen: () => void; label: string; nodeName: string }) {
  const said = !run.result_withheld && typeof run.result === 'string' && run.result.trim() ? run.result : null
  const lines = run.result_withheld ? [] : resultItems(run.result)
  const made = run.revealed?.length ?? 0
  return (
    <div className="sv-result is-done">
      <Icon name="check-circle" size={22} />
      <div>
        <h3 className="sv-result-title" tabIndex={-1} data-heading>
          Done.
        </h3>
        {said ? (
          <p>{said}</p>
        ) : (
          <p className="muted">
            “{label}” finished on “{nodeName}”{made > 0 ? '. Here is what it made:' : '.'}
          </p>
        )}
        {lines.length > 0 && (
          <ul className="sv-result-lines" aria-label="What it did">
            {lines.map((l) =>
              l.url ? (
                <li key={l.name} className="sv-result-link">
                  <span>{l.name}:</span> <code className="sv-url">{l.url}</code>{' '}
                  <Button size="s" icon="copy" onClick={() => void copyText(l.url!).then((ok) => toast(ok ? 'Link copied' : 'Couldn’t copy the link', { tone: ok ? 'neutral' : 'danger' }))}>
                    Copy link
                  </Button>
                </li>
              ) : (
                <li key={l.name}>
                  {l.name}: {l.text}
                </li>
              ),
            )}
          </ul>
        )}
        <RevealedList items={run.revealed ?? []} onOpen={onOpen} />
      </div>
    </div>
  )
}

function FailedScreen({ run, preview }: { run: ScriptRun; preview: boolean }) {
  const words = run.error?.message || 'The action failed; an admin can see why.'
  // The script stopped on purpose and said why: its words are the answer, not a fault to report.
  const deliberate = run.error?.code === 'script_failed'
  return (
    <div className="sv-result is-failed" role="alert">
      <Icon name="alert" size={22} />
      <div>
        <h3 className="sv-result-title" tabIndex={-1} data-heading>
          {deliberate ? 'It can’t go ahead' : preview ? 'The preview didn’t work' : 'That didn’t work'}
        </h3>
        <p>{sentence(words)}</p>
        <p className="sv-run-id">
          {deliberate ? 'Run id' : 'If you ask an admin, give them this run id'}: <code>{run.id}</code>{' '}
          <Button size="s" variant="ghost" icon="copy" onClick={() => void copyText(run.id).then((ok) => toast(ok ? 'Run id copied' : 'Couldn’t copy the run id', { tone: ok ? 'neutral' : 'danger' }))}>
            Copy
          </Button>
        </p>
      </div>
    </div>
  )
}

function Footer({
  phase,
  formId,
  primaryLabel,
  canGoBack,
  onBack,
  onClose,
  onConfirm,
  onOpen,
  hasFields,
}: {
  phase: Phase
  formId: string
  primaryLabel: string
  canGoBack: boolean
  onBack: () => void
  onClose: () => void
  onConfirm: () => void
  onOpen: (id: string) => void
  hasFields: boolean
}) {
  const back = canGoBack && (
    <Button variant="ghost" icon="chevron-left" onClick={onBack} className="dialog-footer-start">
      {phase.kind === 'failed' ? 'Change answers' : 'Back'}
    </Button>
  )
  switch (phase.kind) {
    case 'form':
    case 'checking':
      return (
        <>
          {back}
          <Button onClick={onClose}>Cancel</Button>
          <Button type="submit" form={formId} variant="primary" busy={phase.kind === 'checking'}>
            {primaryLabel}
          </Button>
        </>
      )
    case 'previewing':
    case 'running':
      return <Button onClick={onClose}>{phase.kind === 'running' ? 'Close…' : 'Cancel'}</Button>
    case 'preview':
      return (
        <>
          {back}
          <Button onClick={onClose}>Cancel</Button>
          <Button variant="primary" icon="check" onClick={onConfirm} data-autofocus>
            Confirm
          </Button>
        </>
      )
    case 'done': {
      const first = (phase.run.revealed ?? []).find((r) => r.kind !== 'link' && !r.url && r.kind !== 'file')
      return (
        <>
          <Button onClick={onClose} variant={first ? 'secondary' : 'primary'}>
            Close
          </Button>
          {first && (
            <Button variant="primary" icon="arrow-right" onClick={() => onOpen(first.id)}>
              Open “{first.name}”
            </Button>
          )}
        </>
      )
    }
    case 'failed':
      return (
        <>
          {hasFields && back}
          <Button variant="primary" onClick={onClose}>
            Close
          </Button>
        </>
      )
    case 'refused':
      return (
        <>
          {back}
          <Button variant="primary" onClick={onClose}>
            Close
          </Button>
        </>
      )
  }
}
