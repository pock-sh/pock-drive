import { useEffect, useState } from 'react'
import { Link } from 'react-router'
import type { BuildWhen, FolderParam, ParamValue, Problem, RunClass, Transform } from '../../api/transforms'
import { Icon } from '../../components/Icon'
import { Field, Segmented, Select, Switch, TextInput } from '../../components/ui'
import {
  allowedCount,
  exampleUnlisted,
  isRange,
  paramProblems,
  parseValues,
  placeholders,
  presetNames,
  serverParamProblems,
  settingChoices,
  valuesText,
} from '../../lib/folderParams'
import { formatValue, type SchemaField } from '../../lib/schemaForm'
import type { OpInfo } from '../../lib/transformGraph'
import { ClassBadge, ProblemText, RuleSection, classMeaning } from './TransformsShared'

// Two parts of the rule editor that stage 2 added: folder names made from a
// setting (`preview-{size}`) and when files are made besides on open.

/**
 * "Folder name parameters": one row per `{name}` in the folder name. Shown
 * only when the name has placeholders; `params` always has one entry per
 * placeholder (the editor keeps them in step with the name).
 */
export function FolderParamsSection({
  folderName,
  params,
  onChange,
  transform,
  ops,
  problems,
  examplePath,
}: {
  folderName: string
  params: Record<string, FolderParam>
  onChange: (next: Record<string, FolderParam>) => void
  transform: Transform | null
  ops: Map<string, OpInfo>
  /** 422 problems from the last preview or save. */
  problems: readonly Problem[]
  /** Where a matched item is, to show (and link) a whole path: "/Sandbox/library/oak-chair". */
  examplePath: string | null
}) {
  const names = placeholders(folderName)
  if (!names.length) return null
  const choices = settingChoices(transform?.graph, ops)
  const listed = presetNames(folderName, params)
  const other = exampleUnlisted(folderName, params)
  return (
    <RuleSection title="Folder name parameters" lede="Each {placeholder} in the folder name stands for one setting of a step, so one rule can make the same files at several sizes or qualities.">
      <p className="tf-note" role="note">
        <Icon name="info" size={15} /> In each folder, its value wins over the setting the transform or this rule would give that step.
      </p>
      {!transform && <p className="muted">Choose a transform to pick the settings these control.</p>}
      {names.map((n) => (
        <ParamRow
          key={n}
          name={n}
          param={params[n] ?? { setting: '' }}
          choices={choices}
          serverProblems={serverParamProblems(problems, n)}
          onChange={(p) => onChange({ ...params, [n]: p })}
        />
      ))}
      <div className="tf-param-summary" aria-live="polite">
        <h4 className="tf-sub">Folders each item gets</h4>
        {listed.names.length ? (
          <ul className="tf-folder-chips" aria-label="Listed folders">
            {listed.names.map((f) => (
              <li key={f}>
                <Icon name="generated" size={13} /> <code>{f}</code>
              </li>
            ))}
            {listed.more > 0 && <li className="muted">and {listed.more} more</li>}
          </ul>
        ) : (
          <p className="muted">None listed: give each parameter at least one preset to list folders. Allowed names still open by path.</p>
        )}
        {other ? (
          <p className="tf-example">
            Not listed, but opens by path:{' '}
            {examplePath ? (
              <Link className="tf-path" to={`/drive${examplePath}/${other.split('/').map(encodeURIComponent).join('/')}`}>
                {examplePath}/{other}
              </Link>
            ) : (
              <code className="tf-path">{other}</code>
            )}
          </p>
        ) : (
          listed.names.length > 0 && <p className="muted">Every allowed name is listed.</p>
        )}
      </div>
    </RuleSection>
  )
}

function ParamRow({
  name,
  param: p,
  choices,
  serverProblems,
  onChange,
}: {
  name: string
  param: FolderParam
  choices: ReturnType<typeof settingChoices>
  serverProblems: string[]
  onChange: (p: FolderParam) => void
}) {
  const base = `tf-r-param-${name.replace(/[^A-Za-z0-9_-]/g, '_')}`
  const choice = choices.find((c) => c.path === p.setting)
  const field = choice?.field
  const numeric = field?.kind === 'integer' || field?.kind === 'number'
  const range = isRange(p)
  const local = paramProblems(p, field)
  const bounds = numeric ? boundsHint(field!) : null
  const count = allowedCount(p)
  const pick = (path: string) => {
    const f = choices.find((c) => c.path === path)?.field
    onChange(startFor(path, f, p))
  }
  const setMode = (mode: 'list' | 'range') => {
    if (mode === (range ? 'range' : 'list')) return
    // Empty to start: the setting's own bounds show as placeholders, not as values to clear.
    if (mode === 'range') onChange({ setting: p.setting, ...(p.presets ? { presets: p.presets } : {}) })
    else onChange({ setting: p.setting, values: p.presets?.length ? p.presets : (field?.options as ParamValue[] | undefined) ?? [], ...(p.presets ? { presets: p.presets } : {}) })
  }
  const num = (key: 'min' | 'max' | 'step', v: string) => {
    const next: FolderParam = { ...p }
    if (v === '') delete next[key]
    else next[key] = Number(v)
    onChange(next)
  }
  return (
    <div className="tf-param" role="group" aria-label={`Parameter ${name}`}>
      <h4 className="tf-sub">
        <code>{`{${name}}`}</code>
        {count !== null && <span className="muted">{describeAllowed(p, count)}</span>}
      </h4>
      <Field label="Controls" htmlFor={`${base}-setting`} hint="The step setting this part of the name sets.">
        <Select id={`${base}-setting`} value={p.setting} onChange={(e) => pick(e.target.value)} aria-invalid={!p.setting || undefined}>
          <option value="">Choose a setting…</option>
          {choices.map((c) => (
            <option key={c.path} value={c.path}>
              {c.label}
            </option>
          ))}
          {p.setting && !choice && <option value={p.setting}>{p.setting} (not a setting of this transform)</option>}
        </Select>
      </Field>
      <div className="tf-param-mode">
        <span className="field-label" id={`${base}-mode`}>
          Allowed values
        </span>
        <Segmented
          label={`Allowed values for ${name}`}
          value={range ? 'range' : 'list'}
          onChange={setMode}
          options={[
            { value: 'list', label: 'A list' },
            { value: 'range', label: 'A range', disabled: !!field && !numeric && !range, title: field && !numeric ? 'Only for number settings' : 'Whole numbers from, to, in steps' },
          ]}
        />
      </div>
      {range ? (
        <>
          <div className="tf-param-range">
            <Field label="From" htmlFor={`${base}-min`}>
              <TextInput id={`${base}-min`} type="number" inputMode="numeric" step={1} min={field?.min} max={field?.max} placeholder={field?.min !== undefined ? String(field.min) : undefined} value={p.min ?? ''} onChange={(e) => num('min', e.target.value)} aria-describedby={bounds ? `${base}-bounds` : undefined} className="tf-num" />
            </Field>
            <Field label="To" htmlFor={`${base}-max`}>
              <TextInput id={`${base}-max`} type="number" inputMode="numeric" step={1} min={field?.min} max={field?.max} placeholder={field?.max !== undefined ? String(field.max) : undefined} value={p.max ?? ''} onChange={(e) => num('max', e.target.value)} aria-describedby={bounds ? `${base}-bounds` : undefined} className="tf-num" />
            </Field>
            <Field label="In steps of" htmlFor={`${base}-step`}>
              <TextInput id={`${base}-step`} type="number" inputMode="numeric" min={1} step={1} value={p.step ?? ''} placeholder="1" onChange={(e) => num('step', e.target.value)} className="tf-num" />
            </Field>
          </div>
          {bounds && (
            <p className="field-hint" id={`${base}-bounds`}>
              {bounds}
            </p>
          )}
        </>
      ) : (
        <ValuesInput
          id={`${base}-values`}
          label="Values"
          field={field}
          values={p.values ?? []}
          hint={field?.kind === 'enum' ? `Separate with commas. The setting allows ${field.options!.map(formatValue).join(', ')}.` : 'Separate with commas.'}
          onChange={(values) => onChange({ ...p, values })}
        />
      )}
      <ValuesInput
        id={`${base}-presets`}
        label="Presets"
        field={field}
        values={p.presets ?? []}
        placeholder="None"
        hint="Listed in every item. Other allowed values open only by path."
        onChange={(presets) => {
          const next = { ...p }
          if (presets.length) next.presets = presets
          else delete next.presets
          onChange(next)
        }}
      />
      <ProblemText problems={[...serverProblems, ...local.filter((m) => !serverProblems.includes(m))].map((message) => ({ path: '', message }))} />
    </div>
  )
}

/** What a newly chosen setting starts with: its enum as a list, a number's bounds as a range. */
function startFor(path: string, f: SchemaField | undefined, prev: FolderParam): FolderParam {
  if (!f) return { ...prev, setting: path }
  if (f.kind === 'enum' || f.kind === 'boolean') {
    const values = (f.kind === 'boolean' ? [true, false] : (f.options as ParamValue[])) ?? []
    return { setting: path, values, presets: values.slice(0, 1) }
  }
  // A range starts empty; the setting's bounds are its placeholders.
  if (f.kind === 'integer') return { setting: path }
  return { setting: path, values: [] }
}

/** "The setting allows 64 to 2048." */
function boundsHint(f: SchemaField): string | null {
  if (f.min !== undefined && f.max !== undefined) return `The setting allows ${f.min} to ${f.max}.`
  if (f.min !== undefined) return `The setting allows ${f.min} or more.`
  if (f.max !== undefined) return `The setting allows up to ${f.max}.`
  return null
}

function describeAllowed(p: FolderParam, count: number): string {
  if (!isRange(p)) return `${count} ${count === 1 ? 'value' : 'values'} allowed`
  const step = p.step ?? 1
  return `${count} ${count === 1 ? 'value' : 'values'} allowed: ${p.min} to ${p.max}${step !== 1 ? ` in steps of ${step}` : ''}`
}

/** A comma-separated list typed freely; the values follow once it parses. */
function ValuesInput({
  id,
  label,
  field,
  values,
  hint,
  placeholder,
  onChange,
}: {
  id: string
  label: string
  field: SchemaField | undefined
  values: readonly ParamValue[]
  hint: string
  placeholder?: string
  onChange: (v: ParamValue[]) => void
}) {
  const [text, setText] = useState(() => valuesText(values))
  const [error, setError] = useState<string | null>(null)
  useEffect(() => {
    const parsed = parseValues(text, field)
    if (!('values' in parsed) || JSON.stringify(parsed.values) !== JSON.stringify(values)) {
      setText(valuesText(values))
      setError(null)
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [values])
  return (
    <Field label={label} htmlFor={id} hint={hint} error={error}>
      <TextInput
        id={id}
        value={text}
        placeholder={placeholder}
        className="tf-mono"
        aria-invalid={!!error || undefined}
        onChange={(e) => {
          setText(e.target.value)
          const parsed = parseValues(e.target.value, field)
          if ('error' in parsed) return setError(parsed.error)
          setError(null)
          onChange(parsed.values)
        }}
      />
    </Field>
  )
}

const BUILD_WORDS: { when: Exclude<BuildWhen, 'on_read'>; label: string; cost: string }[] = [
  {
    when: 'on_source_change',
    label: 'When an item’s files change',
    cost: 'Remakes an item’s listed folders 30 s after its files last change, so readers rarely wait. Uses worker time even for files nobody opens.',
  },
  {
    when: 'on_binding_change',
    label: 'When this rule or its transform changes',
    cost: 'Remakes every matching item after a change, up to 500 a minute. On a large folder that is a lot of work at once.',
  },
]

/** "Build": when a rule's files are made. Opening one always makes it. */
export function BuildSection({ build, onChange, cls, error }: { build: readonly BuildWhen[]; onChange: (b: BuildWhen[]) => void; cls: RunClass | null; error?: string | null }) {
  const has = new Set(build)
  const toggle = (w: BuildWhen, on: boolean) => {
    const next = new Set(build)
    next.add('on_read')
    if (on) next.add(w)
    else next.delete(w)
    onChange((['on_read', 'on_source_change', 'on_binding_change'] as BuildWhen[]).filter((x) => next.has(x)))
  }
  return (
    <RuleSection title="Build" lede="When this rule’s files are made. Opening a file that isn’t made yet always makes it.">
      <Switch checked disabled onChange={() => {}} label="When someone opens a file" description="Always on. Costs nothing until a file is opened; the first reader waits for it." />
      {BUILD_WORDS.map((b) => (
        <Switch key={b.when} checked={has.has(b.when)} onChange={(v) => toggle(b.when, v)} label={b.label} description={b.cost} />
      ))}
      {error && <p className="form-error">{error}</p>}
      {cls && (
        <div className="tf-class-line">
          <span>
            This transform runs <ClassBadge cls={cls} />
          </span>
          <span className="muted">
            {classMeaning(cls)}
            {cls !== 'inline' && ' A read that doesn’t finish within the wait time answers “being generated”, and the file appears in the folder when it’s ready.'}
          </span>
        </div>
      )}
    </RuleSection>
  )
}
