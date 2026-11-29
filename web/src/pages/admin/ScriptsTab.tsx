import { useRef, useState } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useSearchParams } from 'react-router'
import { api, errorMessage } from '../../api/client'
import { keys } from '../../api/queries'
import { fileTitle, scriptKeys, scriptsApi, type BinderProblem, type Script, type ScriptRun, type ScriptVersionDetail } from '../../api/scripts'
import { ConfirmDialog } from '../../components/Dialog'
import { FolderPicker } from '../../components/FolderPicker'
import { Icon } from '../../components/Icon'
import { toast } from '../../components/Toast'
import { Badge, Button, EmptyState, ErrorState, Field, Spinner, TextInput } from '../../components/ui'
import { formatRelative, plural } from '../../lib/format'
import { ScriptsAutomation } from './ScriptsAutomation'
import { binderProblemsOf, MatchedDatabases, needsRebind, OverrideDialog, ScriptsBindings } from './ScriptsBindings'
import { ScriptsChains } from './ScriptsChains'
import { ScriptsGraph } from './ScriptsGraph'
import { BinderProblems, ChangeSummary, CycleWarnings, MoreChanges, RightsList, RiskCallout, RunsTable, Trusts, WhoRuns } from './ScriptsReview'
import '../../scripts/scripts.css'

// Admin → Scripts (docs/guide-scripts.md): upload a release bundle, review
// each script version (its rights in words, its risk, what changed since
// the approved one), approve, reject or revoke it, attach it to folders,
// run its actions, and stop every script at once. The server checks all
// of it; this page only asks.

const STATE_TONE = { fetched: 'accent', invalid: 'danger', approved: 'neutral', superseded: 'neutral', rejected: 'warn', revoked: 'danger' } as const
const STATE_LABEL = { fetched: 'Waiting for review', invalid: 'Has problems', approved: 'Approved', superseded: 'Replaced', rejected: 'Rejected', revoked: 'Revoked' }

const TABS = [
  { id: 'scripts', label: 'Scripts' },
  { id: 'bindings', label: 'Bindings' },
  { id: 'automation', label: 'Automation' },
  { id: 'chains', label: 'Chains' },
  { id: 'graph', label: 'Graph' },
] as const
type TabId = (typeof TABS)[number]['id']

/** A script's name in the catalogue: its latest version's title, else its file's name made readable. */
export function catalogueName(s: Script): string {
  return s.versions.find((v) => v.title)?.title || fileTitle(s.path) || s.path
}

// The tab strip (spec §8 F4); each tab is its own file. The tab is in the
// address (?view=), so a link or a reload lands on the same one.
export function ScriptsTab() {
  const [params, setParams] = useSearchParams()
  const asked = params.get('view')
  const tab: TabId = TABS.some((t) => t.id === asked) ? (asked as TabId) : 'scripts'
  const setTab = (id: TabId) =>
    setParams(
      (p) => {
        const next = new URLSearchParams(p)
        if (id === 'scripts') next.delete('view')
        else next.set('view', id)
        return next
      },
      { replace: true },
    )
  return (
    <section className="panel sv-admin">
      <div className="tabs sv-tabs" role="tablist" aria-label="Scripts">
        {TABS.map((t) => (
          <button key={t.id} type="button" role="tab" id={`scripts-tab-${t.id}`} aria-selected={tab === t.id} aria-controls="scripts-tabpanel" className={`tab ${tab === t.id ? 'is-on' : ''}`} onClick={() => setTab(t.id)}>
            {t.label}
          </button>
        ))}
      </div>
      <div role="tabpanel" id="scripts-tabpanel" aria-labelledby={`scripts-tab-${tab}`} className="sv-tabpanel">
        {tab === 'scripts' ? <ScriptsCatalogue /> : tab === 'bindings' ? <ScriptsBindings /> : tab === 'automation' ? <ScriptsAutomation /> : tab === 'chains' ? <ScriptsChains /> : <ScriptsGraph />}
      </div>
    </section>
  )
}

function ScriptsCatalogue() {
  const qc = useQueryClient()
  const list = useQuery({ queryKey: scriptKeys.all, queryFn: ({ signal }) => scriptsApi.list(signal) })
  const [selectedId, setSelectedId] = useState<string | null>(null)
  const items = list.data?.items ?? []
  const selected = items.find((s) => s.id === selectedId) ?? items.find((s) => s.pending > 0) ?? items[0] ?? null
  const refresh = () => void qc.invalidateQueries({ queryKey: scriptKeys.all })
  return (
    <div className="sv-admin-section">
      <div className="sv-cat-head">
        <p className="section-lede">
          Scripts add actions to folders. A script runs only once an admin approves its exact version, only inside the folders it is attached to, and only with
          the rights approved.
        </p>
        <Upload onDone={refresh} />
      </div>
      <StoppedBanner />
      {list.isPending ? (
        <Spinner label="Loading scripts" />
      ) : list.isError ? (
        <ErrorState error={list.error} onRetry={() => void list.refetch()} />
      ) : items.length === 0 ? (
        <EmptyState icon="code" title="No scripts yet">
          Upload a release bundle (a .tar.gz with release.json and scripts/*.lua) to review its scripts.
        </EmptyState>
      ) : (
        <div className="sv-cat">
          <ul className="sv-cat-list" role="listbox" aria-label="Scripts">
            {items.map((s) => (
              <li key={s.id}>
                <button type="button" role="option" aria-selected={selected?.id === s.id} className={`sv-cat-item ${selected?.id === s.id ? 'is-on' : ''}`} onClick={() => setSelectedId(s.id)}>
                  <span className="sv-cat-name">{catalogueName(s)}</span>
                  <span className="sv-cat-path">
                    {s.source}/{s.path}
                  </span>
                  <span className="sv-cat-state">
                    {s.pending > 0 ? (
                      <Badge tone="accent">{s.pending === 1 ? 'To review' : `${s.pending} to review`}</Badge>
                    ) : s.revoked_at ? (
                      <Badge tone="danger">Revoked</Badge>
                    ) : s.approved_version ? (
                      <Badge>Approved</Badge>
                    ) : (
                      <Badge tone="warn">Not approved</Badge>
                    )}
                    {s.bindings.length > 0 && <span className="sv-cat-count">{plural(s.bindings.length, 'folder')}</span>}
                  </span>
                </button>
              </li>
            ))}
          </ul>
          {selected && <ScriptDetail key={selected.id} script={selected} onChange={refresh} />}
        </div>
      )}
      <StopSwitch />
    </div>
  )
}

function useStopState() {
  return useQuery({ queryKey: scriptKeys.state, queryFn: ({ signal }) => scriptsApi.state(signal) })
}

/** While every script is stopped, the catalogue says so first. */
function StoppedBanner() {
  const qc = useQueryClient()
  const state = useStopState()
  const resume = useMutation({
    mutationFn: () => scriptsApi.setState(false, ''),
    onSuccess: () => void qc.invalidateQueries({ queryKey: scriptKeys.state }),
    onError: (e) => toast(`Couldn’t resume scripts. ${errorMessage(e)}`, { tone: 'danger' }),
  })
  if (!state.data?.stopped) return null
  return (
    <div className="sv-stopped" role="status">
      <Icon name="pause" size={16} />
      <span>
        <strong>All scripts are stopped</strong>
        {state.data.reason ? `: ${state.data.reason}` : ''}
        {state.data.stopped_at ? <span className="muted"> · {formatRelative(state.data.stopped_at)}</span> : null}. No action shows, and no hook or schedule runs.
      </span>
      <Button size="s" icon="play" busy={resume.isPending} onClick={() => resume.mutate()}>
        Resume scripts
      </Button>
    </div>
  )
}

/** The drive-wide stop switch: a quiet card at the end, with a reason asked for in a dialog. */
function StopSwitch() {
  const qc = useQueryClient()
  const state = useStopState()
  const [asking, setAsking] = useState(false)
  const [reason, setReason] = useState('')
  const set = useMutation({
    mutationFn: () => scriptsApi.setState(true, reason.trim()),
    onSuccess: () => {
      setReason('')
      setAsking(false)
      void qc.invalidateQueries({ queryKey: scriptKeys.state })
    },
    onError: (e) => toast(`Couldn’t stop scripts. ${errorMessage(e)}`, { tone: 'danger' }),
  })
  if (!state.data || state.data.stopped) return null
  return (
    <div className="sv-stop">
      <div>
        <h4>Stop every script</h4>
        <p className="muted">For an emergency: every action disappears and no hook or schedule runs, on every folder, until you resume them. Nothing is lost.</p>
      </div>
      <Button variant="danger-ghost" icon="pause" onClick={() => setAsking(true)}>
        Stop all scripts
      </Button>
      <ConfirmDialog
        open={asking}
        onClose={() => setAsking(false)}
        onConfirm={() => set.mutate()}
        title="Stop every script?"
        confirmLabel="Stop all scripts"
        danger
        busy={set.isPending}
        confirmDisabled={!reason.trim()}
      >
        <p>Runs in progress finish; nothing new starts until an admin resumes scripts here.</p>
        <Field label="Why" htmlFor="sv-stop-reason" hint="Shown to admins on this page.">
          <TextInput id="sv-stop-reason" value={reason} onChange={(e) => setReason(e.target.value)} aria-label="Reason to stop scripts" maxLength={500} data-autofocus />
        </Field>
      </ConfirmDialog>
    </div>
  )
}

function Upload({ onDone }: { onDone: () => void }) {
  const input = useRef<HTMLInputElement>(null)
  const [file, setFile] = useState<File | null>(null)
  const [source, setSource] = useState('')
  const up = useMutation({
    mutationFn: () => scriptsApi.upload(file!, source.trim() || undefined),
    onSuccess: (r) => {
      toast(r.existed ? 'That bundle was already uploaded.' : `Uploaded ${plural(r.versions.length, 'script')} from ${r.repo}.`)
      setFile(null)
      setSource('')
      if (input.current) input.current.value = ''
      onDone()
    },
    onError: (e) => toast(`Couldn’t upload the bundle. ${errorMessage(e)}`, { tone: 'danger' }),
  })
  return (
    <form
      className="sv-upload"
      onSubmit={(e) => {
        e.preventDefault()
        if (file) up.mutate()
      }}
    >
      <input ref={input} className="sr-only" type="file" accept=".tar.gz,.tgz,application/gzip" aria-label="Release bundle" onChange={(e) => setFile(e.target.files?.[0] ?? null)} />
      {file ? (
        <>
          <span className="sv-upload-file" title={file.name}>
            <Icon name="archive" size={14} />
            <span>{file.name}</span>
            <button type="button" className="sv-upload-clear" aria-label="Choose another bundle" onClick={() => input.current?.click()}>
              Change
            </button>
          </span>
          <TextInput className="sv-upload-repo" placeholder="Repository (only without release.json)" value={source} onChange={(e) => setSource(e.target.value)} aria-label="Repository" maxLength={100} />
          <Button type="submit" variant="primary" icon="upload" busy={up.isPending}>
            Upload
          </Button>
        </>
      ) : (
        <Button icon="upload" onClick={() => input.current?.click()}>
          Upload a bundle…
        </Button>
      )}
    </form>
  )
}

function ScriptDetail({ script, onChange }: { script: Script; onChange: () => void }) {
  const [versionId, setVersionId] = useState<string | null>(script.versions.find((v) => v.state === 'fetched')?.id ?? script.approved_version?.id ?? script.versions[0]?.id ?? null)
  const [picking, setPicking] = useState(false)
  const [revoking, setRevoking] = useState(false)
  const [reason, setReason] = useState('')
  // The binder check (spec S-05): refused rights come back with reasons; the admin override is used only when asked for.
  const [bindRefused, setBindRefused] = useState<{ folderId: string; problems: BinderProblem[]; tried: boolean } | null>(null)
  const bind = useMutation({
    mutationFn: ({ folderId, override }: { folderId: string; override: boolean }) => scriptsApi.bind(script.id, folderId, { useOverride: override }),
    onSuccess: (r, { override }) => {
      setBindRefused(null)
      // A loop it makes possible is a warning, never a refusal: the drive stops it at run time (scripts_cycles.go).
      const loop = r?.cycle_warnings?.[0]
      const done = override ? 'Attached with your admin override.' : 'Attached.'
      if (loop) toast(`${done} It can set itself off here: ${loop.path.join(' ')}; ${loop.message}.`, { tone: 'danger' })
      else toast(done)
      onChange()
    },
    onError: (e, { folderId, override }) => {
      const problems = binderProblemsOf(e)
      if (problems) setBindRefused({ folderId, problems, tried: override })
      else toast(`Couldn’t attach the script. ${errorMessage(e)}`, { tone: 'danger' })
    },
  })
  const unbind = useMutation({
    mutationFn: (id: string) => scriptsApi.unbind(id),
    onSuccess: onChange,
    onError: (e) => toast(`Couldn’t detach the script. ${errorMessage(e)}`, { tone: 'danger' }),
  })
  const revoke = useMutation({
    mutationFn: () => scriptsApi.revoke(script.id, reason),
    onSuccess: () => {
      setRevoking(false)
      setReason('')
      onChange()
    },
    onError: (e) => toast(`Couldn’t revoke the script. ${errorMessage(e)}`, { tone: 'danger' }),
  })
  return (
    <article className="sv-cat-detail" aria-label={catalogueName(script)}>
      <header className="sv-detail-head">
        <div className="sv-detail-title">
          <h3>{catalogueName(script)}</h3>
          <p className="muted">
            <code>
              {script.source}/{script.path}
            </code>{' '}
            · <span title={script.principal.name}>acts under its own name</span>.{' '}
            {script.approved_version ? `Approved version ${script.approved_version.version ?? script.approved_version.sha256.slice(0, 12)}.` : script.revoked_at ? `Revoked: ${script.revoke_reason}.` : 'No approved version yet.'}
          </p>
        </div>
        {script.approved_version && (
          <Button variant="danger-ghost" size="s" onClick={() => setRevoking(true)}>
            Revoke
          </Button>
        )}
      </header>

      {script.versions.length > 1 && (
        <div className="sv-versions" role="group" aria-label="Versions">
          {script.versions.map((v) => (
            <button key={v.id} type="button" aria-pressed={versionId === v.id} className={`sv-version ${versionId === v.id ? 'is-on' : ''}`} onClick={() => setVersionId(v.id)}>
              <span>{v.tag ?? v.version ?? v.sha256.slice(0, 12)}</span>
              <span className="muted">{formatRelative(v.fetched_at)}</span>
              <Badge tone={STATE_TONE[v.state]}>{STATE_LABEL[v.state]}</Badge>
            </button>
          ))}
        </div>
      )}
      {versionId && <VersionReview id={versionId} onChange={onChange} script={script} />}

      <section className="sv-detail-section" aria-label="Attached to">
        <div className="sv-detail-section-head">
          <h4>Attached to</h4>
          <Button size="s" icon="plus" disabled={!script.approved_version} busy={bind.isPending} onClick={() => setPicking(true)}>
            Attach to a folder
          </Button>
        </div>
        {script.bindings.length === 0 ? (
          <p className="muted">{script.approved_version ? 'Not attached to any folder yet.' : 'Approve a version to attach it to folders.'}</p>
        ) : (
          <ul className="sv-bound">
            {script.bindings.map((b) => (
              <li key={b.id}>
                <Icon name="folder" size={15} />
                <span className="sv-bound-name">
                  <strong>{b.anchor_name}</strong>
                  <span className="muted">{b.role ? `as ${b.role} here` : 'holds no access (no approved version)'}</span>
                  {b.databases_note && <span className="sv-only">{b.databases_note}</span>}
                  <MatchedDatabases dbs={b.databases} />
                </span>
                {b.state === 'paused' && <Badge tone="warn">{needsRebind(b.state_reason) ? 'Needs re-attaching' : 'Paused'}</Badge>}
                {b.bound_with_override && (
                  <Badge tone="danger" icon="shield">
                    Bound with override
                  </Badge>
                )}
                <Button size="s" variant="ghost" busy={unbind.isPending && unbind.variables === b.id} onClick={() => unbind.mutate(b.id)}>
                  Detach
                </Button>
                {script.approved_version && <RunActions folderId={b.anchor_id} bindingId={b.id} versionId={script.approved_version.id} />}
              </li>
            ))}
          </ul>
        )}
      </section>
      <Runs scriptId={script.id} />

      {picking && (
        <FolderPicker
          title={`Attach “${catalogueName(script)}” to a folder`}
          confirmLabel="Attach here"
          requireUpload={false}
          onClose={() => setPicking(false)}
          onPick={(f) => {
            setPicking(false)
            bind.mutate({ folderId: f.id, override: false })
          }}
        />
      )}
      <OverrideDialog
        title="Attach with your admin override?"
        problems={bindRefused?.problems ?? null}
        overrideTried={bindRefused?.tried}
        busy={bind.isPending}
        onClose={() => setBindRefused(null)}
        onOverride={() => bindRefused && bind.mutate({ folderId: bindRefused.folderId, override: true })}
      />
      <ConfirmDialog
        open={revoking}
        onClose={() => setRevoking(false)}
        onConfirm={() => revoke.mutate()}
        title="Revoke this script?"
        confirmLabel="Revoke"
        danger
        busy={revoke.isPending}
        confirmDisabled={!reason.trim()}
      >
        <p>It stops at once, loses its access to every folder it is attached to, and runs again only once you approve a version.</p>
        <Field label="Why">
          <TextInput value={reason} onChange={(e) => setReason(e.target.value)} maxLength={500} />
        </Field>
      </ConfirmDialog>
    </article>
  )
}

function VersionReview({ id, onChange, script }: { id: string; onChange: () => void; script: Script }) {
  const qc = useQueryClient()
  const v = useQuery({ queryKey: scriptKeys.version(id), queryFn: ({ signal }) => scriptsApi.version(id, signal) })
  // Group ids in "who may run" become the groups' names (the server's sentence counts them).
  const groups = useQuery({ queryKey: keys.adminGroups, queryFn: api.adminGroups, staleTime: 60_000 })
  const [note, setNote] = useState('')
  const done = () => {
    void qc.invalidateQueries({ queryKey: scriptKeys.version(id) })
    onChange()
  }
  const approve = useMutation({
    mutationFn: (d: ScriptVersionDetail) => scriptsApi.approve(d.id, d.sha256, note, d.baseline),
    onSuccess: (r) => {
      // Bindings whose folder the approver couldn't grant the new rights in are paused (spec S-06).
      const paused = r?.paused_bindings?.length ?? 0
      if (paused > 0) toast(`Approved. ${plural(paused, 'binding')} paused until an admin who can grant the new rights there resumes them.`, { tone: 'danger' })
      else toast('Approved.')
      done()
    },
    onError: (e) => {
      toast(`Couldn’t approve. ${errorMessage(e)}`, { tone: 'danger' })
      // A stale review (another approval came in) is read again before deciding.
      void qc.invalidateQueries({ queryKey: scriptKeys.version(id) })
    },
  })
  const reject = useMutation({
    mutationFn: (d: ScriptVersionDetail) => scriptsApi.reject(d.id, note),
    onSuccess: done,
    onError: (e) => toast(`Couldn’t reject. ${errorMessage(e)}`, { tone: 'danger' }),
  })
  if (v.isPending) return <Spinner label="Loading the version" />
  if (v.isError) return <ErrorState error={v.error} onRetry={() => void v.refetch()} />
  const d = v.data
  const groupNames = new Map((groups.data?.items ?? []).map((g) => [g.id, g.name]))
  const deciding = d.state === 'fetched' || d.state === 'superseded' || d.state === 'invalid'
  return (
    <div className="sv-review" aria-label="Version review">
      <p className="sv-review-meta">
        <Badge tone={STATE_TONE[d.state]}>{STATE_LABEL[d.state]}</Badge>
        <span>{d.tag ?? d.version ?? 'Untagged'}</span>
        <span>
          sha256 <code>{d.sha256.slice(0, 12)}</code>
        </span>
        <span>
          bundle <code>{d.bundle_sha256.slice(0, 12)}</code>
        </span>
        {d.commit && (
          <span>
            commit <code>{d.commit.slice(0, 12)}</code>
          </span>
        )}
        <span>uploaded {formatRelative(d.fetched_at)}</span>
      </p>
      {d.problems.length > 0 && (
        <ul className="sv-problems" aria-label="Problems">
          {d.problems.map((p, i) => (
            <li key={i}>
              <strong>{p.field || 'Script'}</strong>: {p.message}
            </li>
          ))}
        </ul>
      )}
      {d.declaration?.description && <p className="sv-review-desc">{d.declaration.description}</p>}
      <RiskCallout d={d} />
      <ChangeSummary d={d} />
      {d.rights.length > 0 && (
        <section className="sv-review-block">
          <h5>It asks to</h5>
          <RightsList d={d} />
        </section>
      )}
      <MoreChanges d={d} />
      <BinderProblems d={d} script={script} />
      <CycleWarnings warnings={d.cycle_warnings} />
      {d.actions.length > 0 && (
        <section className="sv-review-block">
          <h5>{d.actions.length === 1 ? 'Its action' : 'Its actions'}</h5>
          <ul className="sv-actions-list">
            {d.actions.map((a) => (
              <li key={a.action}>
                <span className="sv-action-name">
                  <strong>{a.label}</strong> <code className="muted">{a.action}</code>
                </span>
                <WhoRuns run={a.run} see={a.see} groups={d.declaration?.actions[a.action]?.who?.run?.groups} names={groupNames} refs={a.groups} />
              </li>
            ))}
          </ul>
        </section>
      )}
      <section className="sv-review-block">
        <h5>What approving means</h5>
        <Trusts d={d} />
      </section>
      <details className="sv-source">
        <summary>Source code</summary>
        <pre className="code-block">{d.source}</pre>
      </details>
      {deciding && (
        <div className="sv-decide">
          <TextInput placeholder="Note for the record (optional)" value={note} onChange={(e) => setNote(e.target.value)} aria-label="Decision note" maxLength={1000} />
          {d.state !== 'superseded' && (
            <Button variant="danger-ghost" busy={reject.isPending} onClick={() => reject.mutate(d)}>
              Reject
            </Button>
          )}
          {d.state !== 'invalid' && (
            <Button variant="primary" icon="check" busy={approve.isPending} onClick={() => approve.mutate(d)}>
              Approve these rights
            </Button>
          )}
        </div>
      )}
    </div>
  )
}

function RunActions({ folderId, bindingId, versionId }: { folderId: string; bindingId: string; versionId: string }) {
  const v = useQuery({ queryKey: scriptKeys.version(versionId), queryFn: ({ signal }) => scriptsApi.version(versionId, signal) })
  const [action, setAction] = useState<string | null>(null)
  const [input, setInput] = useState<Record<string, string>>({})
  const [last, setLast] = useState<ScriptRun | null>(null)
  const qc = useQueryClient()
  const run = useMutation({
    mutationFn: () => {
      const form = v.data?.declaration?.actions[action!]?.form ?? []
      const values: Record<string, unknown> = {}
      for (const f of form) {
        const raw = input[f.name]
        if (raw === undefined || raw === '') continue
        values[f.name] = f.type === 'number' ? Number(raw) : f.type === 'checkbox' ? raw === 'true' : raw
      }
      return scriptsApi.run(folderId, bindingId, action!, values)
    },
    onSuccess: (r) => {
      setLast(r)
      void qc.invalidateQueries({ queryKey: scriptKeys.all })
    },
    onError: (e) => toast(`Couldn’t run it. ${errorMessage(e)}`, { tone: 'danger' }),
  })
  // Wizards (actions with steps) run from the folder itself, where their screens are; only plain forms run from here.
  const actions = Object.entries(v.data?.declaration?.actions ?? {}).filter(([, a]) => !a.steps?.length)
  if (actions.length === 0) return null
  const form = action ? (v.data?.declaration?.actions[action]?.form ?? []) : []
  return (
    <div className="sv-row-actions sv-bound-run">
      {actions.map(([name, a]) => (
        <Button key={name} size="s" variant={action === name ? 'primary' : 'secondary'} onClick={() => setAction(action === name ? null : name)}>
          {a.label}
        </Button>
      ))}
      {action && (
        <form
          className="sv-bound-form"
          onSubmit={(e) => {
            e.preventDefault()
            run.mutate()
          }}
        >
          {form.map((f) => (
            <Field key={f.name} label={f.label} hint={f.help}>
              <TextInput
                type={f.secret ? 'password' : f.type === 'number' ? 'number' : 'text'}
                value={input[f.name] ?? ''}
                onChange={(e) => setInput({ ...input, [f.name]: e.target.value })}
                maxLength={f.max_length}
              />
            </Field>
          ))}
          <Button type="submit" size="s" variant="primary" busy={run.isPending}>
            Run here
          </Button>
        </form>
      )}
      {last && (
        <p role="status" className="sv-bound-last">
          <Badge tone={last.state === 'succeeded' ? 'neutral' : 'danger'}>{last.state}</Badge> {last.error?.message ?? ''}
          {last.duration_ms !== null && <span className="muted"> · {last.duration_ms} ms</span>}
          {last.revealed.map((n) => (
            <a key={n.id} href={n.uri}>
              {' '}
              Open {n.name}
            </a>
          ))}
        </p>
      )}
    </div>
  )
}

function Runs({ scriptId }: { scriptId: string }) {
  const runs = useQuery({ queryKey: scriptKeys.runs(scriptId), queryFn: ({ signal }) => scriptsApi.runs(scriptId, signal) })
  const items = runs.data?.items ?? []
  if (items.length === 0) return null
  // Previews are told apart from real runs (spec S-19); folders made come from the write record.
  return <RunsTable runs={items} />
}
