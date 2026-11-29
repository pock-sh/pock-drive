// Write-backs on the rule form (docs/transforms.md § Write-backs): what writes
// into a rule's generated folders do, and the list of what people sent.
import { useState } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { api, errorMessage } from '../../api/client'
import { tfApi, tfKeys, writeBackContentUrl, type Problem, type WriteBackEvent, type WriteBackMode, type WriteBackPolicy, type WriteBackState } from '../../api/transforms'
import { toast } from '../../components/Toast'
import { Badge, Button, EmptyState, Field, Segmented, Select, Spinner, TextInput } from '../../components/ui'
import { formatBytes, formatRelative } from '../../lib/format'
import { RuleSection } from './TransformsShared'

const MiB = 1024 * 1024

/** The server's defaults, for a rule that has none yet. */
export function writeBackDefaults(): WriteBackPolicy {
  return { mode: 'refuse', accept: ['**'], max_bytes: 16 * MiB, keep_days: 30, quota_bytes: 1024 * MiB, service_id: null }
}

/** One line on a rule's write-back policy; null when writes are refused (the default says nothing). */
export function writeBackSummary(p: Pick<WriteBackPolicy, 'mode'> | null | undefined): string | null {
  if (!p || p.mode === 'refuse') return null
  return p.mode === 'capture' ? 'Keeps changes sent to it' : 'Records tries to change it'
}

/** Accept patterns as typed: one per line or comma-separated; empty means everything. */
export function parseAccept(text: string): string[] {
  const globs = text
    .split(/[\n,]/)
    .map((s) => s.trim())
    .filter(Boolean)
  return globs.length ? globs : ['**']
}

export function acceptText(accept: readonly string[] | null | undefined): string {
  return !accept?.length || (accept.length === 1 && accept[0] === '**') ? '' : accept.join('\n')
}

/** MiB as typed to bytes; empty or nonsense gives the fallback. */
export function mibToBytes(text: string, fallback: number): number {
  const n = Number(text)
  return text.trim() !== '' && Number.isFinite(n) && n > 0 ? Math.round(n * MiB) : fallback
}

export function bytesToMib(bytes: number): string {
  const n = bytes / MiB
  return Number.isInteger(n) ? String(n) : n.toFixed(2)
}

/** Problems the server placed on `write_back.<field>`, by field. */
export function writeBackProblems(problems: readonly Problem[]): Partial<Record<'mode' | 'accept' | 'max_bytes' | 'keep_days' | 'quota_bytes' | 'service_id', string>> {
  const out: ReturnType<typeof writeBackProblems> = {}
  for (const p of problems) {
    const m = /^write_back\.(mode|accept|max_bytes|keep_days|quota_bytes|service_id)\b/.exec(p.path)
    if (m) {
      const k = m[1] as keyof typeof out
      out[k] = out[k] ? `${out[k]} ${p.message}` : p.message
    }
  }
  return out
}

const MODE_HINT: Record<WriteBackMode, string> = {
  refuse: 'Writes are refused, as for every generated folder. Nothing is recorded.',
  signal: 'Writes are still refused, but each try is recorded (who, which file, when, a hash), without the bytes.',
  capture:
    'People who can add files to the item can drop changed files in. The bytes are kept for processing and the folder keeps showing the generated files; a program reads them from the write-back list and updates the sources.',
}

export function WriteBackSection({
  value,
  onChange,
  isAdmin,
  problems,
}: {
  value: WriteBackPolicy | undefined
  onChange: (p: WriteBackPolicy) => void
  isAdmin: boolean
  problems: readonly Problem[]
}) {
  const p = { ...writeBackDefaults(), ...value }
  const set = (patch: Partial<WriteBackPolicy>) => onChange({ ...p, ...patch })
  const err = writeBackProblems(problems)
  // Text as typed, so a half-typed number isn't rewritten under the cursor.
  const [accept, setAccept] = useState(() => acceptText(p.accept))
  const services = useQuery({ queryKey: ['admin', 'services'], queryFn: ({ signal }) => api.adminServices(signal), enabled: isAdmin && p.mode !== 'refuse' })
  return (
    <RuleSection title="Changes sent to the folder" lede="What happens when someone saves or drops a file into a generated folder. The generated files never change.">
      <Segmented
        label="Changes sent to the folder"
        value={p.mode}
        onChange={(mode) => set({ mode })}
        options={[
          { value: 'refuse', label: 'Refuse' },
          { value: 'signal', label: 'Record tries' },
          { value: 'capture', label: 'Keep changes' },
        ]}
      />
      <p className="field-hint">{MODE_HINT[p.mode]}</p>
      {err.mode && <p className="form-error">{err.mode}</p>}
      {p.mode !== 'refuse' && (
        <>
          <Field label="Only these paths" htmlFor="tf-r-wb-accept" hint="Patterns inside the generated folder, one per line, e.g. *.json. Empty takes every file." error={err.accept ?? null}>
            <textarea
              id="tf-r-wb-accept"
              className="input input-area tf-mono-cell"
              rows={2}
              value={accept}
              placeholder="Every file"
              onChange={(e) => {
                setAccept(e.target.value)
                set({ accept: parseAccept(e.target.value) })
              }}
            />
          </Field>
          <Field label="Largest file (MiB)" htmlFor="tf-r-wb-max" hint="Up to 256 MiB." error={err.max_bytes ?? null}>
            <TextInput id="tf-r-wb-max" type="number" min={1} max={256} step={1} defaultValue={bytesToMib(p.max_bytes)} onChange={(e) => set({ max_bytes: mibToBytes(e.target.value, writeBackDefaults().max_bytes) })} className="tf-num" />
          </Field>
          {p.mode === 'capture' && (
            <Field label="Kept changes for this rule (MiB)" htmlFor="tf-r-wb-quota" hint="All unhandled changes together. Past it, people are told the folder is full." error={err.quota_bytes ?? null}>
              <TextInput id="tf-r-wb-quota" type="number" min={1} step={1} defaultValue={bytesToMib(p.quota_bytes)} onChange={(e) => set({ quota_bytes: mibToBytes(e.target.value, writeBackDefaults().quota_bytes) })} className="tf-num" />
            </Field>
          )}
          <Field label="Keep for (days)" htmlFor="tf-r-wb-keep" hint="Unhandled ones expire after this; handled ones are deleted this long after." error={err.keep_days ?? null}>
            <TextInput id="tf-r-wb-keep" type="number" min={1} max={365} step={1} value={p.keep_days} onChange={(e) => set({ keep_days: e.target.value === '' ? 30 : Number(e.target.value) })} className="tf-num" />
          </Field>
          <Field
            label="Service that handles them"
            htmlFor="tf-r-wb-service"
            hint={isAdmin ? 'Its token can read, claim and resolve this rule’s changes, and nothing else of the rule.' : 'Only an admin can choose it.'}
            error={err.service_id ?? null}
          >
            <Select id="tf-r-wb-service" value={p.service_id ?? ''} disabled={!isAdmin} onChange={(e) => set({ service_id: e.target.value || null })}>
              <option value="">None</option>
              {(services.data?.items ?? []).map((s) => (
                <option key={s.id} value={s.id}>
                  {s.name}
                </option>
              ))}
              {p.service_id && !services.data?.items?.some((s) => s.id === p.service_id) && <option value={p.service_id}>A service account</option>}
            </Select>
          </Field>
        </>
      )}
    </RuleSection>
  )
}

const STATE_LABEL: Record<WriteBackState, string> = {
  new: 'New',
  claimed: 'Being handled',
  applied: 'Applied',
  rejected: 'Rejected',
  expired: 'Expired',
  superseded: 'Replaced',
}

const STATE_TONE: Partial<Record<WriteBackState, 'accent' | 'warn' | 'danger'>> = { new: 'accent', claimed: 'warn', rejected: 'danger' }

/** What a write-back did, in a few words. */
export function writeBackWhat(e: Pick<WriteBackEvent, 'op' | 'path' | 'destination'>): string {
  switch (e.op) {
    case 'put':
      return e.path
    case 'mkdir':
      return `${e.path}/ (new folder)`
    case 'delete':
      return `${e.path} (deleted)`
    case 'move':
      return `${e.path} → ${e.destination ?? ''}`
  }
}

/** The rule's write-backs, newest first, with download and resolve. */
export function WriteBackList({ bindingId }: { bindingId: string }) {
  const qc = useQueryClient()
  const [state, setState] = useState<'open' | ''>('open')
  const filter = { binding_id: bindingId, state: state || undefined, order: 'desc' as const, limit: 100 }
  const list = useQuery({ queryKey: tfKeys.writeBacks(filter), queryFn: ({ signal }) => tfApi.writeBacks(filter, signal) })
  const resolve = useMutation({
    mutationFn: ({ id, to }: { id: string; to: 'applied' | 'rejected' }) => tfApi.resolveWriteBack(id, to),
    onSuccess: (e) => {
      void qc.invalidateQueries({ queryKey: ['transforms', 'writebacks'] })
      toast(e.state === 'applied' ? `Marked ${e.path} applied` : `Rejected ${e.path}`)
    },
    onError: (e) => toast(`Couldn’t resolve it. ${errorMessage(e)}`, { tone: 'danger' }),
  })
  const items = list.data?.items ?? []
  return (
    <RuleSection title="Changes people sent" lede="Newest first. Mark one applied once its sources are updated, or reject it; a program usually does this through the API.">
      <Segmented
        label="Show"
        value={state === 'open' ? 'open' : 'all'}
        onChange={(v) => setState(v === 'open' ? 'open' : '')}
        options={[
          { value: 'open', label: 'Not handled' },
          { value: 'all', label: 'All' },
        ]}
      />
      {list.isPending ? (
        <Spinner size={16} />
      ) : list.isError ? (
        <p className="form-error">{errorMessage(list.error)}</p>
      ) : items.length === 0 ? (
        <EmptyState icon="generated" title={state === 'open' ? 'Nothing waiting' : 'Nothing sent yet'}>
          Changes people save into this rule’s folders appear here.
        </EmptyState>
      ) : (
        <div className="table-wrap">
          <table className="table tf-table">
            <thead>
              <tr>
                <th>State</th>
                <th>Who</th>
                <th>Path</th>
                <th>Size</th>
                <th>When</th>
                <th />
              </tr>
            </thead>
            <tbody>
              {items.map((e) => (
                <tr key={e.id}>
                  <td>
                    <Badge tone={STATE_TONE[e.state]}>{STATE_LABEL[e.state]}</Badge>
                  </td>
                  <td>{e.actor?.name ?? <span className="muted">Removed account</span>}</td>
                  <td className="tf-mono-cell" title={e.item_path ? `${e.item_path}/${e.folder_name}/${e.path}` : undefined}>
                    {e.folder_name}/{writeBackWhat(e)}
                    {e.repeats > 0 && <span className="info-sub">sent {e.repeats + 1} times</span>}
                  </td>
                  <td>{e.size == null ? '—' : formatBytes(e.size)}</td>
                  <td title={e.created_at}>{formatRelative(e.created_at, new Date(), { past: true })}</td>
                  <td className="tf-actions">
                    {e.has_content && (
                      <a className="btn btn-ghost btn-s" href={writeBackContentUrl(e.id)} download>
                        Download
                      </a>
                    )}
                    {(e.state === 'new' || e.state === 'claimed') && (
                      <>
                        <Button size="s" variant="ghost" busy={resolve.isPending && resolve.variables?.id === e.id && resolve.variables.to === 'applied'} onClick={() => resolve.mutate({ id: e.id, to: 'applied' })}>
                          Applied
                        </Button>
                        <Button size="s" variant="danger-ghost" busy={resolve.isPending && resolve.variables?.id === e.id && resolve.variables.to === 'rejected'} onClick={() => resolve.mutate({ id: e.id, to: 'rejected' })}>
                          Reject
                        </Button>
                      </>
                    )}
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
    </RuleSection>
  )
}
