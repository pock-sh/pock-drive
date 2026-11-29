import { useEffect, useState, type ReactNode } from 'react'
import { useQuery } from '@tanstack/react-query'
import { Link } from 'react-router'
import { useNode } from '../../api/queries'
import { isForbidden, tfApi, tfKeys, type JsonSchema, type Problem, type RunClass, type RunState } from '../../api/transforms'
import { Badge, EmptyState, ErrorState, Field, IconButton, Select, Spinner, TextInput } from '../../components/ui'
import { describeField, extraKeys, fieldText, formatValue, parseFieldValue, schemaFields, settingKeyOf, settingMessage, type SchemaField } from '../../lib/schemaForm'
import { operationsById } from '../../lib/transformGraph'
import { useSession } from '../../lib/session'

// Pieces the transforms admin screens share: the data they all read, the
// settings form generated from an operation's schema, and their badges.

export function useProviders() {
  return useQuery({ queryKey: tfKeys.providers, queryFn: ({ signal }) => tfApi.providers(signal), retry: false })
}

export function useOps() {
  const providers = useProviders()
  return { providers, ops: operationsById(providers.data?.items) }
}

export function useTransforms() {
  return useQuery({ queryKey: tfKeys.list, queryFn: ({ signal }) => tfApi.list(signal), retry: false })
}

export function useBindings(enabled = true) {
  return useQuery({ queryKey: tfKeys.bindings, enabled, queryFn: ({ signal }) => tfApi.bindings(signal), retry: false })
}

/** The load states every screen shows the same way; 403 means this account can't manage transforms. */
export function LoadState({ query, label, children }: { query: { isPending: boolean; isError: boolean; error: unknown; refetch: () => unknown }; label: string; children: () => ReactNode }) {
  if (query.isPending) return <Spinner label={label} />
  if (query.isError) return isForbidden(query.error) ? <Forbidden /> : <ErrorState error={query.error} onRetry={() => void query.refetch()} />
  return <>{children()}</>
}

export function Forbidden() {
  return (
    <EmptyState icon="lock" title="You can’t manage transforms">
      Transforms and their rules are for admins and for people an admin has allowed to manage them (Admin › People).
    </EmptyState>
  )
}

/** A folder as one path, from the drive's root: "/Sandbox/library". */
export function useFolderPath(id: string | null | undefined): { path: string | null; missing: boolean; pending: boolean } {
  const { me } = useSession()
  const q = useNode(id)
  if (!id) return { path: null, missing: false, pending: false }
  if (q.isPending) return { path: null, missing: false, pending: true }
  if (!q.data) return { path: null, missing: true, pending: false }
  const names = [...q.data.path, { id: q.data.node.id, name: q.data.node.name }].filter((p) => p.id !== me.root_id).map((p) => p.name)
  return { path: `/${names.join('/')}`, missing: false, pending: false }
}

export function FolderPath({ id, link }: { id: string; link?: boolean }) {
  const { path, missing, pending } = useFolderPath(id)
  if (pending) return <span className="muted">…</span>
  if (missing) return <span className="muted" title={id}>A folder you can’t open</span>
  return link ? (
    <Link to={`/f/${id}`} className="tf-path">
      {path}
    </Link>
  ) : (
    <span className="tf-path">{path}</span>
  )
}

/** How a transform's files get made, in the words the screens use. */
export const CLASS_WORDS: Record<string, string> = { inline: 'While you wait', job: 'In the queue', dedicated: 'On a dedicated worker' }

/** One sentence on what a run class means for a reader. */
export function classMeaning(cls: RunClass): string {
  if (cls === 'inline') return 'Each file is made while the reader waits, usually in seconds.'
  if (cls === 'dedicated') return 'Each file is made by a queued job on a worker set up only for its provider; it can take minutes.'
  return 'Each file is made by a queued job that can take minutes.'
}

export function ClassBadge({ cls }: { cls: RunClass }) {
  return (
    <Badge title={`${classMeaning(cls)} (run class: ${cls})`} tone={cls === 'inline' ? 'neutral' : 'accent'} icon={cls === 'inline' ? undefined : 'clock'}>
      {CLASS_WORDS[cls] ?? cls}
    </Badge>
  )
}

/** A titled group of fields on the rule and freeze forms. */
export function RuleSection({ title, lede, children }: { title: string; lede?: ReactNode; children: ReactNode }) {
  return (
    <fieldset className="tf-fieldset">
      <legend className="section-h">{title}</legend>
      {lede && <p className="section-lede">{lede}</p>}
      <div className="form-stack">{children}</div>
    </fieldset>
  )
}

const STATE_WORDS: Record<RunState, string> = { queued: 'Queued', running: 'Running', done: 'Done', failed: 'Failed', cancelled: 'Cancelled' }

export function RunStateBadge({ state }: { state: RunState }) {
  const tone = state === 'failed' ? 'danger' : state === 'running' || state === 'queued' ? 'accent' : state === 'cancelled' ? 'warn' : 'neutral'
  return (
    <Badge tone={tone} icon={state === 'failed' ? 'alert' : state === 'done' ? 'check' : state === 'running' ? 'refresh' : undefined}>
      {STATE_WORDS[state] ?? state}
    </Badge>
  )
}

/** "1.8 s", "2 min 4 s"; null until it has both ends. */
export function formatDuration(ms: number | null | undefined): string {
  if (ms === null || ms === undefined || !Number.isFinite(ms) || ms < 0) return '—'
  if (ms < 1000) return `${Math.round(ms)} ms`
  const s = ms / 1000
  if (s < 60) return `${s < 10 ? s.toFixed(1) : Math.round(s)} s`
  const m = Math.floor(s / 60)
  if (m < 60) return `${m} min ${Math.round(s - m * 60)} s`
  return `${Math.floor(m / 60)} h ${m % 60} min`
}

export function spanMs(from: string | null | undefined, to: string | null | undefined, now = Date.now()): number | null {
  if (!from) return null
  const a = Date.parse(from)
  const b = to ? Date.parse(to) : now
  return Number.isFinite(a) && Number.isFinite(b) ? b - a : null
}

export function ProblemText({ problems }: { problems: readonly Problem[] }) {
  if (!problems.length) return null
  return (
    <div className="field-error" role="alert">
      {problems.map((p, i) => (
        <span key={i} className="tf-problem-line">
          {p.message}
        </span>
      ))}
    </div>
  )
}

/**
 * The settings of one step as form fields generated from its operation's
 * schema. Empty fields aren't stored: the placeholder shows what applies then
 * (the schema default, or for a rule the transform's own value). Keys the
 * schema doesn't declare are kept and listed so they can be removed.
 */
export function SettingsFields({
  schema,
  values,
  inherited,
  inheritedFrom = 'default',
  onChange,
  idPrefix,
  problems = [],
}: {
  schema: JsonSchema | null | undefined
  values: Record<string, unknown> | undefined
  /** What applies when a field is empty, besides the schema default. */
  inherited?: Record<string, unknown>
  inheritedFrom?: string
  onChange: (next: Record<string, unknown>) => void
  idPrefix: string
  /** Problems on these settings; each goes next to the field its message names. */
  problems?: readonly Problem[]
}) {
  const fields = schemaFields(schema)
  const v = values ?? {}
  const extras = extraKeys(schema, v)
  const placed = new Set<Problem>()
  const at = (key: string) =>
    problems.filter((p) => {
      // A transform's own step: nodes[i].settings.<key>; a rule's override: settings.<step id>.<key>.
      const hit = p.path.endsWith(`.settings.${key}`) || (p.path.startsWith('settings.') && p.path.endsWith(`.${key}`)) || settingKeyOf(p.message) === key
      if (hit) placed.add(p)
      return hit
    })
  const set = (key: string, value: unknown) => {
    const next = { ...v }
    if (value === undefined) delete next[key]
    else next[key] = value
    onChange(next)
  }
  const rendered = fields.map((f) => (
    <SettingField
      key={f.key}
      field={f}
      id={`${idPrefix}-${f.key}`}
      value={v[f.key]}
      inherited={inherited && f.key in inherited ? { value: inherited[f.key], from: inheritedFrom } : undefined}
      problems={at(f.key)}
      onChange={(x) => set(f.key, x)}
    />
  ))
  const rest = problems.filter((p) => !placed.has(p))
  if (!fields.length && !extras.length && !rest.length) return <p className="muted tf-none">This operation has no settings.</p>
  return (
    <div className="tf-settings">
      {rendered}
      {extras.map((k) => (
        <div key={k} className="tf-extra">
          <span>
            <code>{k}</code> = <code>{formatValue(v[k])}</code> <span className="muted">isn’t one of this operation’s settings</span>
          </span>
          <IconButton icon="x" label={`Remove ${k}`} size={15} onClick={() => set(k, undefined)} />
        </div>
      ))}
      {rest.length > 0 && <ProblemText problems={rest} />}
    </div>
  )
}

function SettingField({
  field: f,
  id,
  value,
  inherited,
  problems,
  onChange,
}: {
  field: SchemaField
  id: string
  value: unknown
  inherited?: { value: unknown; from: string }
  problems: Problem[]
  onChange: (v: unknown) => void
}) {
  const fallback = inherited ? `${formatValue(inherited.value)} (${inherited.from})` : f.default !== undefined ? `${formatValue(f.default)} (default)` : ''
  const [text, setText] = useState(() => fieldText(f, value))
  const [local, setLocal] = useState<string | null>(null)
  // Follow changes made elsewhere (the JSON tab), without fighting the typing.
  useEffect(() => {
    const p = parseFieldValue(f, text)
    const cur = 'value' in p ? p.value : undefined
    if (JSON.stringify(cur) !== JSON.stringify(value)) {
      setText(fieldText(f, value))
      setLocal(null)
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [value])
  const error = problems.map((p) => settingMessage(p.message)).join(' ') || local
  const required = f.required && f.default === undefined && !inherited
  const label = `${f.label}${required ? ' (required)' : ''}`
  const hint = (
    <>
      {describeField(f, { required: false })}
      {f.description ? ` ${f.description}` : ''} <code className="tf-key">{f.key}</code>
    </>
  )
  if (f.kind === 'enum' || f.kind === 'boolean') {
    const options = f.kind === 'boolean' ? [true, false] : (f.options ?? [])
    const idx = options.findIndex((o) => JSON.stringify(o) === JSON.stringify(value))
    return (
      <Field label={label} htmlFor={id} hint={hint} error={error || null}>
        <Select id={id} value={value === undefined ? '' : String(idx)} onChange={(e) => onChange(e.target.value === '' ? undefined : options[Number(e.target.value)])} aria-invalid={!!error || undefined}>
          <option value="">{fallback ? `Use ${fallback}` : 'Choose…'}</option>
          {options.map((o, i) => (
            <option key={i} value={String(i)}>
              {f.kind === 'boolean' ? (o ? 'Yes' : 'No') : formatValue(o)}
            </option>
          ))}
          {value !== undefined && idx < 0 && <option value="">{formatValue(value)} (not allowed)</option>}
        </Select>
      </Field>
    )
  }
  return (
    <Field label={label} htmlFor={id} hint={hint} error={error || null}>
      <TextInput
        id={id}
        type={f.kind === 'integer' || f.kind === 'number' ? 'number' : 'text'}
        inputMode={f.kind === 'integer' ? 'numeric' : undefined}
        min={f.min}
        max={f.max}
        step={f.kind === 'integer' ? 1 : 'any'}
        className={f.kind === 'json' ? 'tf-mono' : ''}
        value={text}
        placeholder={fallback}
        aria-invalid={!!error || undefined}
        onChange={(e) => {
          setText(e.target.value)
          const p = parseFieldValue(f, e.target.value)
          if ('error' in p) {
            setLocal(p.error)
            return
          }
          setLocal('warning' in p ? (p.warning ?? null) : null)
          onChange('value' in p ? p.value : undefined)
        }}
      />
    </Field>
  )
}
