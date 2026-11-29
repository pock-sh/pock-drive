import { useEffect, useMemo, useState } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Link, useSearchParams } from 'react-router'
import { errorMessage, isApiError } from '../../api/client'
import { problemsOf, tfApi, tfKeys, type Binding, type BindingIn, type BindingPreview, type FolderParam, type JsonSchema, type Problem, type Transform } from '../../api/transforms'
import { ConfirmDialog } from '../../components/Dialog'
import { FolderPicker } from '../../components/FolderPicker'
import { Icon } from '../../components/Icon'
import { toast } from '../../components/Toast'
import { Badge, Button, EmptyState, Field, IconButton, Segmented, Select, Spinner, Switch, TextInput } from '../../components/ui'
import { useDebounced } from '../../lib/debounce'
import { plural } from '../../lib/format'
import { useSession } from '../../lib/session'
import { controlledSettings, placeholders, syncParams } from '../../lib/folderParams'
import { nodesOf } from '../../lib/transformGraph'
import { settingKeyOf, settingMessage } from '../../lib/schemaForm'
import { BuildSection, FolderParamsSection } from './RuleSections'
import { FolderPath, LoadState, RuleSection, SettingsFields, useBindings, useFolderPath, useOps, useTransforms } from './TransformsShared'
import { WriteBackList, WriteBackSection, writeBackSummary } from './WriteBacks'

const PREVIEW_LIMIT = 100

/** What a rule saves: everything it has but its identity, so fields this screen doesn't edit yet survive a save. */
export function toBindingIn(b: Binding): BindingIn {
  const { anchor_path: _path, id: _id, created_by: _by, created_at: _at, updated_at: _up, ...rest } = b
  return { ...rest, params: rest.params ?? {}, build: rest.build?.length ? rest.build : ['on_read'] }
}

export function newBinding(transformId = ''): BindingIn {
  return {
    anchor_id: '',
    pattern: '*',
    transform_id: transformId,
    folder_name: '',
    params: {},
    build: ['on_read'],
    settings: {},
    on_miss: 'wait',
    wait_seconds: 30,
    keep_days: null,
    outputs_public: false,
    never_archive: false,
    labels: {},
    state: 'on',
  }
}

/** One line on a rule's read policy. */
export function policySummary(b: Pick<BindingIn, 'on_miss' | 'wait_seconds' | 'keep_days' | 'never_archive'>): string {
  const parts = [b.on_miss === 'fail' || b.wait_seconds === 0 ? 'Doesn’t wait' : `Waits up to ${b.wait_seconds} s`]
  parts.push(b.keep_days ? `keeps unread files ${plural(b.keep_days, 'day')}` : 'keeps files')
  if (b.never_archive) parts.push('sources never archived')
  return parts.join(', ')
}

/** When a rule makes files ahead of a read, in a few words; null for on open only. */
export function buildSummary(b: Pick<BindingIn, 'build'>): string | null {
  const ahead = [b.build?.includes('on_source_change') && 'files change', b.build?.includes('on_binding_change') && 'the rule changes'].filter(Boolean)
  return ahead.length ? `Also made when ${ahead.join(' or ')}` : null
}

/** Admin › Transforms › Rules: which folders get which generated folder. `?r=<id>` or `?r=new`. */
export function TransformRules() {
  const bindings = useBindings()
  const transforms = useTransforms()
  const [params, setParams] = useSearchParams()
  const open = params.get('r')
  const go = (r: string | null) => setParams(r ? { r } : {})
  const byId = useMemo(() => new Map((transforms.data?.items ?? []).map((t) => [t.id, t])), [transforms.data])

  return (
    <section className="panel">
      <LoadState query={bindings} label="Loading rules">
        {() => {
          const items = bindings.data?.items ?? []
          if (open) {
            const b = open === 'new' ? null : (items.find((x) => x.id === open) ?? null)
            if (open !== 'new' && !b)
              return (
                <EmptyState icon="generated" title="This rule doesn’t exist" action={<Button onClick={() => go(null)}>All rules</Button>}>
                  It may have been deleted, or its folder isn’t one you can open.
                </EmptyState>
              )
            return <RuleEditor key={open} binding={b} transforms={transforms.data?.items ?? []} onClose={() => go(null)} onSaved={(s) => go(s.id)} />
          }
          const groups = new Map<string, Binding[]>()
          for (const b of items) groups.set(b.anchor_id, [...(groups.get(b.anchor_id) ?? []), b])
          return (
            <>
              <p className="section-lede">
                A rule applies a transform to every folder a pattern matches below a folder, as a generated folder with the name you give it. Folders whose files
                don’t fit the transform don’t get it.
              </p>
              <div className="panel-bar">
                <span className="panel-bar-gap" />
                <Button variant="primary" icon="plus" onClick={() => go('new')} disabled={transforms.isSuccess && !transforms.data.items?.length} title={transforms.isSuccess && !transforms.data.items?.length ? 'Make a transform first' : undefined}>
                  New rule
                </Button>
              </div>
              {items.length === 0 ? (
                <EmptyState icon="generated" title="No rules yet">
                  {transforms.isSuccess && !transforms.data.items?.length ? 'Make a transform first, then add a rule to apply it to folders.' : 'Add one to give matching folders a generated folder.'}
                </EmptyState>
              ) : (
                [...groups].map(([anchor, list]) => (
                  <div key={anchor} className="tf-group">
                    <h2 className="tf-group-h">
                      <Icon name="folder" size={16} /> <Link className="tf-path" to={`/f/${anchor}`}>{list[0]!.anchor_path}</Link>
                    </h2>
                    <div className="table-wrap">
                      <table className="table tf-table">
                        <thead>
                          <tr>
                            <th>Folder</th>
                            <th>Matches</th>
                            <th>Transform</th>
                            <th>State</th>
                            <th>When a file isn’t made yet</th>
                            <th>Labels</th>
                          </tr>
                        </thead>
                        <tbody>
                          {list
                            .slice()
                            .sort((a, b) => a.folder_name.localeCompare(b.folder_name))
                            .map((b) => (
                              <tr key={b.id} className={`tf-click ${b.state === 'off' ? 'is-dead' : ''}`} onClick={() => go(b.id)}>
                                <td>
                                  <button type="button" className="tf-link tf-strong" onClick={(e) => (e.stopPropagation(), go(b.id))}>
                                    {b.folder_name}
                                  </button>
                                  {b.outputs_public && (
                                    <Badge tone="warn" title="Readers of the item see its outputs even without access to the sources">
                                      Public outputs
                                    </Badge>
                                  )}
                                  {writeBackSummary(b.write_back) && <Badge title="Changes sent to its folders (write-backs)">{writeBackSummary(b.write_back)}</Badge>}
                                </td>
                                <td className="tf-mono-cell">{b.pattern}</td>
                                <td>{byId.get(b.transform_id)?.name ?? <span className="muted">…</span>}</td>
                                <td>{b.state === 'on' ? <Badge tone="accent">On</Badge> : <Badge>Off</Badge>}</td>
                                <td className="tf-policy">
                                  {policySummary(b)}
                                  {buildSummary(b) && <span className="info-sub">{buildSummary(b)}</span>}
                                </td>
                                <td>
                                  <Labels labels={b.labels} />
                                </td>
                              </tr>
                            ))}
                        </tbody>
                      </table>
                    </div>
                  </div>
                ))
              )}
            </>
          )
        }}
      </LoadState>
    </section>
  )
}

function Labels({ labels }: { labels: Record<string, string> | null | undefined }) {
  const e = Object.entries(labels ?? {})
  if (!e.length) return <span className="muted">—</span>
  return (
    <span className="tf-labels">
      {e.map(([k, v]) => (
        <span key={k} className="chip tf-label">
          {k}={v}
        </span>
      ))}
    </span>
  )
}

/** A preview or save refusal, split by where it belongs. */
function placeProblems(e: unknown): { problems: Problem[]; field: Partial<Record<'pattern' | 'folder_name' | 'anchor' | 'transform' | 'wait_seconds' | 'keep_days' | 'labels' | 'outputs_public' | 'build', string>>; other: string | null } {
  const all = problemsOf(e) ?? []
  const own = (p: Problem) => p.path === 'pattern' || p.path === 'folder_name'
  const problems = all.filter((p) => !own(p))
  const field: ReturnType<typeof placeProblems>['field'] = {}
  field.pattern = all.find((p) => p.path === 'pattern')?.message
  const name = all.filter((p) => p.path === 'folder_name').map((p) => cap(p.message))
  if (name.length) field.folder_name = name.join(' ')
  let other: string | null = null
  if (!all.length && e) {
    const msg = isApiError(e) ? e.message : errorMessage(e)
    const m = /^(pattern|folder_name|anchor(?:_id)?|transform(?:_id)?|wait_seconds|keep_days|labels|outputs_public)\b[:\s]*(.*)$/i.exec(msg)
    if (isApiError(e) && e.status === 422 && /\bbuild policy\b/i.test(msg)) field.build = cap(msg)
    else if (m && isApiError(e) && e.status === 422) field[m[1]!.replace(/_id$/, '').toLowerCase() as keyof typeof field] = cap(m[2] || msg)
    else if (isApiError(e) && e.status === 403 && /public/i.test(msg)) field.outputs_public = msg
    else other = errorMessage(e)
  }
  return { problems, field, other }
}

const PARAM_WORDS: Record<string, string> = { setting: 'Controls', min: 'From', max: 'To', step: 'In steps of', values: 'Values', presets: 'Presets' }

/** Where a rule problem is, in the form's words ("Settings › resize › quality"), and what it says there. */
function ruleProblemWhere(p: Problem, unplaced: boolean): { where: string; message: string; code?: boolean } {
  const bare = (m: string) => cap(m.replace(/^[A-Za-z0-9_-]+: /, ''))
  let m = unplaced ? null : /^settings\.([^.]+)(?:\.(.+))?$/.exec(p.path)
  if (m) {
    const key = m[2] ?? settingKeyOf(p.message) ?? /^([A-Za-z0-9_-]+): /.exec(p.message)?.[1]
    return { where: `Settings › ${m[1]}${key ? ` › ${key}` : ''}`, message: bare(settingMessage(p.message)) }
  }
  m = unplaced ? null : /^params\.([^.]+)(?:\.(\w+))?$/.exec(p.path)
  if (m) return { where: `Folder name › {${m[1]}}${m[2] ? ` › ${PARAM_WORDS[m[2]] ?? m[2]}` : ''}`, message: bare(settingMessage(p.message)) }
  return { where: p.path, message: p.message, code: true }
}

function cap(s: string) {
  return s ? s[0]!.toUpperCase() + s.slice(1) : s
}

function RuleEditor({ binding, transforms, onClose, onSaved }: { binding: Binding | null; transforms: Transform[]; onClose: () => void; onSaved: (b: Binding) => void }) {
  const qc = useQueryClient()
  const { me } = useSession()
  const isAdmin = me.user.base_role === 'admin'
  const { ops } = useOps()
  const [draft, setDraft] = useState<BindingIn>(() => (binding ? toBindingIn(binding) : newBinding(transforms.length === 1 ? transforms[0]!.id : '')))
  const [picking, setPicking] = useState(false)
  const [deleting, setDeleting] = useState(false)
  const [saveError, setSaveError] = useState<unknown>(null)
  // Parameters of a placeholder deleted while typing come back if it does.
  const [stash, setStash] = useState<Record<string, FolderParam>>({})
  const transform = transforms.find((t) => t.id === draft.transform_id) ?? null
  const controlled = controlledSettings(draft.params)
  /** Folder name parameters, taking the settings they control out of the rule's own. */
  const setParams = (params: Record<string, FolderParam>, folder_name = draft.folder_name) => {
    const settings: Record<string, Record<string, unknown>> = {}
    const ctl = controlledSettings(params)
    for (const [node, vals] of Object.entries(draft.settings ?? {})) {
      const kept = Object.fromEntries(Object.entries(vals).filter(([k]) => !ctl.get(node)?.has(k)))
      if (Object.keys(kept).length) settings[node] = kept
    }
    set({ folder_name, params, settings })
  }
  const set = (patch: Partial<BindingIn>) => {
    setDraft((d) => ({ ...d, ...patch }))
    setSaveError(null)
  }
  const dirty = !binding || JSON.stringify(toBindingIn(binding)) !== JSON.stringify(draft)

  // Live preview of what the rule reaches, debounced.
  const ready = !!(draft.anchor_id && draft.pattern.trim() && draft.transform_id && draft.folder_name.trim())
  const asked = useDebounced(draft, 500)
  const askedReady = !!(asked.anchor_id && asked.pattern.trim() && asked.transform_id && asked.folder_name.trim())
  const preview = useQuery({
    queryKey: ['transforms', 'preview', JSON.stringify(asked)],
    queryFn: ({ signal }) => tfApi.preview(asked, PREVIEW_LIMIT, signal),
    enabled: askedReady,
    placeholderData: (prev) => prev,
    retry: false,
  })

  const save = useMutation({
    mutationFn: () => (binding ? tfApi.updateBinding(binding.id, draft) : tfApi.createBinding(draft)),
    onSuccess: (b) => {
      void qc.invalidateQueries({ queryKey: tfKeys.bindings })
      void qc.invalidateQueries({ queryKey: tfKeys.list })
      toast(binding ? `Saved the “${b.folder_name}” rule` : `Added the “${b.folder_name}” rule`)
      onSaved(b)
    },
    onError: setSaveError,
  })
  const remove = useMutation({
    mutationFn: () => tfApi.removeBinding(binding!.id),
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: tfKeys.bindings })
      void qc.invalidateQueries({ queryKey: tfKeys.list })
      toast(`Deleted the “${binding!.folder_name}” rule`)
      onClose()
    },
    onError: (e) => toast(`Couldn’t delete. ${errorMessage(e)}`, { tone: 'danger' }),
  })

  const placed = placeProblems(saveError ?? (preview.isError ? preview.error : null))
  // Settings problems come per key (settings.<step id>.<key>), or for the whole step.
  const settingsProblems = (nodeId: string) => placed.problems.filter((p) => p.path === `settings.${nodeId}` || p.path.startsWith(`settings.${nodeId}.`))
  const paramRows = placeholders(draft.folder_name)
  const otherProblems = placed.problems.filter(
    (p) =>
      !nodesOf(transform?.graph ?? {}).some((n) => p.path === `settings.${n.id}` || p.path.startsWith(`settings.${n.id}.`)) &&
      !paramRows.some((n) => p.path === `params.${n}` || p.path.startsWith(`params.${n}.`)),
  )
  const firstMatch = preview.data?.matches?.[0]
  const anchorLookup = useFolderPath(binding?.anchor_id === draft.anchor_id ? null : draft.anchor_id)
  const itemBase = binding?.anchor_id === draft.anchor_id ? binding.anchor_path : anchorLookup.path
  const conflict = isApiError(saveError) && saveError.status === 409

  return (
    <div className="tf-editor">
      <div className="tf-editor-bar">
        <Button variant="ghost" icon="chevron-left" onClick={onClose}>
          All rules
        </Button>
        <span className="panel-bar-gap" />
        {binding && (
          <Button variant="danger-ghost" icon="trash" onClick={() => setDeleting(true)}>
            Delete
          </Button>
        )}
        <Button variant="primary" icon="check" busy={save.isPending} disabled={!ready || !dirty} onClick={() => save.mutate()}>
          {binding ? 'Save' : 'Add rule'}
        </Button>
      </div>
      {(placed.other || conflict) && (
        <p className="form-error" role="alert">
          {conflict
            ? `Another rule on this folder gives the same folder name to the same folders. Make the pattern more specific, or change that rule. (${errorMessage(saveError)})`
            : placed.other}
        </p>
      )}
      {placed.problems.length > 0 && (
        // Every problem once, here; those with a field are also said once beside it.
        <div className="tf-check is-bad" role="status" aria-live="polite" aria-label="Problems">
          <p>
            <Icon name="alert" size={15} /> <strong>{plural(placed.problems.length, 'problem')}</strong>
          </p>
          <ul>
            {placed.problems.map((p, i) => {
              const at = ruleProblemWhere(p, otherProblems.includes(p))
              return (
                <li key={i}>
                  {at.code ? <code>{at.where}</code> : <span>{at.where}</span>}: {at.message}
                </li>
              )
            })}
          </ul>
        </div>
      )}

      <div className="tf-rule-layout">
        <div className="form-stack tf-rule-form">
          <Switch checked={draft.state === 'on'} onChange={(v) => set({ state: v ? 'on' : 'off' })} label="Rule is on" description="Off switches a broader rule with the same folder name off where this one matches." />

          <RuleSection title="Where">
            <Field label="Folder" htmlFor="tf-r-anchor" hint="The rule looks below this folder. It follows the folder if it’s renamed or moved." error={placed.field.anchor ?? null}>
              <div className="scope-row" id="tf-r-anchor">
                <span>{draft.anchor_id ? <FolderPath id={draft.anchor_id} /> : <span className="muted">No folder chosen</span>}</span>
                <Button size="s" onClick={() => setPicking(true)}>
                  {draft.anchor_id ? 'Change' : 'Choose folder'}
                </Button>
              </div>
            </Field>
            <Field
              label="Applies to"
              htmlFor="tf-r-pattern"
              error={placed.field.pattern ?? null}
              hint={
                <>
                  Folders below it: <code>*</code> one level, <code>*/*</code> two, <code>**</code> any depth, <code>{'{a,b}'}</code> either name. Each folder it matches
                  is an item.
                </>
              }
            >
              <TextInput id="tf-r-pattern" value={draft.pattern} onChange={(e) => set({ pattern: e.target.value })} className="tf-mono" maxLength={512} />
            </Field>
          </RuleSection>

          <RuleSection title="What">
            <Field label="Transform" htmlFor="tf-r-transform" error={placed.field.transform ?? null}>
              <Select
                id="tf-r-transform"
                value={draft.transform_id}
                onChange={(e) => {
                  const next = transforms.find((t) => t.id === e.target.value)
                  const ids = new Set(nodesOf(next?.graph ?? {}).map((n) => n.id))
                  set({ transform_id: e.target.value, settings: Object.fromEntries(Object.entries(draft.settings ?? {}).filter(([k]) => ids.has(k))) })
                }}
              >
                <option value="">Choose…</option>
                {transforms.map((t) => (
                  <option key={t.id} value={t.id}>
                    {t.name}
                  </option>
                ))}
              </Select>
            </Field>
            <Field label="Folder name" htmlFor="tf-r-name" hint="The generated folder each item gets, e.g. “preview”. A real folder with this name wins." error={placed.field.folder_name ?? null}>
              <TextInput
                id="tf-r-name"
                value={draft.folder_name}
                onChange={(e) => {
                  const name = e.target.value
                  const params = syncParams(name, draft.params ?? {}, stash)
                  const dropped = Object.fromEntries(Object.entries(draft.params ?? {}).filter(([k]) => !(k in params)))
                  if (Object.keys(dropped).length) setStash((st) => ({ ...st, ...dropped }))
                  setParams(params, name)
                }}
                maxLength={255}
              />
            </Field>
          </RuleSection>

          <FolderParamsSection
            folderName={draft.folder_name}
            params={draft.params ?? {}}
            onChange={(p) => setParams(p)}
            transform={transform}
            ops={ops}
            problems={placed.problems}
            examplePath={firstMatch && itemBase ? `${itemBase === '/' ? '' : itemBase}/${firstMatch.path}` : null}
          />

          {transform && (
            <RuleSection title="Settings" lede="Only what this rule changes is saved; empty fields use the transform’s values.">
              {nodesOf(transform.graph).map((n, i) => {
                const op = ops.get(n.op)
                return (
                  <div key={n.id} className="tf-rule-step">
                    <h4 className="tf-sub">
                      Step {i + 1} · {n.id} <span className="muted">{n.op}</span>
                    </h4>
                    {[...(controlled.get(n.id) ?? [])].map(([key, param]) => (
                      <p key={key} className="field-hint tf-set-by">
                        <code className="tf-key">{key}</code> is set by the folder name’s <code>{`{${param}}`}</code>.
                      </p>
                    ))}
                    <SettingsFields
                      schema={without(op?.settings, controlled.get(n.id))}
                      values={draft.settings?.[n.id]}
                      inherited={{ ...defaultsOf(op?.settings), ...(n.settings ?? {}) }}
                      inheritedFrom="transform"
                      idPrefix={`tf-r-${n.id}`}
                      problems={settingsProblems(n.id)}
                      onChange={(s) => {
                        const all = { ...(draft.settings ?? {}) }
                        if (Object.keys(s).length) all[n.id] = s
                        else delete all[n.id]
                        set({ settings: all })
                      }}
                    />
                  </div>
                )
              })}
            </RuleSection>
          )}

          <RuleSection title="When a file isn’t made yet">
            <Segmented
              label="When a file isn’t made yet"
              value={draft.on_miss}
              onChange={(v) => set({ on_miss: v })}
              options={[
                { value: 'wait', label: 'Wait for it' },
                { value: 'fail', label: 'Answer at once' },
              ]}
            />
            {draft.on_miss === 'wait' ? (
              <Field label="Wait up to (seconds)" htmlFor="tf-r-wait" hint="0 to 120. Past that, the reader is told to try again shortly; the file keeps building." error={placed.field.wait_seconds ?? null}>
                <TextInput id="tf-r-wait" type="number" min={0} max={120} step={1} value={draft.wait_seconds} onChange={(e) => set({ wait_seconds: e.target.value === '' ? 0 : Number(e.target.value) })} className="tf-num" />
              </Field>
            ) : (
              <p className="field-hint">The reader is told it’s being made and to try again; it’s built anyway.</p>
            )}
          </RuleSection>

          <BuildSection build={draft.build ?? ['on_read']} onChange={(build) => set({ build })} cls={transform?.class ?? null} error={placed.field.build} />

          <RuleSection title="Keeping">
            <Field label="Keep unread files for (days)" htmlFor="tf-r-keep" hint="Empty keeps them while the rule is on. Dropped files are made again when next read." error={placed.field.keep_days ?? null}>
              <TextInput
                id="tf-r-keep"
                type="number"
                min={1}
                step={1}
                value={draft.keep_days ?? ''}
                placeholder="Always"
                onChange={(e) => set({ keep_days: e.target.value === '' ? null : Number(e.target.value) })}
                className="tf-num"
              />
            </Field>
            <Switch
              checked={draft.never_archive}
              onChange={(v) => set({ never_archive: v })}
              label="Never archive the source files"
              description="Files this rule reads stay in standard storage, so outputs can always be made without a restore."
            />
          </RuleSection>

          <RuleSection title="Labels" lede="Free notes for the programs that use these folders, e.g. consumer = revit. The drive ignores them.">
            <LabelsEditor labels={draft.labels ?? {}} onChange={(labels) => set({ labels })} />
          </RuleSection>

          <RuleSection title="Who sees the outputs">
            <Switch
              checked={draft.outputs_public}
              onChange={(v) => set({ outputs_public: v })}
              disabled={!isAdmin}
              label="Show outputs to everyone who can open the item"
              description={isAdmin ? 'Admins only.' : 'Only an admin can turn this on.'}
            />
            {draft.outputs_public ? (
              <p className="tf-note is-warn" role="note">
                <Icon name="alert" size={15} /> Anyone who can open a matched folder will see and download its generated files, even without access to the files
                they’re made from. A preview or conversion can show what a restricted source contains.
              </p>
            ) : (
              <p className="field-hint">Off: people see the generated folder only if they can open every file it’s made from.</p>
            )}
            {placed.field.outputs_public && <p className="form-error">{placed.field.outputs_public}</p>}
          </RuleSection>

          <WriteBackSection value={draft.write_back} onChange={(write_back) => set({ write_back })} isAdmin={isAdmin} problems={placed.problems} />
          {binding && binding.write_back?.mode !== undefined && binding.write_back.mode !== 'refuse' && <WriteBackList bindingId={binding.id} />}
        </div>

        <aside className="tf-preview" aria-label="Preview" aria-busy={preview.isFetching || undefined}>
          <h2 className="section-h">
            Preview {preview.isFetching && <Spinner size={13} />}
          </h2>
          <RulePreview ready={ready} data={askedReady && !preview.isError ? preview.data : undefined} pending={askedReady && preview.isPending} failed={preview.isError} folderName={asked.folder_name.trim()} off={draft.state === 'off'} />
        </aside>
      </div>

      {picking && (
        <FolderPicker
          title="Apply the rule below this folder"
          confirmLabel="Use this folder"
          requireUpload={false}
          startId={draft.anchor_id || undefined}
          onClose={() => setPicking(false)}
          onPick={(f) => {
            set({ anchor_id: f.id })
            setPicking(false)
          }}
        />
      )}
      {deleting && binding && <DeleteRuleDialog binding={binding} busy={remove.isPending} onClose={() => setDeleting(false)} onConfirm={() => remove.mutate()} />}
    </div>
  )
}

/** A settings schema without the keys a folder name sets. */
function without(schema: JsonSchema | undefined, keys: Map<string, string> | undefined): JsonSchema | undefined {
  if (!schema?.properties || !keys?.size) return schema
  return { ...schema, properties: Object.fromEntries(Object.entries(schema.properties).filter(([k]) => !keys.has(k))), required: schema.required?.filter((k) => !keys.has(k)) }
}

function defaultsOf(schema: { properties?: Record<string, { default?: unknown }> } | undefined): Record<string, unknown> {
  return Object.fromEntries(Object.entries(schema?.properties ?? {}).flatMap(([k, s]) => (s.default !== undefined ? [[k, s.default]] : [])))
}

function LabelsEditor({ labels, onChange }: { labels: Record<string, string>; onChange: (l: Record<string, string>) => void }) {
  const [rows, setRows] = useState<[string, string][]>(() => Object.entries(labels))
  // Follow a reset from outside without dropping a half-typed row.
  useEffect(() => {
    const fromRows = Object.fromEntries(rows.filter(([k]) => k.trim()).map(([k, v]) => [k.trim(), v]))
    if (JSON.stringify(fromRows) !== JSON.stringify(labels)) setRows(Object.entries(labels))
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [labels])
  const commit = (next: [string, string][]) => {
    setRows(next)
    onChange(Object.fromEntries(next.filter(([k]) => k.trim()).map(([k, v]) => [k.trim(), v])))
  }
  return (
    <div className="tf-kv">
      {rows.map(([k, v], i) => (
        <div key={i} className="tf-kv-row">
          <TextInput aria-label={`Label ${i + 1} name`} value={k} placeholder="name" onChange={(e) => commit(rows.map((r, j) => (j === i ? [e.target.value, r[1]] : r)))} />
          <span aria-hidden="true">=</span>
          <TextInput aria-label={`Label ${i + 1} value`} value={v} placeholder="value" onChange={(e) => commit(rows.map((r, j) => (j === i ? [r[0], e.target.value] : r)))} />
          <IconButton icon="x" label={`Remove label ${k || i + 1}`} size={15} onClick={() => commit(rows.filter((_, j) => j !== i))} />
        </div>
      ))}
      <div>
        <Button
          size="s"
          icon="plus"
          onClick={() => {
            setRows([...rows, ['', '']])
            requestAnimationFrame(() => document.querySelector<HTMLInputElement>(`[aria-label="Label ${rows.length + 1} name"]`)?.focus())
          }}
        >
          Add label
        </Button>
      </div>
    </div>
  )
}

/** Where a failing item falls short, in plain words: `inputs.model` → “model”. */
function problemWhere(path: string): string {
  const m = /^inputs\.(.+)$/.exec(path)
  if (m) return m[1]!
  if (path === 'plan') return 'Plan'
  return path
}

export function RulePreview({
  ready,
  data,
  pending,
  failed,
  folderName,
  off,
}: {
  ready: boolean
  data: BindingPreview | undefined
  pending: boolean
  failed: boolean
  folderName: string
  off?: boolean
}) {
  if (!ready) return <p className="muted">Choose a folder, a pattern, a transform and a folder name to see which folders get it.</p>
  if (failed) return <p className="muted">Fix the problems on the left to see a preview.</p>
  if (pending || !data) return <Spinner label="Checking which folders match" />
  const matches = data.matches ?? []
  const failures = data.failures ?? []
  return (
    <div className="tf-preview-body">
      {off && <p className="tf-note">This rule is off: these folders won’t get “{folderName}”.</p>}
      <p>
        <strong>
          {matches.length === 0
            ? 'No folder gets it'
            : `${plural(matches.length, 'folder')} ${off ? 'would get' : matches.length === 1 ? 'gets' : 'get'} ${/\{[^{}]+\}/.test(folderName) ? 'its generated folders' : `“${folderName}”`}`}
        </strong>
        {failures.length > 0 && <span className="muted">; {plural(failures.length, 'folder doesn’t', 'folders don’t')} fit</span>}
      </p>
      {matches.length > 0 && (
        <ul className="tf-preview-list" aria-label="Folders that get it">
          {matches.map((m) => (
            <li key={`${m.item_id}|${m.path}`}>
              <Icon name="folder" size={15} />
              {m.via_shortcut ? (
                // Reached through a folder shortcut: its generated folders show there too.
                <span className="tf-preview-fail">
                  <Link to={`/f/${m.item_id}`} className="tf-path">
                    {m.path}
                  </Link>
                  <span className="info-sub">via shortcut</span>
                </span>
              ) : (
                <Link to={`/f/${m.item_id}`} className="tf-path">
                  {m.path}
                </Link>
              )}
              <span className="muted tf-gets">
                <Icon name="generated" size={13} /> {(m.folders ?? [folderName]).join(', ')}
              </span>
            </li>
          ))}
        </ul>
      )}
      {failures.length > 0 && (
        <>
          <h3 className="tf-sub">Don’t fit</h3>
          <ul className="tf-preview-list is-fail" aria-label="Folders that don’t fit">
            {failures.map((f) => (
              <li key={`${f.item_id}|${f.path}`}>
                <Icon name="alert" size={15} />
                <span className="tf-preview-fail">
                  <Link to={`/f/${f.item_id}`} className="tf-path">
                    {f.path}
                  </Link>
                  {(f.problems ?? []).map((p, i) => (
                    <span key={i} className="info-sub">
                      {problemWhere(p.path)}: {p.message}
                    </span>
                  ))}
                </span>
              </li>
            ))}
          </ul>
        </>
      )}
      {data.truncated && <p className="tf-note">Only the first {PREVIEW_LIMIT} folders are shown (or the folder is too big to look through at once); more may match.</p>}
    </div>
  )
}

function DeleteRuleDialog({ binding, busy, onClose, onConfirm }: { binding: Binding; busy: boolean; onClose: () => void; onConfirm: () => void }) {
  const preview = useQuery({
    queryKey: ['transforms', 'preview', 'delete', binding.id, binding.updated_at],
    queryFn: ({ signal }) => tfApi.preview(toBindingIn(binding), PREVIEW_LIMIT, signal),
    retry: false,
  })
  const n = preview.data?.matches?.length ?? 0
  const more = preview.data?.truncated
  return (
    <ConfirmDialog open onClose={onClose} title={`Delete the “${binding.folder_name}” rule?`} confirmLabel="Delete rule" danger busy={busy || preview.isPending} onConfirm={onConfirm}>
      <div className="form-stack">
        {preview.isPending ? (
          <Spinner label="Counting the folders it reaches" />
        ) : preview.isError ? (
          <p>It removes the “{binding.folder_name}” folder from every folder it matches under {binding.anchor_path}.</p>
        ) : binding.state === 'off' ? (
          <p>It’s off, so no folder has “{binding.folder_name}” from it. A broader rule it switches off applies again.</p>
        ) : (
          <p>
            Removes the “{binding.folder_name}” folder from {more ? 'at least ' : ''}
            {plural(n, 'item')}
            {n > 0 && n <= 3 ? ` (${preview.data!.matches!.map((m) => m.path).join(', ')})` : ''}. Links to its files stop working; the items’ own files don’t change.
          </p>
        )}
        <p className="muted">This can’t be undone. Making the rule again gives the files new ids.</p>
      </div>
    </ConfirmDialog>
  )
}
